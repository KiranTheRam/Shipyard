package remote

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"shipyard/internal/config"
)

type Client interface {
	Run(ctx context.Context, host config.Host, command string) (string, error)
	Upload(ctx context.Context, host config.Host, remoteDir string, files map[string][]byte) error
	ResolveDir(ctx context.Context, host config.Host, remoteDir string) (string, error)
	Stream(ctx context.Context, host config.Host, command string) (<-chan StreamMessage, error)
}

type StreamMessage struct {
	Line string
	Err  error
	Done bool
}

type StatusUpdate struct {
	Host    string
	Message string
}

type AddressMode int

const (
	AddressModeAuto AddressMode = iota
	AddressModePrimary
	AddressModeTailscale
)

type SSHClient struct {
	timeout time.Duration
	mode    AddressMode
	mu      sync.RWMutex
	routes  map[string]string
	report  func(StatusUpdate)
}

func NewSSHClient() *SSHClient {
	return NewSSHClientWithMode(AddressModeAuto)
}

func NewSSHClientWithMode(mode AddressMode) *SSHClient {
	return &SSHClient{
		timeout: 10 * time.Second,
		mode:    mode,
		routes:  make(map[string]string),
	}
}

func (c *SSHClient) SetStatusReporter(report func(StatusUpdate)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.report = report
}

func (c *SSHClient) Run(ctx context.Context, host config.Host, command string) (string, error) {
	result, err := c.runSSH(ctx, host, command)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(result.stdout), nil
}

func (c *SSHClient) Upload(ctx context.Context, host config.Host, remoteDir string, files map[string][]byte) error {
	tempDir, err := os.MkdirTemp("", "shipyard-upload-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tempDir)

	for name, contents := range files {
		localPath := filepath.Join(tempDir, name)
		if err := os.WriteFile(localPath, contents, 0o644); err != nil {
			return err
		}
		if err := c.uploadFile(ctx, host, remoteDir, name, localPath); err != nil {
			return err
		}
	}

	return nil
}

func (c *SSHClient) ResolveDir(ctx context.Context, host config.Host, remoteDir string) (string, error) {
	command := fmt.Sprintf(
		"sh -lc %s",
		QuoteShell(fmt.Sprintf("mkdir -p %s && cd %s && pwd", shellPathExpr(remoteDir), shellPathExpr(remoteDir))),
	)
	out, err := c.Run(ctx, host, command)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (c *SSHClient) Stream(ctx context.Context, host config.Host, command string) (<-chan StreamMessage, error) {
	if c.mode == AddressModeAuto && host.HasTailscaleAddress() {
		probeResult, err := c.runSSH(ctx, host, "true")
		if err != nil {
			return nil, err
		}
		host = probeResult.host
	}

	cmd := exec.CommandContext(ctx, "ssh", append(c.sshArgs(host), command)...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	stream := make(chan StreamMessage, 64)
	go func() {
		defer close(stream)

		copyStream := func(reader io.Reader) {
			scanner := bufio.NewScanner(reader)
			buf := make([]byte, 0, 64*1024)
			scanner.Buffer(buf, 1024*1024)
			for scanner.Scan() {
				stream <- StreamMessage{Line: scanner.Text()}
			}
			if err := scanner.Err(); err != nil && ctx.Err() == nil {
				stream <- StreamMessage{Err: err}
			}
		}

		done := make(chan struct{}, 2)
		go func() {
			copyStream(stdout)
			done <- struct{}{}
		}()
		go func() {
			copyStream(stderr)
			done <- struct{}{}
		}()

		<-done
		<-done

		if err := cmd.Wait(); err != nil && ctx.Err() == nil {
			stream <- StreamMessage{Err: err}
			return
		}
		c.cacheRoute(host, host.Address)
		stream <- StreamMessage{Done: true}
	}()

	return stream, nil
}

func (c *SSHClient) sshArgs(host config.Host) []string {
	args := []string{
		"-o", "BatchMode=yes",
		"-o", fmt.Sprintf("ConnectTimeout=%d", int(c.timeout/time.Second)),
		"-o", "ConnectionAttempts=1",
	}
	if host.Port != 0 {
		args = append(args, "-p", fmt.Sprintf("%d", host.Port))
	}
	args = append(args, hostKeyArgs(host)...)
	args = append(args, sshDestination(host))
	return args
}

func (c *SSHClient) scpArgs(host config.Host) []string {
	args := []string{
		"-B",
		"-o", fmt.Sprintf("ConnectTimeout=%d", int(c.timeout/time.Second)),
		"-o", "ConnectionAttempts=1",
	}
	if host.Port != 0 {
		args = append(args, "-P", fmt.Sprintf("%d", host.Port))
	}
	args = append(args, scpHostKeyArgs(host)...)
	return args
}

func sshDestination(host config.Host) string {
	if strings.TrimSpace(host.User) == "" {
		return host.Address
	}
	return host.User + "@" + host.Address
}

type sshResult struct {
	host   config.Host
	stdout string
}

type attemptError struct {
	address string
	text    string
}

func (c *SSHClient) runSSH(ctx context.Context, host config.Host, command string) (sshResult, error) {
	attempts := c.addressAttempts(host)
	var failures []attemptError

	for idx, address := range attempts {
		candidate := host
		candidate.Address = address
		c.reportAttempt(host, address, idx)

		cmd := exec.CommandContext(ctx, "ssh", append(c.sshArgs(candidate), command)...)
		var stdout bytes.Buffer
		var stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr

		if err := cmd.Run(); err != nil {
			errText := stderrText(stderr.String(), err)
			failures = append(failures, attemptError{address: address, text: errText})
			if ctx.Err() != nil || idx == len(attempts)-1 || !shouldFallback(err) {
				break
			}
			continue
		}

		c.cacheRoute(host, address)
		c.reportConnected(host, address)
		return sshResult{
			host:   candidate,
			stdout: stdout.String(),
		}, nil
	}

	return sshResult{}, formatAttemptErrors("ssh", host, failures)
}

func (c *SSHClient) uploadFile(ctx context.Context, host config.Host, remoteDir, name, localPath string) error {
	attempts := c.addressAttempts(host)
	var failures []attemptError

	for idx, address := range attempts {
		candidate := host
		candidate.Address = address
		c.reportAttempt(host, address, idx)

		target := fmt.Sprintf("%s:%s/%s", sshDestination(candidate), remoteDir, name)
		cmd := exec.CommandContext(ctx, "scp", append(c.scpArgs(candidate), localPath, target)...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr

		if err := cmd.Run(); err != nil {
			errText := stderrText(stderr.String(), err)
			failures = append(failures, attemptError{address: address, text: errText})
			if ctx.Err() != nil || idx == len(attempts)-1 || !shouldFallback(err) {
				break
			}
			continue
		}

		c.cacheRoute(host, address)
		c.reportConnected(host, address)
		return nil
	}

	return formatAttemptErrors("scp", host, failures)
}

func (c *SSHClient) reportAttempt(host config.Host, address string, attempt int) {
	switch {
	case attempt == 0:
		c.emitStatus(host.DisplayName(), fmt.Sprintf("Checking %s...", host.DisplayName()))
	case strings.TrimSpace(host.TailscaleAddress) != "" && address == strings.TrimSpace(host.TailscaleAddress):
		c.emitStatus(host.DisplayName(), fmt.Sprintf("Trying Tailscale for %s...", host.DisplayName()))
	default:
		c.emitStatus(host.DisplayName(), fmt.Sprintf("Retrying %s...", host.DisplayName()))
	}
}

func (c *SSHClient) reportConnected(host config.Host, address string) {
	if strings.TrimSpace(host.TailscaleAddress) != "" && address == strings.TrimSpace(host.TailscaleAddress) {
		c.emitStatus(host.DisplayName(), fmt.Sprintf("Connected to %s over Tailscale", host.DisplayName()))
	}
}

func (c *SSHClient) emitStatus(hostName, message string) {
	c.mu.RLock()
	report := c.report
	c.mu.RUnlock()
	if report == nil {
		return
	}
	report(StatusUpdate{
		Host:    hostName,
		Message: message,
	})
}

func (c *SSHClient) addressAttempts(host config.Host) []string {
	primary := strings.TrimSpace(host.Address)
	tailscale := strings.TrimSpace(host.TailscaleAddress)

	switch c.mode {
	case AddressModePrimary:
		return []string{primary}
	case AddressModeTailscale:
		if tailscale == "" {
			return []string{primary}
		}
		return []string{tailscale}
	}

	if tailscale == "" || tailscale == primary {
		return []string{primary}
	}

	if cached := c.cachedRoute(host); cached != "" {
		if cached == tailscale {
			return []string{tailscale, primary}
		}
		if cached == primary {
			return []string{primary, tailscale}
		}
	}

	return []string{primary, tailscale}
}

func (c *SSHClient) cacheRoute(host config.Host, address string) {
	key := hostRouteKey(host)
	if key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.routes[key] = address
}

func (c *SSHClient) cachedRoute(host config.Host) string {
	key := hostRouteKey(host)
	if key == "" {
		return ""
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.routes[key]
}

func hostRouteKey(host config.Host) string {
	if display := strings.TrimSpace(host.DisplayName()); display != "" {
		return display
	}
	return strings.TrimSpace(host.Address)
}

func shouldFallback(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == 255
}

func stderrText(stderr string, err error) string {
	errText := strings.TrimSpace(stderr)
	if errText == "" {
		errText = err.Error()
	}
	return errText
}

func formatAttemptErrors(command string, host config.Host, failures []attemptError) error {
	if len(failures) == 0 {
		return fmt.Errorf("%s %s failed", command, host.DisplayName())
	}
	if len(failures) == 1 {
		return fmt.Errorf("%s %s: %s", command, host.DisplayName(), failures[0].text)
	}

	parts := make([]string, 0, len(failures))
	for _, failure := range failures {
		parts = append(parts, fmt.Sprintf("%s: %s", failure.address, failure.text))
	}
	return fmt.Errorf("%s %s: %s", command, host.DisplayName(), strings.Join(parts, "; fallback "))
}

func hostKeyArgs(host config.Host) []string {
	if host.InsecureIgnoreHostKey {
		return []string{"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null"}
	}
	if host.KnownHostsPath != "" {
		return []string{"-o", "UserKnownHostsFile=" + host.KnownHostsPath}
	}
	return nil
}

func scpHostKeyArgs(host config.Host) []string {
	if host.InsecureIgnoreHostKey {
		return []string{"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null"}
	}
	if host.KnownHostsPath != "" {
		return []string{"-o", "UserKnownHostsFile=" + host.KnownHostsPath}
	}
	return nil
}

func QuoteShell(value string) string {
	if value == "" {
		return "''"
	}
	if !strings.ContainsRune(value, '\'') {
		return "'" + value + "'"
	}
	var buf bytes.Buffer
	buf.WriteByte('\'')
	for _, r := range value {
		if r == '\'' {
			buf.WriteString("'\"'\"'")
			continue
		}
		buf.WriteRune(r)
	}
	buf.WriteByte('\'')
	return buf.String()
}

func shellPathExpr(remoteDir string) string {
	switch {
	case remoteDir == "~":
		return "$HOME"
	case strings.HasPrefix(remoteDir, "~/"):
		return "$HOME/" + QuoteShell(strings.TrimPrefix(remoteDir, "~/"))
	default:
		return QuoteShell(remoteDir)
	}
}

package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"shipyard/internal/config"
	"shipyard/internal/remote"
)

type RemoteClient interface {
	Run(ctx context.Context, host config.Host, command string) (string, error)
	Upload(ctx context.Context, host config.Host, remoteDir string, files map[string][]byte) error
	ResolveDir(ctx context.Context, host config.Host, remoteDir string) (string, error)
	Stream(ctx context.Context, host config.Host, command string) (<-chan remote.StreamMessage, error)
}

type Manager struct {
	cfg    *config.Config
	remote RemoteClient
}

type dockerPSRow struct {
	ID         string `json:"ID"`
	Image      string `json:"Image"`
	Command    string `json:"Command"`
	CreatedAt  string `json:"CreatedAt"`
	RunningFor string `json:"RunningFor"`
	Ports      string `json:"Ports"`
	Status     string `json:"Status"`
	State      string `json:"State"`
	Names      string `json:"Names"`
	Labels     string `json:"Labels"`
}

type refreshStatusReporter interface {
	SetStatusReporter(func(remote.StatusUpdate))
}

func NewManager(cfg *config.Config, remoteClient RemoteClient) *Manager {
	return &Manager{cfg: cfg, remote: remoteClient}
}

func (m *Manager) Hosts() []config.Host {
	hosts := make([]config.Host, len(m.cfg.Hosts))
	copy(hosts, m.cfg.Hosts)
	return hosts
}

func (m *Manager) Refresh(ctx context.Context, showAll bool) ([]Container, []HostSnapshot) {
	return m.RefreshWithProgress(ctx, showAll, nil)
}

func (m *Manager) RefreshWithProgress(ctx context.Context, showAll bool, report func(string)) ([]Container, []HostSnapshot) {
	snapshots := make([]HostSnapshot, len(m.cfg.Hosts))

	if reporter, ok := m.remote.(refreshStatusReporter); ok {
		reporter.SetStatusReporter(func(update remote.StatusUpdate) {
			if report != nil {
				report(update.Message)
			}
		})
		defer reporter.SetStatusReporter(nil)
	}

	group, groupCtx := errgroup.WithContext(ctx)
	for idx := range m.cfg.Hosts {
		idx := idx
		host := m.cfg.Hosts[idx]
		group.Go(func() error {
			if report != nil {
				report(fmt.Sprintf("Checking %s...", host.DisplayName()))
			}
			snapshot := HostSnapshot{
				Host:    host.DisplayName(),
				Address: host.Address,
			}
			containers, err := m.hostContainers(groupCtx, host, showAll)
			snapshot.LastUpdated = time.Now()
			snapshot.Err = err
			snapshot.Containers = containers
			snapshots[idx] = snapshot
			return nil
		})
	}
	_ = group.Wait()

	var containers []Container
	for _, snapshot := range snapshots {
		containers = append(containers, snapshot.Containers...)
	}

	sort.Slice(containers, func(i, j int) bool {
		if containers[i].Host != containers[j].Host {
			return containers[i].Host < containers[j].Host
		}
		return containers[i].Name < containers[j].Name
	})

	sort.Slice(snapshots, func(i, j int) bool {
		return snapshots[i].Host < snapshots[j].Host
	})

	return containers, snapshots
}

func (m *Manager) hostContainers(ctx context.Context, host config.Host, showAll bool) ([]Container, error) {
	command := "docker ps --format {{.}}"
	if showAll {
		command = "docker ps -a --format {{.}}"
	}

	quoted := remote.QuoteShell("{{json .}}")
	out, err := m.remote.Run(ctx, host, strings.Replace(command, "{{.}}", quoted, 1))
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(out) == "" {
		return nil, nil
	}

	lines := strings.Split(out, "\n")
	containers := make([]Container, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var row dockerPSRow
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, fmt.Errorf("parse docker ps output for %s: %w", host.DisplayName(), err)
		}

		containers = append(containers, Container{
			Host:       host.DisplayName(),
			HostAddr:   host.Address,
			ID:         row.ID,
			Name:       row.Names,
			Image:      row.Image,
			Command:    row.Command,
			CreatedAt:  row.CreatedAt,
			RunningFor: row.RunningFor,
			Ports:      row.Ports,
			Status:     row.Status,
			State:      firstNonEmpty(row.State, inferState(row.Status)),
			Labels:     row.Labels,
		})
	}

	return containers, nil
}

func (m *Manager) ContainerAction(ctx context.Context, hostName, containerID, action string) error {
	host, err := m.hostByName(hostName)
	if err != nil {
		return err
	}

	switch action {
	case "start", "stop", "restart":
	default:
		return fmt.Errorf("unsupported action %q", action)
	}

	cmd := fmt.Sprintf("docker %s %s", action, remote.QuoteShell(containerID))
	_, err = m.remote.Run(ctx, host, cmd)
	return err
}

func (m *Manager) StreamLogs(ctx context.Context, hostName, containerID string, tail int) (<-chan LogMessage, error) {
	host, err := m.hostByName(hostName)
	if err != nil {
		return nil, err
	}
	if tail <= 0 {
		tail = 200
	}

	command := fmt.Sprintf(
		"sh -lc %s",
		remote.QuoteShell(fmt.Sprintf("docker logs -f --tail %d %s 2>&1", tail, remote.QuoteShell(containerID))),
	)
	stream, err := m.remote.Stream(ctx, host, command)
	if err != nil {
		return nil, err
	}

	out := make(chan LogMessage, 64)
	go func() {
		defer close(out)
		for msg := range stream {
			out <- LogMessage{
				Line: msg.Line,
				Err:  msg.Err,
				Done: msg.Done,
			}
		}
	}()
	return out, nil
}

func (m *Manager) TestHost(ctx context.Context, host config.Host) (string, error) {
	command := fmt.Sprintf(
		"sh -lc %s",
		remote.QuoteShell(`host=$(hostname); count=$(docker ps -a --format "{{.Names}}" | wc -l | tr -d ' '); printf "%s|%s\n" "$host" "$count"`),
	)
	out, err := m.remote.Run(ctx, host, command)
	if err != nil {
		return "", err
	}
	parts := strings.SplitN(strings.TrimSpace(out), "|", 2)
	if len(parts) != 2 {
		return "", fmt.Errorf("unexpected host test output: %s", out)
	}
	return fmt.Sprintf("Connected to %s, Docker OK, %s containers visible", parts[0], parts[1]), nil
}

func (m *Manager) Deploy(ctx context.Context, req DeployRequest) error {
	host, err := m.hostByName(req.Host)
	if err != nil {
		return err
	}
	if req.ProjectName == "" {
		return errors.New("project name is required")
	}
	if req.ComposePath == "" {
		return errors.New("compose path is required")
	}

	composeContents, err := os.ReadFile(req.ComposePath)
	if err != nil {
		return err
	}

	envContents := []byte{}
	if req.EnvPath != "" {
		envContents, err = os.ReadFile(req.EnvPath)
		if err != nil {
			return err
		}
	}

	projectDir := filepath.Base(req.ProjectName)
	projectDir = strings.TrimSpace(projectDir)
	if projectDir == "." || projectDir == string(filepath.Separator) || projectDir == "" {
		return errors.New("project name must be a simple directory name")
	}

	baseDir, err := m.remote.ResolveDir(ctx, host, host.RemoteAppDir)
	if err != nil {
		return err
	}
	remoteDir := strings.TrimRight(baseDir, "/") + "/" + projectDir
	if _, err := m.remote.ResolveDir(ctx, host, remoteDir); err != nil {
		return err
	}

	files := map[string][]byte{
		"docker-compose.yml": composeContents,
	}
	if req.EnvPath != "" {
		files[".env"] = envContents
	}

	if err := m.remote.Upload(ctx, host, remoteDir, files); err != nil {
		return err
	}

	cmd := fmt.Sprintf(
		"cd %s && %s --project-name %s -f docker-compose.yml %s up -d",
		remote.QuoteShell(remoteDir),
		host.ComposeCommand,
		remote.QuoteShell(projectDir),
		envFlag(req.EnvPath),
	)
	_, err = m.remote.Run(ctx, host, strings.TrimSpace(strings.ReplaceAll(cmd, "  ", " ")))
	return err
}

func (m *Manager) hostByName(hostName string) (config.Host, error) {
	for _, host := range m.cfg.Hosts {
		if host.DisplayName() == hostName {
			return host, nil
		}
	}
	return config.Host{}, fmt.Errorf("host %q not found in config", hostName)
}

func envFlag(path string) string {
	if path == "" {
		return ""
	}
	return "--env-file .env"
}

func inferState(status string) string {
	status = strings.ToLower(status)
	switch {
	case strings.HasPrefix(status, "up"):
		return "running"
	case strings.HasPrefix(status, "exited"):
		return "exited"
	case strings.HasPrefix(status, "created"):
		return "created"
	case strings.HasPrefix(status, "restarting"):
		return "restarting"
	case strings.HasPrefix(status, "paused"):
		return "paused"
	default:
		return "unknown"
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

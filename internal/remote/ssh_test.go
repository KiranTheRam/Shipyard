package remote

import (
	"reflect"
	"testing"

	"shipyard/internal/config"
)

func TestShellPathExpr(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{in: "~", want: "$HOME"},
		{in: "~/docker", want: "$HOME/'docker'"},
		{in: "/opt/shipyard/apps", want: "'/opt/shipyard/apps'"},
	}

	for _, test := range tests {
		if got := shellPathExpr(test.in); got != test.want {
			t.Fatalf("shellPathExpr(%q) = %q, want %q", test.in, got, test.want)
		}
	}
}

func TestAddressAttemptsAuto(t *testing.T) {
	client := NewSSHClientWithMode(AddressModeAuto)
	host := config.Host{
		Name:             "asuna",
		Hostname:         "asuna",
		Address:          "192.168.1.82",
		TailscaleAddress: "100.64.0.82",
	}

	if got, want := client.addressAttempts(host), []string{"192.168.1.82", "100.64.0.82"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("addressAttempts() = %v, want %v", got, want)
	}

	client.cacheRoute(host, host.TailscaleAddress)
	if got, want := client.addressAttempts(host), []string{"100.64.0.82", "192.168.1.82"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("addressAttempts() with cached tailscale = %v, want %v", got, want)
	}
}

func TestAddressAttemptsForcedTailscale(t *testing.T) {
	client := NewSSHClientWithMode(AddressModeTailscale)
	host := config.Host{
		Address:          "192.168.1.82",
		TailscaleAddress: "100.64.0.82",
	}

	if got, want := client.addressAttempts(host), []string{"100.64.0.82"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("addressAttempts() = %v, want %v", got, want)
	}
}

func TestSSHArgsIncludeConnectTimeout(t *testing.T) {
	client := NewSSHClientWithMode(AddressModeAuto)
	host := config.Host{Address: "asuna", User: "asuna", Port: 22}

	got := client.sshArgs(host)
	want := []string{
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "ConnectionAttempts=1",
		"-p", "22",
		"asuna@asuna",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sshArgs() = %v, want %v", got, want)
	}
}

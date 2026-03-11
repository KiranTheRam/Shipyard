package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "shipyard.yaml")
	configContents := []byte(`
hosts:
  - name: pi-one
    address: 192.168.1.10
    tailscale_address: 100.64.0.10
`)

	if err := os.WriteFile(configPath, configContents, 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := Load(configPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	if got, want := cfg.RemoteAppDir, "~/docker"; got != want {
		t.Fatalf("RemoteAppDir = %q, want %q", got, want)
	}

	if got, want := cfg.RefreshInterval.Duration, 10*time.Second; got != want {
		t.Fatalf("RefreshInterval = %v, want %v", got, want)
	}

	if got, want := cfg.Hosts[0].Port, 22; got != want {
		t.Fatalf("Port = %d, want %d", got, want)
	}

	if got, want := cfg.Hosts[0].TailscaleAddress, "100.64.0.10"; got != want {
		t.Fatalf("TailscaleAddress = %q, want %q", got, want)
	}
}

package main

import "testing"

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantPath string
		wantTS   bool
		wantErr  bool
	}{
		{
			name:     "defaults",
			args:     nil,
			wantPath: "shipyard.yaml",
		},
		{
			name:     "positional config path",
			args:     []string{"custom.yaml"},
			wantPath: "custom.yaml",
		},
		{
			name:     "config flag",
			args:     []string{"--config", "custom.yaml"},
			wantPath: "custom.yaml",
		},
		{
			name:     "force tailscale",
			args:     []string{"--tailscale", "custom.yaml"},
			wantPath: "custom.yaml",
			wantTS:   true,
		},
		{
			name:    "unknown flag",
			args:    []string{"--wat"},
			wantErr: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseArgs(test.args)
			if test.wantErr {
				if err == nil {
					t.Fatal("parseArgs() error = nil, want non-nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("parseArgs() error = %v", err)
			}
			if got.configPath != test.wantPath {
				t.Fatalf("configPath = %q, want %q", got.configPath, test.wantPath)
			}
			if got.forceTailscale != test.wantTS {
				t.Fatalf("forceTailscale = %t, want %t", got.forceTailscale, test.wantTS)
			}
		})
	}
}

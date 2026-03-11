package config

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const defaultRemoteAppDir = "~/docker"

type Config struct {
	RefreshInterval Duration `yaml:"refresh_interval"`
	RemoteAppDir    string   `yaml:"remote_app_dir"`
	Hosts           []Host   `yaml:"hosts"`
	ConfigPath      string   `yaml:"-"`
	ConfigDir       string   `yaml:"-"`
}

type Host struct {
	Name                  string `yaml:"name"`
	Hostname              string `yaml:"hostname"`
	Address               string `yaml:"address"`
	TailscaleAddress      string `yaml:"tailscale_address"`
	User                  string `yaml:"user"`
	Port                  int    `yaml:"port"`
	KeyPath               string `yaml:"key_path"`
	KnownHostsPath        string `yaml:"known_hosts_path"`
	PasswordEnv           string `yaml:"password_env"`
	ComposeCommand        string `yaml:"compose_command"`
	RemoteAppDir          string `yaml:"remote_app_dir"`
	InsecureIgnoreHostKey bool   `yaml:"insecure_ignore_host_key"`
}

type Duration struct {
	time.Duration
}

func (d Duration) MarshalYAML() (any, error) {
	if d.Duration == 0 {
		return "", nil
	}
	return d.Duration.String(), nil
}

func (d *Duration) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode {
		return fmt.Errorf("duration must be a scalar value")
	}
	if node.Value == "" {
		d.Duration = 0
		return nil
	}
	parsed, err := time.ParseDuration(node.Value)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", node.Value, err)
	}
	d.Duration = parsed
	return nil
}

func Load(path string) (*Config, error) {
	cfg, onboarding, err := LoadOrInitialize(path)
	if err != nil {
		return nil, err
	}
	if onboarding {
		return nil, errors.New("config must define at least one host")
	}
	return cfg, nil
}

func LoadOrInitialize(path string) (*Config, bool, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, false, err
	}

	raw, err := os.ReadFile(absPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg := Default(absPath)
			return cfg, true, nil
		}
		return nil, false, err
	}

	var cfg Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, false, err
	}

	if err := prepare(&cfg, absPath); err != nil {
		return nil, false, err
	}
	return &cfg, len(cfg.Hosts) == 0, nil
}

func Default(path string) *Config {
	cfg := &Config{}
	_ = prepare(cfg, path)
	return cfg
}

func (cfg *Config) Save() error {
	if cfg.ConfigPath == "" {
		return errors.New("config path is not set")
	}
	if err := prepare(cfg, cfg.ConfigPath); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(cfg.ConfigPath), 0o755); err != nil {
		return err
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(cfg.ConfigPath, data, 0o644)
}

func prepare(cfg *Config, absPath string) error {
	cfg.ConfigPath = absPath
	cfg.ConfigDir = filepath.Dir(absPath)

	if cfg.RefreshInterval.Duration == 0 {
		cfg.RefreshInterval.Duration = 10 * time.Second
	}
	if cfg.RemoteAppDir == "" {
		cfg.RemoteAppDir = defaultRemoteAppDir
	}

	for i := range cfg.Hosts {
		host := &cfg.Hosts[i]
		if host.Address == "" {
			return fmt.Errorf("host %d: address is required", i+1)
		}
		if host.User == "" {
			currentUser, err := user.Current()
			if err != nil {
				return err
			}
			host.User = currentUser.Username
		}
		if host.Port == 0 {
			host.Port = 22
		}
		if host.ComposeCommand == "" {
			host.ComposeCommand = "docker compose"
		}
		if host.RemoteAppDir == "" {
			host.RemoteAppDir = cfg.RemoteAppDir
		}
		if host.KeyPath != "" {
			var err error
			host.KeyPath, err = expandPath(host.KeyPath)
			if err != nil {
				return err
			}
		}
		if host.KnownHostsPath != "" {
			var err error
			host.KnownHostsPath, err = expandPath(host.KnownHostsPath)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func (h Host) DisplayName() string {
	switch {
	case h.Hostname != "":
		return h.Hostname
	case h.Name != "":
		return h.Name
	default:
		return h.Address
	}
}

func (h Host) HasTailscaleAddress() bool {
	return strings.TrimSpace(h.TailscaleAddress) != ""
}

func expandPath(value string) (string, error) {
	if value == "" {
		return value, nil
	}
	if strings.HasPrefix(value, "~") {
		usr, err := user.Current()
		if err != nil {
			return "", err
		}
		if value == "~" {
			return usr.HomeDir, nil
		}
		if strings.HasPrefix(value, "~/") {
			return filepath.Join(usr.HomeDir, value[2:]), nil
		}
	}
	return filepath.Abs(os.ExpandEnv(value))
}

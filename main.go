package main

import (
	"fmt"
	"os"
	"strings"

	"shipyard/internal/config"
	"shipyard/internal/docker"
	"shipyard/internal/remote"
	"shipyard/internal/tui"
)

func main() {
	options, err := parseArgs(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "shipyard: %v\n\n%s", err, usageText())
		os.Exit(1)
	}

	cfg, _, err := config.LoadOrInitialize(options.configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "shipyard: load config: %v\n", err)
		os.Exit(1)
	}

	mode := remote.AddressModeAuto
	if options.forceTailscale {
		mode = remote.AddressModeTailscale
	}

	client := remote.NewSSHClientWithMode(mode)
	manager := docker.NewManager(cfg, client)
	if err := tui.Run(cfg, manager); err != nil {
		fmt.Fprintf(os.Stderr, "shipyard: %v\n", err)
		os.Exit(1)
	}
}

type cliOptions struct {
	configPath     string
	forceTailscale bool
}

func parseArgs(args []string) (cliOptions, error) {
	options := cliOptions{configPath: "shipyard.yaml"}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--tailscale":
			options.forceTailscale = true
		case arg == "--config":
			i++
			if i >= len(args) {
				return cliOptions{}, fmt.Errorf("--config requires a value")
			}
			options.configPath = args[i]
		case strings.HasPrefix(arg, "--config="):
			options.configPath = strings.TrimSpace(strings.TrimPrefix(arg, "--config="))
			if options.configPath == "" {
				return cliOptions{}, fmt.Errorf("--config requires a value")
			}
		case arg == "--help" || arg == "-h":
			fmt.Print(usageText())
			os.Exit(0)
		case strings.HasPrefix(arg, "-"):
			return cliOptions{}, fmt.Errorf("unknown flag %q", arg)
		case options.configPath == "shipyard.yaml":
			options.configPath = arg
		default:
			return cliOptions{}, fmt.Errorf("unexpected argument %q", arg)
		}
	}

	return options, nil
}

func usageText() string {
	return "Usage: shipyard [--tailscale] [--config path] [config-path]\n"
}

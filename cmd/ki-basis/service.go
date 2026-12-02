package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"localaiserver/internal/central"
	"os"
	"os/signal"
	"strconv"
	"syscall"
)

// serviceOptions is the parsed form of `service <action> <role> [flags]`.
type serviceOptions struct {
	role        string
	dir         string
	apiPort     int
	uiPort      int
	noStart     bool
	migrateFrom string
}

// serviceMain handles `service install|uninstall|run zentrale|agent`.
func serviceMain(args []string) error {
	if len(args) < 2 {
		return errors.New("usage: service install|uninstall|run zentrale|agent [--dir D] [--no-start] [--migrate-from D]")
	}
	opts, err := parseServiceFlags(args[1], args[2:])
	if err != nil {
		return err
	}
	switch args[0] {
	case "install":
		return installService(opts)
	case "uninstall":
		return uninstallService(opts)
	case "run":
		return runService(opts)
	}
	return errors.New("unknown service action")
}

func parseServiceFlags(role string, args []string) (serviceOptions, error) {
	if role != roleZentrale && role != roleAgent {
		return serviceOptions{}, errors.New("role must be zentrale or agent")
	}
	o := serviceOptions{role: role}
	flags := flag.NewFlagSet("service", flag.ContinueOnError)
	flags.StringVar(&o.dir, "dir", defaultDataDir(role), "data directory")
	flags.IntVar(&o.apiPort, "api-port", defaultAPIPort, "Zentrale API port")
	flags.IntVar(&o.uiPort, "port", defaultUIPort, "dashboard port (agent: setup port)")
	flags.BoolVar(&o.noStart, "no-start", false, "install without starting")
	flags.StringVar(&o.migrateFrom, "migrate-from", "", "copy an existing quickstart directory (e.g. data/local-preview) into --dir")
	if role == roleAgent {
		o.uiPort = defaultAgentPort
	}
	if err := flags.Parse(args); err != nil {
		return o, err
	}
	if role == roleAgent && o.uiPort == defaultUIPort {
		o.uiPort = defaultAgentPort
	}
	return o, nil
}

// prepareInstall creates the data directory and, on request, copies a legacy quickstart directory into it.
func prepareInstall(o serviceOptions) error {
	if err := os.MkdirAll(o.dir, 0700); err != nil {
		return err
	}
	if o.migrateFrom == "" {
		if legacyPreviewPresent() && o.role == roleZentrale {
			fmt.Fprintln(os.Stderr, "Hinweis: data/local-preview gefunden. Mit --migrate-from data/local-preview übernehmen, "+
				"sonst verlieren eingerichtete Agenten ihre CA. / Existing quickstart data found; use --migrate-from to keep it.")
		}
		return nil
	}
	return migrateLegacy(o.migrateFrom, o.dir)
}

// runForeground runs the role until ctx ends; used by the console, systemd, launchd and the Windows service wrapper.
func runForeground(ctx context.Context, o serviceOptions) error {
	if o.role == roleZentrale {
		return central.Run(ctx, central.Options{Dir: o.dir, APIPort: o.apiPort, UIPort: o.uiPort, UI: true})
	}
	return runAgentUI(ctx, []string{
		"--dir", o.dir, "--port", strconv.Itoa(o.uiPort), "--open-browser=false", "--quiet-setup",
	})
}

// runInConsole runs the role until SIGINT/SIGTERM.
func runInConsole(o serviceOptions) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runForeground(ctx, o)
}

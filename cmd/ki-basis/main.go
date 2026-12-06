package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"localaiserver/internal/apikey"
	"localaiserver/internal/central"
	"localaiserver/internal/config"
	"localaiserver/internal/store"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
)

const usage = "KI-Basis: serve | quickstart | zentrale | agent-ui | agent-bootstrap | restore | agent join|run | keygen | " +
	"audit-verify | audit-export | init-tls | join-token | node-list | node-revoke | admin-key | service | open | " +
	"login | logout | env | ls | ps | run | stop | pull | rm | show"

func main() {
	if err := run(); err != nil && !errors.Is(err, flag.ErrHelp) {
		slog.Error("command failed", "error", err)
		os.Exit(1)
	}
}

// commands maps each subcommand to its handler.
func commands() map[string]func(args []string) error {
	device := func(name string) func([]string) error {
		return func(args []string) error { return deviceCommand(name, args) }
	}
	audit := func(name string) func([]string) error {
		return func(args []string) error { return auditCommand(name, args) }
	}
	return map[string]func([]string) error{
		"login":           loginCommand,
		"logout":          logoutCommand,
		"env":             envCommand,
		"ls":              cliCommand("ls"),
		"ps":              cliCommand("ps"),
		"run":             cliCommand("run"),
		"stop":            cliCommand("stop"),
		"pull":            cliCommand("pull"),
		"rm":              cliCommand("rm"),
		"show":            cliCommand("show"),
		"restore":         restoreCommand,
		"agent-bootstrap": agentBootstrapCommand,
		"admin-key":       adminKeyCommand,
		"service":         serviceMain,
		"open":            openCommand,
		"agent-ui":        agentUICommand,
		"quickstart":      quickstartCommand,
		"zentrale":        quickstartCommand,
		"web-preview":     previewCommand,
		"agent":           agentCommand,
		"keygen":          keygenCommand,
		"serve":           serveCommand,
		"audit-verify":    audit("audit-verify"),
		"audit-export":    audit("audit-export"),
		"init-tls":        device("init-tls"),
		"join-token":      device("join-token"),
		"node-list":       device("node-list"),
		"node-revoke":     device("node-revoke"),
	}
}

func run() error {
	if os.Getenv("KI_BASIS_SSH_ASKPASS") == "1" {
		return sshAskpass()
	}
	if len(os.Args) < 2 {
		return agentUICommand(nil)
	}
	command := os.Args[1]
	if command == "--help" || command == "-h" || command == "help" {
		fmt.Fprintln(os.Stdout, usage)
		return nil
	}
	handler, ok := commands()[command]
	if !ok {
		return errors.New("unknown command")
	}
	return handler(os.Args[2:])
}

func keygenCommand(args []string) error {
	if len(args) > 0 {
		if args[0] == "--help" || args[0] == "-h" {
			fmt.Fprintln(os.Stdout, "keygen: creates a new API key and SHA-256 as JSON; redirect stdout to a private file")
			return nil
		}
		return errors.New("keygen accepts no arguments")
	}
	key, hash, err := apikey.New()
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]string{"key": key, "sha256": hash})
}

// serveCommand runs the Zentrale from an operator-written configuration file.
func serveCommand(args []string) error {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	path := flags.String("config", "config.local.json", "configuration file")
	catalogPath := flags.String("catalog", "", "optional local model catalog (default: catalog.local.json next to the config; missing "+
		"file is fine)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return central.Run(ctx, central.Options{ConfigPath: *path, CatalogPath: *catalogPath})
}

// auditCommand verifies the audit hash chain and, for audit-export, prints every record.
func auditCommand(command string, args []string) error {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	path := flags.String("config", "config.local.json", "configuration file")
	flags.String("catalog", "", "ignored; accepted for compatibility with serve")
	if err := flags.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	central.WarnLegacyLimits(cfg)
	st, err := store.Open(cfg.Database)
	if err != nil {
		return err
	}
	defer st.Close()
	var emit func(store.Record) error
	if command == "audit-export" {
		enc := json.NewEncoder(os.Stdout)
		emit = func(r store.Record) error { return enc.Encode(r) }
	}
	head, err := st.Verify(context.Background(), emit)
	if err != nil {
		return err
	}
	if command == "audit-verify" {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"valid": true, "sequence": head.Sequence, "head_hash": head.Hash})
	}
	return nil
}

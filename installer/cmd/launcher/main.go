// Command launcher is what the user starts as "KI-Basis", and what the
// operating system starts at login.
//
//	ki-basis-launcher               start KI-Basis if needed, open it in the browser
//	ki-basis-launcher --background  keep Zentrale and agent running (autostart)
//	ki-basis-launcher --status      print the state of the background processes
//
// On Windows it is built without console window; errors of a double click
// are shown in a dialog.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"localaiserver/installer/internal/bundle"
	"localaiserver/installer/internal/install"
	"localaiserver/installer/internal/launcher"
	"localaiserver/installer/internal/notice"
	"localaiserver/installer/internal/platform"
)

func main() {
	background := flag.Bool("background", false, "keep Zentrale and agent running")
	status := flag.Bool("status", false, "print the state of the background processes as JSON")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch {
	case *background:
		err = runBackground(ctx)
	case *status:
		err = printStatus(ctx)
	default:
		err = open(ctx)
	}
	if err != nil {
		stop()
		os.Exit(1)
	}
}

func layoutAndSelf() (install.Layout, string, error) {
	layout, err := install.CurrentLayout()
	if err != nil {
		return install.Layout{}, "", err
	}
	self, err := os.Executable()
	return layout, self, err
}

func runBackground(ctx context.Context) error {
	layout, self, err := layoutAndSelf()
	if err != nil {
		return err
	}
	config, err := launcher.LoadConfig(layout.DataDir)
	if errors.Is(err, launcher.ErrNotConfigured) {
		// Nothing to run, e.g. after the data was deleted. An orderly exit
		// keeps launchd and systemd from restarting it over and over.
		return nil
	}
	if err != nil {
		return err
	}
	log, closer, err := launcher.OpenLog(layout.DataDir)
	if err != nil {
		return err
	}
	defer closer.Close()
	supervisor := &launcher.Supervisor{
		Program: filepath.Join(filepath.Dir(self), bundle.CoreProgram(platform.Host())),
		DataDir: layout.DataDir,
		Config:  config,
		Log:     log,
	}
	log.Info("starting")
	err = supervisor.Run(ctx)
	if errors.Is(err, launcher.ErrAlreadyRunning) {
		return nil // started twice, e.g. by autostart and a double click
	}
	if err != nil {
		log.Error("stopped with error", "error", err)
	}
	return err
}

func printStatus(ctx context.Context) error {
	layout, _, err := layoutAndSelf()
	if err != nil {
		return err
	}
	status, err := launcher.GetStatus(ctx, layout.DataDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(status)
}

func open(ctx context.Context) error {
	layout, self, err := layoutAndSelf()
	if err == nil {
		err = launcher.Open(ctx, layout.DataDir, self)
	}
	if errors.Is(err, launcher.ErrNotConfigured) {
		notice.Error("KI-Basis", "KI-Basis ist auf diesem Rechner noch nicht eingerichtet. Bitte den Installer erneut starten.")
		return err
	}
	if err != nil {
		notice.Error("KI-Basis konnte nicht geöffnet werden", err.Error())
	}
	return err
}

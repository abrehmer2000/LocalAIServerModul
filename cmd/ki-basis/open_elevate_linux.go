package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
)

// runElevated runs the program through polkit, which shows the desktop's own authentication dialog.
func runElevated(exe string, args []string) ([]byte, error) {
	pkexec, err := exec.LookPath("pkexec")
	if err != nil {
		return nil, errors.New("pkexec_missing")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, pkexec, append([]string{exe}, args...)...)
	cmd.Stderr = os.Stderr
	return cmd.Output()
}

// startRoleService enables and starts the packaged unit of role.
func startRoleService(role string) {
	_ = serviceCommand("enable", "--now", "ki-basis-"+role+".service")
}

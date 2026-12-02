package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// runElevated runs the program through the macOS authorization dialog.
func runElevated(exe string, args []string) ([]byte, error) {
	words := make([]string, 0, len(args)+1)
	for _, w := range append([]string{exe}, args...) {
		words = append(words, "'"+strings.ReplaceAll(w, "'", `'\''`)+"'")
	}
	script := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(strings.Join(words, " "))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "osascript", "-e", `do shell script "`+script+`" with administrator privileges`)
	cmd.Stderr = os.Stderr
	return cmd.Output()
}

// startRoleService bootstraps the shipped launchd job of role; an already loaded job is not an error.
func startRoleService(role string) {
	_ = exec.Command("launchctl", "bootstrap", "system", plistPath(role)).Run()
}

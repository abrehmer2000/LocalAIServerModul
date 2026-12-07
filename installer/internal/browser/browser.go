// Package browser opens a URL in the user's default web browser.
package browser

import (
	"os/exec"
	"runtime"
)

// Open starts the default browser and returns without waiting for it.
// The URL is passed as a single argument, never through a shell.
func Open(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		// rundll32 opens the URL as given; "cmd /c start" would interpret
		// the & and ^ characters a URL can contain.
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	// Reap the helper process in the background; it exits once the browser has the URL.
	go func() { _ = cmd.Wait() }()
	return nil
}

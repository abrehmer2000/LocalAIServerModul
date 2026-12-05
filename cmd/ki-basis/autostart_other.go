//go:build !linux && !windows

package main

import "errors"

// macOS has no unprivileged way to start a LaunchDaemon at boot, so report failure instead of faking success.
func configureAutostart(executable, dir string, enabled bool) error {
	return errors.New("autostart_not_supported")
}

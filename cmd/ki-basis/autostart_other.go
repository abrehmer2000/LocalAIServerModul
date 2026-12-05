//go:build !linux && !windows && !darwin

package main

import "errors"

// Other systems have no service to switch off, so report failure instead of faking success.
func configureAutostart(executable, dir string, enabled bool) error {
	return errors.New("autostart_not_supported")
}

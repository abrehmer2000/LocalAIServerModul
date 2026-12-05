//go:build darwin

package main

// The LaunchDaemon always has RunAtLoad; "autostart off" is the flag file, which runService checks at start.
func configureAutostart(_, dir string, enabled bool) error { return setAutostartFlag(dir, enabled) }

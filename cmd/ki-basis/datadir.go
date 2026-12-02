package main

import (
	"os"
	"runtime"
	"strings"
)

const (
	roleZentrale = "zentrale"
	roleAgent    = "agent"
)

// dataDirFor returns the OS service data directory of a role; goos and env are parameters so
// every platform's layout is testable on any host.
func dataDirFor(goos, role string, env func(string) string) string {
	name := map[string]string{roleZentrale: "Zentrale", roleAgent: "Agent"}[role]
	switch goos {
	case "windows":
		base := strings.TrimRight(env("ProgramData"), `\`)
		if base == "" {
			base = `C:\ProgramData`
		}
		return base + `\KI-Basis\` + name
	case "darwin":
		return "/Library/Application Support/KI-Basis/" + name
	default:
		return "/var/lib/ki-basis/" + role
	}
}

// defaultDataDir is the data directory of role on the running OS.
func defaultDataDir(role string) string { return dataDirFor(runtime.GOOS, role, os.Getenv) }

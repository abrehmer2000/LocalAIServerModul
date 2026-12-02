package main

import (
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"localaiserver/internal/central"
	"localaiserver/internal/store"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// openCommand opens the loopback dashboard of the installed Zentrale (or, with --agent, the setup page of the
// agent service) through a one-time local login link; credentials the user cannot read come from an elevated helper.
func openCommand(args []string) error {
	flags := flag.NewFlagSet("open", flag.ContinueOnError)
	dir := flags.String("dir", "", "data directory (default: OS service directory)")
	printOnly := flags.Bool("print", false, "print the address instead of opening a browser")
	agentRole := flags.Bool("agent", false, "open the agent setup instead of the dashboard")
	grant := flags.Bool("grant-json", false, "internal: print the login target as JSON (needs administrator rights)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	role := roleZentrale
	if *agentRole {
		role = roleAgent
	}
	if *dir == "" {
		*dir = defaultOpenDir(role)
	}
	if *grant {
		return printGrant(os.Stdout, role, *dir)
	}
	if *printOnly {
		_, err := fmt.Fprintln(os.Stdout, strings.SplitN(localTarget(role, *dir), "#", 2)[0])
		return err
	}
	target := localTarget(role, *dir)
	if !strings.Contains(target, "#") {
		elevated, err := elevatedTarget(role, *dir)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Anmeldung ohne Administratorrechte nicht möglich:", err)
		} else {
			target = elevated
		}
	}
	return serveLoginRelay(target, openBrowser)
}

func defaultOpenDir(role string) string {
	if role == roleAgent {
		return defaultDataDir(roleAgent)
	}
	return defaultZentraleDir()
}

// localTarget returns the address with credentials when the current user may read them, else the bare address.
func localTarget(role, dir string) string {
	if role == roleAgent {
		if link, ok := reuseSetupSession(dir); ok {
			return link
		}
		return "http://127.0.0.1:" + strconv.Itoa(defaultAgentPort)
	}
	return dashboardURL(dir)
}

// defaultZentraleDir prefers the service directory and falls back to a quickstart directory.
func defaultZentraleDir() string {
	dir := defaultDataDir(roleZentrale)
	if _, err := os.Stat(filepath.Join(dir, "config.json")); err != nil && legacyPreviewPresent() {
		return legacyPreviewDir
	}
	return dir
}

// dashboardURL builds the loopback address; the key goes into the fragment only when the
// current user may read an access file, otherwise the login page is shown.
func dashboardURL(dir string) string {
	port := defaultUIPort
	if v, ok := store.ReadSetting(filepath.Join(dir, "gateway.db"), "ui_port"); ok {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n < 65536 {
			port = n
		}
	}
	return loginURL("http://127.0.0.1:"+strconv.Itoa(port), readAdminKey(dir))
}

// readAdminKey returns the first readable access key of dir, or "".
func readAdminKey(dir string) string {
	for _, name := range central.AccessFileNames() {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var access struct {
			Key string `json:"key"`
		}
		if json.Unmarshal(raw, &access) == nil && strings.HasPrefix(access.Key, "kb_") {
			return access.Key
		}
	}
	return ""
}

// loginURL appends the one-time #access= fragment the dashboard consumes; it never reaches a server.
func loginURL(address, key string) string {
	if !strings.HasPrefix(key, "kb_") {
		return address
	}
	login, _ := json.Marshal(map[string]string{"key": key, "user": "local-preview"})
	return address + "/#access=" + base64.RawURLEncoding.EncodeToString(login)
}

package main

import (
	"fmt"
	"html"
	"strings"
)

// unitMarker tags unit files this program wrote, so setup never overwrites an operator's own unit.
const unitMarker = "# Managed by KI-Basis setup\n"

const (
	defaultAPIPort   = 8443
	defaultUIPort    = 3000
	defaultAgentPort = 3100
	serviceUser      = "ki-basis"
)

// systemdQuote quotes one ExecStart word; % must be doubled because systemd expands specifiers.
func systemdQuote(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\"", "\\\"")
	s = strings.ReplaceAll(s, "%", "%%")
	s = strings.ReplaceAll(s, "\n", "\\n")
	s = strings.ReplaceAll(s, "\r", "\\r")
	return "\"" + s + "\""
}

// agentExecPrefix is the ExecStart text up to the port, used to recognise an existing unit of the same directory.
func agentExecPrefix(executable, dir string) string {
	return "ExecStart=" + systemdQuote(executable) + " agent-ui --dir " + systemdQuote(dir) + " --port "
}

// agentUnit renders the agent unit; packaged adds the dedicated service user and GPU groups
// (the setup-written variant keeps running as root for existing installations).
func agentUnit(executable, dir string, port int, packaged bool) string {
	identity := ""
	if packaged {
		identity = "User=" + serviceUser + "\nGroup=" + serviceUser + "\nSupplementaryGroups=video render\nStateDirectory=ki-basis\n" +
			"NoNewPrivileges=true\nPrivateTmp=true\n"
	}
	return fmt.Sprintf(unitMarker+"[Unit]\nDescription=KI-Basis model agent\nWants=network-online.target\nAfter=network-online.target\n"+
		"[Service]\nType=simple\n%s%s%d --open-browser=false --quiet-setup\n"+
		"Restart=on-failure\nRestartSec=5\nKillMode=control-group\nTimeoutStopSec=20\n[Install]\nWantedBy=multi-user.target\n",
		identity, agentExecPrefix(executable, dir), port)
}

// zentraleUnit renders the Zentrale unit; TimeoutStopSec leaves room for the request drain.
func zentraleUnit(executable, dir string) string {
	return unitMarker + "[Unit]\nDescription=KI-Basis Zentrale\nWants=network-online.target\nAfter=network-online.target\n" +
		"[Service]\nType=simple\nUser=" + serviceUser + "\nGroup=" + serviceUser + "\nStateDirectory=ki-basis\n" +
		"ExecStart=" + systemdQuote(executable) + " service run zentrale --dir " + systemdQuote(dir) + "\n" +
		"Restart=on-failure\nRestartSec=5\nTimeoutStopSec=90\nNoNewPrivileges=true\nProtectSystem=strict\nProtectHome=true\n" +
		"PrivateTmp=true\n[Install]\nWantedBy=multi-user.target\n"
}

// launchdLabel is the launchd job label of a role.
func launchdLabel(role string) string { return "de.ki-basis." + role }

// launchdPlist renders the launchd daemon definition; user may be empty to run as root.
func launchdPlist(role, executable, dir, user string) string {
	args := []string{executable, "service", "run", role, "--dir", dir}
	var words strings.Builder
	for _, a := range args {
		words.WriteString("\t\t<string>" + html.EscapeString(a) + "</string>\n")
	}
	account := ""
	if user != "" {
		account = "\t<key>UserName</key>\n\t<string>" + html.EscapeString(user) + "</string>\n"
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + launchdLabel(role) + `</string>
	<key>ProgramArguments</key>
	<array>
` + words.String() + `	</array>
` + account + `	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>StandardOutPath</key>
	<string>/Library/Logs/KI-Basis/` + role + `.log</string>
	<key>StandardErrorPath</key>
	<string>/Library/Logs/KI-Basis/` + role + `.log</string>
</dict>
</plist>
`
}

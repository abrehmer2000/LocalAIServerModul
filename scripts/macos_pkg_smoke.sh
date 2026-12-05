#!/usr/bin/env bash
# Installs the pkg on a real macOS machine and walks the one-click path without a browser, like windows_msi_smoke.ps1:
# install -> "Diesen Rechner verwenden" (the dashboard's own routes) -> restart -> autostart off -> uninstall.
# Needs sudo and jq. Usage: macos_pkg_smoke.sh dist/KI-Basis-0.0.0-macos-unsigned.pkg
set -euo pipefail

pkg="${1:?usage: macos_pkg_smoke.sh PKG}"
zentrale=de.ki-basis.zentrale
agent=de.ki-basis.agent
data_root="/Library/Application Support/KI-Basis"
zentrale_dir="$data_root/Zentrale"
agent_dir="$data_root/Agent"
logs=/Library/Logs/KI-Basis
dashboard=http://127.0.0.1:3000 # loopback dashboard port; it forwards /admin/ to the API like the browser does
gateway=https://127.0.0.1:8443  # must match the gateway certificate (issued for 127.0.0.1)
node_id=ci-node
install_log="${RUNNER_TEMP:-/tmp}/ki-basis-install.log"
body_file="${RUNNER_TEMP:-/tmp}/ki-basis-response.json"

step() { printf '\n=== %s\n' "$1"; }
die() { echo "FEHLER: $1" >&2; exit 1; }

# Everything that helps to read a failed run in the CI log; the daemons' own output goes to these files.
diagnostics() {
  echo; echo "=== Diagnose"
  [ -f "$install_log" ] && { echo "--- $install_log (Ende)"; tail -n 40 "$install_log"; }
  for name in zentrale agent; do
    [ -f "$logs/$name.log" ] && { echo "--- $logs/$name.log"; tail -n 60 "$logs/$name.log"; }
    echo "--- launchctl print $name"; sudo launchctl print "system/de.ki-basis.$name" 2>&1 | head -n 30 || true
  done
}
trap '[ $? -eq 0 ] || diagnostics' EXIT

# Polls until the command succeeds. Usage: wait_until SECONDS "what" command [args...]
wait_until() {
  local seconds=$1 what=$2; shift 2
  local deadline=$((SECONDS + seconds))
  until "$@" >/dev/null 2>&1; do
    [ "$SECONDS" -lt "$deadline" ] || die "Zeitüberschreitung ($seconds s): $what"
    sleep 1
  done
}

# One REST call; HTTP errors are kept (status in $status, text in $body_file) so callers can look at the error code.
status=0
api() { # METHOD URL JSON(may be empty) [curl header args...]
  local method=$1 url=$2 json=$3; shift 3
  local args=(-sS --noproxy '*' --max-time 60 -o "$body_file" -w '%{http_code}' -X "$method")
  [ -n "$json" ] && args+=(-H 'Content-Type: application/json' --data "$json")
  status=$(curl "${args[@]}" "$@" "$url") || status=0
}
body() { cat "$body_file"; }

# The admin key lives in the Zentrale's 0700 data folder of the service account; root may read it.
admin_key=
read_admin_key() {
  local name key
  for name in admin-access.json access.json new-api-key.json; do
    key=$(sudo cat "$zentrale_dir/$name" 2>/dev/null | jq -r '.key // empty' 2>/dev/null) || key=
    case "$key" in kb_*) admin_key=$key; return 0 ;; esac
  done
  return 1
}

admin() { # METHOD PATH [JSON]
  api "$1" "$dashboard$2" "${3:-}" -H "Authorization: Bearer $admin_key" -H 'X-User-ID: ci-smoke'
}

# The agent publishes its loopback setup address and token in its data folder; they change with every start.
agent_setup() { # METHOD PATH [JSON]
  local session url token
  session=$(sudo cat "$agent_dir/.ui-session.json") || return 1
  url=$(jq -er .url <<<"$session") && token=$(jq -er .token <<<"$session") || return 1
  api "$1" "$url$2" "${3:-}" -H "X-Setup-Token: $token"
}

# launchd's view of a daemon: "state = running" plus pid and the number of starts so far.
daemon_info() { sudo launchctl print "system/$1" 2>/dev/null; }
daemon_field() { daemon_info "$1" | awk -F' = ' -v key="$2" '$1 ~ "^[[:space:]]*" key "$" {print $2; exit}'; }
daemon_running() { [ "$(daemon_field "$1" state)" = running ]; }
daemon_gone() { ! daemon_info "$1" >/dev/null; }

agent_connected() { agent_setup GET /setup/status && [ "$status" = 200 ] && [ "$(body | jq -r .connected)" = true ]; }
agent_restarted() { daemon_running "$agent" && [ "$(daemon_field "$agent" pid)" != "$old_pid" ]; }
agent_stopped() { ! daemon_running "$agent"; }
agent_waiting() { agent_setup GET /setup/status && [ "$status" = 200 ] && [ "$(body | jq -r .connected)" = false ]; }

# What a node-less heartbeat proves: the Zentrale only stores a report (with the agent's OS) after the agent's
# mutual-TLS heartbeat arrived. No model is needed for that, so this is the honest "connected" condition here.
node_reported() {
  admin GET /admin/overview && [ "$status" = 200 ] &&
    jq -e --arg id "$node_id" '.devices[] | select(.id == $id and (.revoked | not) and (.report.os // "") != "")' "$body_file" >/dev/null
}

# The dashboard retries the enrollment until the freshly started agent answers; so does this.
enroll() {
  admin POST /admin/local-agent "{\"id\":\"$node_id\",\"gateway\":\"$gateway\",\"capacity\":1}"
  ! { [ "$status" = 409 ] && grep -q local_agent_unavailable "$body_file"; } && [ "$status" != 0 ]
}

step 'Installation (installer -pkg)'
sudo installer -verbose -pkg "$pkg" -target / >"$install_log" 2>&1 || die "installer endete mit Fehler"

step 'Dienste laufen, Agent wartet unverbunden'
wait_until 60 "$zentrale läuft" daemon_running "$zentrale"
wait_until 60 "$agent läuft" daemon_running "$agent"
wait_until 60 'Agent wartet unverbunden auf die Anmeldung' agent_waiting
# KeepAlive restarts a crashing job; an agent that merely waits must have been started exactly once.
sleep 10
[ "$(daemon_field "$agent" runs)" = 1 ] || die "Agent wurde mehrfach gestartet (Absturzschleife?): runs = $(daemon_field "$agent" runs)"
sudo test -d "$agent_dir" || die "Agent-Ordner fehlt"

step 'Zentrale erreichbar, Admin-Anmeldung'
wait_until 90 'Dashboard antwortet' curl -fsS --noproxy '*' "$dashboard/healthz"
wait_until 30 'Admin-Schlüssel vorhanden' read_admin_key
admin GET /admin/overview
[ "$status" = 200 ] || die "Admin-Schlüssel wird von der Zentrale abgelehnt (HTTP $status)"

step '"Diesen Rechner verwenden": Agent finden und anmelden'
admin POST /admin/local-agent/start
case "$status" in 200 | 202) ;; *) die "local-agent/start: HTTP $status $(body)" ;; esac
wait_until 120 'Agent meldet sich an der Zentrale' enroll
[ "$status" = 201 ] || die "local-agent: HTTP $status $(body)"
[ "$(body | jq -r .node_id)" = "$node_id" ] || die "unerwartete Antwort: $(body)"
# The agent stays a LaunchDaemon (RunAtLoad), so "autostart" is the absence of its autostart.off flag.
[ "$(body | jq -r .autostart)" = true ] || die "Autostart wurde nicht eingerichtet: $(body)"
sudo test -f "$agent_dir/agent.json" || die 'agent.json fehlt'
wait_until 90 "Zentrale hat einen Bericht des Knotens $node_id" node_reported

step 'Neustart des Agent-Daemons (Boot-Pfad mit agent.json)'
old_pid=$(daemon_field "$agent" pid)
sudo launchctl kickstart -k "system/$agent"
wait_until 60 'Agent läuft nach dem Neustart in einem neuen Prozess' agent_restarted
wait_until 60 'Agent ist nach dem Neustart verbunden' agent_connected
wait_until 90 'Zentrale kennt den Knoten nach dem Neustart' node_reported

step 'Autostart aus, Neustart: Daemon beendet sich sauber'
agent_setup POST /setup/autostart '{"enabled":false}'
[ "$status" = 200 ] || die "autostart aus: HTTP $status $(body)"
sudo test -f "$agent_dir/autostart.off" || die 'autostart.off wurde nicht angelegt'
sudo launchctl kickstart -k "system/$agent"
# The job ends with exit code 0 right after starting, so launchd must not run it again.
wait_until 30 'Agent beendet sich bei ausgeschaltetem Autostart' agent_stopped
sleep 5
daemon_running "$agent" && die 'Agent läuft trotz ausgeschaltetem Autostart'
exit_code=$(daemon_field "$agent" 'last exit code')
[ "$exit_code" = 0 ] || die "Exit-Code des Agent-Daemons ist nicht 0: $exit_code"
daemon_running "$zentrale" || die 'Zentrale läuft nicht mehr'

step 'Deinstallation'
# The pkg ships no uninstaller: the documented way is the binary's own `service uninstall` (data stays), then the files.
for role in agent zentrale; do sudo /usr/local/bin/ki-basis service uninstall "$role"; done
sudo rm -rf /usr/local/bin/ki-basis /Applications/KI-Basis.app /usr/local/share/doc/ki-basis
sudo pkgutil --forget de.ki-basis.pkg >/dev/null
for name in "$zentrale" "$agent"; do
  wait_until 60 "Daemon $name ist entfernt" daemon_gone "$name"
  [ ! -e "/Library/LaunchDaemons/$name.plist" ] || die "$name.plist wurde nicht entfernt"
done
! pgrep -f 'ki-basis service run' >/dev/null || die 'ki-basis läuft nach der Deinstallation noch'

echo; echo 'OK: Installation, Ein-Klick-Anmeldung, Neustart, Autostart aus und Deinstallation haben funktioniert.'

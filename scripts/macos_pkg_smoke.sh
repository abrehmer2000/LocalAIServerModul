#!/usr/bin/env bash
# Installs the pkg on a real macOS machine and walks the one-click path without a browser, like windows_msi_smoke.ps1:
# install -> "Diesen Rechner verwenden" (the dashboard's own routes) -> restart -> autostart off -> uninstall.
# Needs sudo and jq. Usage: macos_pkg_smoke.sh dist/KI-Basis-0.0.0-macos-unsigned.pkg [tiny.gguf]
# Without the model the inference part is skipped (it downloads the llama.cpp runtime from the allowlist).
set -euo pipefail

pkg="${1:?usage: macos_pkg_smoke.sh PKG [MODEL.gguf]}"
model_src="${2:-}"
zentrale=de.ki-basis.zentrale
agent=de.ki-basis.agent
data_root="/Library/Application Support/KI-Basis"
zentrale_dir="$data_root/Zentrale"
agent_dir="$data_root/Agent"
logs=/Library/Logs/KI-Basis
dashboard=http://127.0.0.1:3000 # loopback dashboard port; it forwards /admin/ to the API like the browser does
gateway=https://127.0.0.1:8443  # must match the gateway certificate (issued for 127.0.0.1)
node_id=ci-node
model_dir="/Library/Application Support/KI-Basis-CI" # outside the install folders, readable by the service account
model_file="$model_dir/test-model.gguf"
ca_file="${RUNNER_TEMP:-/tmp}/ki-basis-ca.crt"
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
cleanup() {
  local code=$?
  [ "$code" -eq 0 ] || diagnostics
  rm -f "$ca_file"
  [ -z "$model_src" ] || sudo rm -rf "$model_dir"
  return "$code"
}
trap cleanup EXIT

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

api_key=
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

node_ready() {
  admin GET /admin/overview && [ "$status" = 200 ] &&
    jq -e --arg id "$node_id" '.nodes[] | select(.id == $id and .state == "ready")' "$body_file" >/dev/null
}

# One field of this node's last report, e.g. .backend (empty if there is none yet).
node_report_field() {
  admin GET /admin/overview && [ "$status" = 200 ] || return 1
  jq -r --arg id "$node_id" ".devices[] | select(.id == \$id and (.revoked | not)) | .report$1 // empty" "$body_file"
}
node_has_sha() { [ -n "$(node_report_field .local_sha256)" ]; }

# Must exist before the agent starts: it reads settings.json only at startup. No binary is set, so the agent fetches
# the llama.cpp runtime from its allowlist. The file belongs to the service account like the agent's own copy.
install_test_model() {
  sudo mkdir -p "$model_dir"
  sudo cp "$model_src" "$model_file"
  sudo chmod -R a+rX "$model_dir"
  jq -nc --arg model "$model_file" --arg models "$agent_dir/models" \
    '{engine: "http://127.0.0.1:8082", models: $models, existing_model: $model}' |
    sudo tee "$agent_dir/settings.json" >/dev/null
  sudo chown _kibasis "$agent_dir/settings.json"
  sudo chmod 600 "$agent_dir/settings.json"
  old_pid=$(daemon_field "$agent" pid)
  sudo launchctl kickstart -k "system/$agent"
  wait_until 60 'Agent läuft mit den Modell-Einstellungen in einem neuen Prozess' agent_restarted
  wait_until 60 'Agent wartet nach dem Neustart unverbunden' agent_waiting
}

# One authenticated gateway call that must answer 200 with a non-empty text at the given jq path.
gateway_chat() { # NAME PATH JSON TEXT_JQ_PATH
  api POST "$gateway$2" "$3" -H "Authorization: Bearer $api_key" --cacert "$ca_file"
  [ "$status" = 200 ] || die "$1: HTTP $status $(body)"
  jq -e "$4 | select(type == \"string\" and length > 0)" "$body_file" >/dev/null || die "$1: Antwort ohne Text: $(body)"
  echo "$1: OK"
}

# Real inference like the dashboard's setup: approve the agent's own file by SHA-256, start it, ask through the gateway.
test_inference() {
  local hw_backend sha runtime_backend running_backend
  wait_until 120 'Agent meldet die SHA-256 der Modelldatei' node_has_sha
  # Read before the engine starts: what the agent detected on this machine.
  hw_backend=$(node_report_field .backend)
  sha=$(node_report_field .local_sha256)
  # The plan uses the CPU like the Windows smoke: GitHub's macOS VMs may have no usable Metal device.
  admin POST "/admin/nodes/$node_id/action" "{\"action\":\"start\",\"gpu\":\"cpu\",\"approve_sha256\":\"$sha\"}"
  [ "$status" = 202 ] || die "Modell starten: HTTP $status $(body)"
  # Runtime download (GitHub), checksum, engine start: generous limit.
  wait_until 900 'Knoten ist bereit' node_ready

  # The runtime build the agent chose for this machine, and what the running engine reports.
  agent_setup GET /setup/status
  [ "$status" = 200 ] || die "setup/status: HTTP $status $(body)"
  runtime_backend=$(body | jq -r '.runtime.backend // ""')
  running_backend=$(node_report_field .backend)
  echo "Backend: Hardware=${hw_backend:-?} Laufzeit=${runtime_backend:-?} laufende Engine=${running_backend:-?}"
  if [ "$(uname -m)" = arm64 ]; then
    [ "$hw_backend" = metal ] || die "Apple Silicon: Hardware-Backend ist nicht metal: ${hw_backend:-leer}"
    [ "$runtime_backend" = metal ] || die "Apple Silicon: Laufzeit ist nicht metal: ${runtime_backend:-leer}"
  fi

  admin POST /admin/keys '{"owner":"ci-smoke"}'
  api_key=$(body | jq -r '.key // empty')
  case "$api_key" in kb_*) ;; *) die "API-Schlüssel wurde nicht erzeugt: HTTP $status" ;; esac
  # The gateway certificate is signed by the installation CA; it is trusted for these calls only.
  sudo cat "$zentrale_dir/pki/ca.crt" >"$ca_file" || die 'CA-Zertifikat fehlt'
  gateway_chat 'chat/completions' /v1/chat/completions \
    '{"model":"local-gguf","max_tokens":8,"messages":[{"role":"user","content":"Once upon a time"}]}' '.choices[0].message.content'
  gateway_chat 'api/chat' /api/chat \
    '{"model":"local-gguf","stream":false,"options":{"num_predict":8},"messages":[{"role":"user","content":"Once upon a time"}]}' \
    '.message.content'
}

# The dashboard retries the enrollment until the freshly started agent answers; so does this.
enroll() {
  local json="{\"id\":\"$node_id\",\"gateway\":\"$gateway\",\"capacity\":1}"
  [ -z "$model_src" ] || json="{\"id\":\"$node_id\",\"gateway\":\"$gateway\",\"capacity\":1,\"model\":\"local-gguf\"}"
  admin POST /admin/local-agent "$json"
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

if [ -n "$model_src" ]; then
  step 'Testmodell einrichten (eigene GGUF-Datei, Agent neu starten)'
  install_test_model
fi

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

if [ -n "$model_src" ]; then
  step 'Echte Inferenz: eigene GGUF-Datei, Laufzeit-Download, Antwort über das Gateway'
  test_inference
fi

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

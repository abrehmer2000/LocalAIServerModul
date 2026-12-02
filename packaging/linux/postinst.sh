#!/bin/sh
# Creates the service account and starts the Zentrale; the agent stays off until a server is set up from the dashboard.
set -e
if ! getent passwd ki-basis >/dev/null 2>&1; then
    useradd --system --user-group --home-dir /var/lib/ki-basis --shell /usr/sbin/nologin ki-basis
fi
# GPU access for the agent: only groups that exist go into the drop-in, so a headless host never fails the unit.
groups=""
for group in video render; do
    if getent group "$group" >/dev/null 2>&1; then
        usermod -a -G "$group" ki-basis || true
        groups="$groups $group"
    fi
done
dropin=/etc/systemd/system/ki-basis-agent.service.d
if [ -n "$groups" ]; then
    mkdir -p "$dropin"
    printf '[Service]\nSupplementaryGroups=%s\n' "${groups# }" > "$dropin/10-gpu-groups.conf"
else
    rm -f "$dropin/10-gpu-groups.conf"
fi
install -d -o ki-basis -g ki-basis -m 0750 /var/lib/ki-basis
if [ -d /run/systemd/system ]; then
    systemctl daemon-reload || true
    if [ -z "$2" ]; then
        systemctl enable --now ki-basis-zentrale.service || echo "KI-Basis: Zentrale konnte nicht gestartet werden (journalctl -u ki-basis-zentrale)." >&2
    else
        systemctl try-restart ki-basis-zentrale.service ki-basis-agent.service || true
    fi
fi
echo "KI-Basis installed. Open the dashboard from the application menu (KI-Basis öffnen) or run: ki-basis open"

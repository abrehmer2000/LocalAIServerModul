#!/bin/sh
# Creates the service account; units are deliberately not enabled or started before the operator has configured them.
set -e
if ! getent passwd ki-basis >/dev/null 2>&1; then
    useradd --system --user-group --home-dir /var/lib/ki-basis --shell /usr/sbin/nologin ki-basis
fi
# GPU access for the agent; groups may not exist on headless servers.
for group in video render; do
    if getent group "$group" >/dev/null 2>&1; then usermod -a -G "$group" ki-basis || true; fi
done
install -d -o ki-basis -g ki-basis -m 0750 /var/lib/ki-basis
if [ -d /run/systemd/system ]; then systemctl daemon-reload || true; fi
echo "KI-Basis installed. Start the Zentrale with: systemctl enable --now ki-basis-zentrale; open the dashboard with: ki-basis open"

#!/bin/sh
# Stops the services on removal but not on upgrade; data in /var/lib/ki-basis is kept.
set -e
case "$1" in
    remove|0)
        if [ -d /run/systemd/system ]; then
            systemctl disable --now ki-basis-zentrale.service ki-basis-agent.service >/dev/null 2>&1 || true
        fi
        ;;
esac

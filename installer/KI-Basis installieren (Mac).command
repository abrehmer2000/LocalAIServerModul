#!/bin/sh
# Doppelklick startet die Installation von KI-Basis auf diesem Mac.
# Die eigentliche Arbeit erledigt bootstrap/bootstrap-unix.sh.
exec sh "$(dirname -- "$0")/bootstrap/bootstrap-unix.sh" "$@"

#!/bin/sh
# Doppelklick (bzw. Rechtsklick > "Als Programm ausführen") startet die
# Installation von KI-Basis unter Linux.
# Die eigentliche Arbeit erledigt bootstrap/bootstrap-unix.sh.
exec sh "$(dirname -- "$0")/bootstrap/bootstrap-unix.sh" "$@"

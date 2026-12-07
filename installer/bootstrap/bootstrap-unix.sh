#!/bin/sh
# Bootstrap for macOS and Linux, started by the double-click files in the
# installer folder. It does only what cannot be done in Go:
#
#   1. make its progress visible (Linux file managers start scripts without
#      a window),
#   2. download the Go toolchain pinned in toolchain.txt and verify its
#      SHA-256 checksum,
#   3. build the installer with that toolchain and hand over to it.
#
# Everything else lives in the installer program (installer/cmd/installer).
# bootstrap-windows.ps1 is the Windows counterpart; keep both in step.
#
# Failures go through fail(), not through "set -e" alone: POSIX shells
# silently disable "set -e" inside if/&&/|| contexts.

set -eu

script_path=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)/$(basename -- "$0")
script_dir=$(dirname -- "$script_path")
installer_dir=$(dirname -- "$script_dir")
source_dir=$(dirname -- "$installer_dir")
lock_file=$script_dir/toolchain.txt

# say prints each argument on its own line; '' gives an empty line.
say() {
	printf '%s\n' "$@"
}

fail() {
	printf '\nFehler: %s\n' "$*" >&2
	exit 1
}

# A double-clicked script on Linux runs without a terminal, so the user would
# see nothing. Reopen it once in a terminal emulator of a graphical session.
ensure_visible_window() {
	[ "$(uname -s)" = Linux ] || return 0
	[ -t 1 ] && return 0
	[ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ] || return 0
	[ -z "${KI_BASIS_BOOTSTRAP_WINDOW:-}" ] || return 0
	KI_BASIS_BOOTSTRAP_WINDOW=1
	export KI_BASIS_BOOTSTRAP_WINDOW
	for terminal in x-terminal-emulator gnome-terminal konsole xfce4-terminal xterm; do
		command -v "$terminal" >/dev/null 2>&1 || continue
		case $terminal in
		gnome-terminal) exec gnome-terminal -- sh "$script_path" "$@" ;;
		xfce4-terminal) exec xfce4-terminal -x sh "$script_path" "$@" ;;
		*) exec "$terminal" -e sh "$script_path" "$@" ;;
		esac
	done
	# No terminal emulator: carry on without a window; the browser still opens.
}

on_exit() {
	status=$?
	if [ "$status" -eq 0 ]; then
		say '' 'Dieses Fenster kann jetzt geschlossen werden.'
	else
		say '' 'Die Installation wurde nicht abgeschlossen.'
		if [ -t 0 ]; then
			printf 'Zum Schließen die Eingabetaste drücken. '
			read -r _
		fi
	fi
	exit "$status"
}

detect_platform() {
	case $(uname -s) in
	Darwin) os=darwin ;;
	Linux) os=linux ;;
	*) fail "Dieses Betriebssystem wird nicht unterstützt: $(uname -s)" ;;
	esac
	case $(uname -m) in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) fail "Dieser Prozessor wird nicht unterstützt: $(uname -m)" ;;
	esac
	# A Terminal running under Rosetta reports x86_64 on Apple Silicon.
	if [ "$os" = darwin ] && [ "$arch" = amd64 ] &&
		[ "$(sysctl -in sysctl.proc_translated 2>/dev/null || true)" = 1 ]; then
		arch=arm64
	fi
	platform=$os-$arch
}

choose_cache_dir() {
	: "${HOME:?HOME ist nicht gesetzt}"
	if [ "$os" = darwin ]; then
		cache_dir=$HOME/Library/Caches/KI-Basis/installer
	else
		cache_dir=${XDG_CACHE_HOME:-$HOME/.cache}/KI-Basis/installer
	fi
	mkdir -p "$cache_dir" || fail "Der Ordner $cache_dir kann nicht angelegt werden."
}

read_lock() {
	go_source='' go_version='' go_archive='' go_checksum=''
	while read -r key value checksum; do
		case $key in
		source) go_source=$value ;;
		version) go_version=$value ;;
		"$platform")
			go_archive=$value
			go_checksum=$checksum
			;;
		esac
	done <"$lock_file"
	case $go_source in https://*/) ;; *) fail "toolchain.txt: ungültige Quelle." ;; esac
	[ -n "$go_version" ] && [ -n "$go_archive" ] || fail "toolchain.txt: kein Eintrag für $platform."
	case $go_checksum in *[!0-9a-f]* | '') fail "toolchain.txt: ungültige Prüfsumme." ;; esac
	[ "${#go_checksum}" -eq 64 ] || fail "toolchain.txt: ungültige Prüfsumme."
}

download() {
	url=$1
	target=$2
	if command -v curl >/dev/null 2>&1; then
		curl --fail --location --proto '=https' --proto-redir '=https' --tlsv1.2 \
			--retry 3 --progress-bar --output "$target" "$url"
	elif command -v wget >/dev/null 2>&1; then
		wget --https-only --tries=3 --quiet --show-progress --output-document="$target" "$url"
	else
		fail "Zum Herunterladen wird curl oder wget benötigt."
	fi
}

sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum -- "$1" | cut -d ' ' -f 1
	else
		shasum -a 256 -- "$1" | cut -d ' ' -f 1
	fi
}

# The toolchain directory only appears through the final mv, so an existing
# directory always holds a complete, verified toolchain.
install_toolchain() {
	toolchain_dir=$cache_dir/toolchains/$go_version
	go_binary=$toolchain_dir/go/bin/go
	if [ -x "$go_binary" ]; then
		say "Go ${go_version#go} ist bereits vorbereitet."
		return 0
	fi
	mkdir -p "$cache_dir/downloads" "$cache_dir/toolchains"
	archive=$cache_dir/downloads/$go_archive.partial
	say "Lade Go ${go_version#go} herunter (etwa 70 MB) …"
	download "$go_source$go_archive" "$archive" ||
		fail "Der Download ist fehlgeschlagen. Bitte die Internetverbindung prüfen."
	if [ "$(sha256_of "$archive")" != "$go_checksum" ]; then
		rm -f -- "$archive"
		fail "Die Prüfsumme des Downloads stimmt nicht. Die Datei wurde gelöscht."
	fi
	unpack_dir=$toolchain_dir.partial.$$
	rm -rf -- "$unpack_dir"
	mkdir -p "$unpack_dir"
	tar -xzf "$archive" -C "$unpack_dir" || fail "Go konnte nicht entpackt werden."
	rm -f -- "$archive"
	if ! mv -- "$unpack_dir" "$toolchain_dir" 2>/dev/null; then
		rm -rf -- "$unpack_dir" # another run finished first
	fi
	[ -x "$go_binary" ] || fail "Go wurde nicht vollständig entpackt."
}

# The environment matches internal/gobuild/settings.go; a Go test checks that
# every variable set there is set here as well.
build_installer() {
	installer_binary=$cache_dir/bin/ki-basis-installer
	say "Der Installer wird vorbereitet …"
	(
		export GOOS='' GOARCH='' CGO_ENABLED=0 GOTOOLCHAIN=local GOENV=off GOWORK=off \
			GOFLAGS='-trimpath -modcacherw' GOROOT='' \
			GOPATH="$cache_dir/gopath" GOMODCACHE="$cache_dir/gomodcache" GOCACHE="$cache_dir/gocache" \
			GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org \
			GOPRIVATE='' GONOPROXY='' GONOSUMDB='' GOINSECURE='' GOEXPERIMENT='' \
			HOME="$cache_dir/home" XDG_CONFIG_HOME="$cache_dir/home/.config" APPDATA="$cache_dir/home/AppData"
		# No telemetry: it would write counters and start a background process
		# that outlives the build. The setting applies to all later builds
		# with this cache, including those of the installer.
		"$go_binary" telemetry off &&
			"$go_binary" build -C "$installer_dir" -o "$installer_binary" ./cmd/installer
	) || fail "Der Installer konnte nicht gebaut werden."
}

main() {
	ensure_visible_window "$@"
	trap on_exit EXIT
	say 'KI-Basis Installation' ''
	detect_platform
	choose_cache_dir
	read_lock
	install_toolchain
	build_installer
	"$installer_binary" -source "$source_dir" -go "$go_binary" -cache "$cache_dir" "$@"
}

main "$@"

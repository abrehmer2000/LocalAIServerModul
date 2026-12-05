#!/usr/bin/env bash
# Shared by release.yml (macos) and ci.yml (macos-pkg): the pkg must be built exactly the same way in both.
#   build_macos_pkg.sh stage            universal binary, documents (env DOCS), LaunchDaemons and app into work/pkgroot
#   build_macos_pkg.sh pkg VERSION OUT  pkgbuild + productbuild into the file OUT (env APPLE_INSTALLER_ID signs it)
# The release job signs work/pkgroot/usr/local/bin/ki-basis between the two steps.
set -euo pipefail

root=work/pkgroot
case "${1:-}" in
stage)
  mkdir -p work/docs dist "$root/usr/local/bin" "$root/Library/LaunchDaemons" \
    "$root/usr/local/share/doc/ki-basis" "$root/Applications/KI-Basis.app/Contents/MacOS"
  python3 scripts/collect_licenses.py --output work/docs/THIRD-PARTY-NOTICES.txt
  for d in $DOCS; do [ "$d" = THIRD-PARTY-NOTICES.txt ] || cp "$d" work/docs/; done
  for arch in amd64 arm64; do
    GOOS=darwin GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -ldflags="${KB_LDFLAGS:-}" -o "work/ki-basis-$arch" ./cmd/ki-basis
  done
  lipo -create -output "$root/usr/local/bin/ki-basis" work/ki-basis-amd64 work/ki-basis-arm64
  cp packaging/macos/de.ki-basis.*.plist "$root/Library/LaunchDaemons/"
  cp work/docs/* "$root/usr/local/share/doc/ki-basis/"
  cp packaging/macos/app/Info.plist "$root/Applications/KI-Basis.app/Contents/Info.plist"
  cp packaging/macos/app/KI-Basis "$root/Applications/KI-Basis.app/Contents/MacOS/KI-Basis"
  chmod +x "$root/usr/local/bin/ki-basis" "$root/Applications/KI-Basis.app/Contents/MacOS/KI-Basis"
  ;;
pkg)
  version="${2#v}"
  pkgbuild --root "$root" --identifier de.ki-basis.pkg --version "$version" \
    --scripts packaging/macos/scripts --install-location / work/component.pkg
  sed "s/@VERSION@/$version/" packaging/macos/distribution.xml > work/distribution.xml
  sign=() # ${sign[@]+…} below keeps an empty array legal under set -u in macOS's bash 3.2
  if [ -n "${APPLE_INSTALLER_ID:-}" ]; then sign=(--sign "$APPLE_INSTALLER_ID"); fi
  productbuild --distribution work/distribution.xml --package-path work ${sign[@]+"${sign[@]}"} "$3"
  ;;
*)
  echo "usage: $0 stage | pkg VERSION OUT" >&2
  exit 2
  ;;
esac

#!/usr/bin/env bash
# Shared by release.yml and ci.yml (windows-msi): the MSI must be built exactly the same way in both.
#   build_windows_msi.sh stage            documents (env DOCS) and the GUI-subsystem executable into work/
#   build_windows_msi.sh msi VERSION OUT  WiX build of work/ki-basis.exe into the file OUT
# The release job signs work/ki-basis.exe between the two steps.
set -euo pipefail

case "${1:-}" in
stage)
  mkdir -p work/docs dist
  python3 scripts/collect_licenses.py --output work/docs/THIRD-PARTY-NOTICES.txt
  for d in $DOCS; do [ "$d" = THIRD-PARTY-NOTICES.txt ] || cp "$d" work/docs/; done
  GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-H=windowsgui ${KB_LDFLAGS:-}" -o work/ki-basis.exe ./cmd/ki-basis
  ;;
msi)
  wix build -arch x64 -d "Version=$2" -d Binary=work/ki-basis.exe -d DocsDir=work/docs \
    -ext WixToolset.UI.wixext -ext WixToolset.Firewall.wixext \
    packaging/windows/ki-basis.wxs -o "$3"
  ;;
*)
  echo "usage: $0 stage | msi VERSION OUT" >&2
  exit 2
  ;;
esac

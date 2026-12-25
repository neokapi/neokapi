#!/usr/bin/env bash
#
# binary-licenses.sh: write the license texts of the libraries one of our
# binaries is built from.
#
# A download of a command-line binary carries the file beside the binary
# (scripts/package-cli.sh). A desktop app holds it inside: the file goes into
# the frontend's dist directory before `go build` embeds that, and Settings
# shows it. An update of a desktop app replaces the app and nothing else, so a
# file beside it would not reach the people who update.
#
# release.yml and release-bowrain.yml pass the binary after a build, so a
# library that is in the binary and missing from the file fails the release.
# scripts/check-archive-licenses.sh runs this for every platform on each pull
# request, where no binary exists.
#
# Usage: binary-licenses.sh <kapi|kapi-bowrain|kapi-desktop|bowrain-desktop> <goos> <goarch> <out-file> [binary]
set -euo pipefail

name="${1:?name of the binary required}"
goos="${2:?goos required}"
goarch="${3:?goarch required}"
out="${4:?output file required}"
binary="${5:-}"

# The module that holds the binary, its package there, and the build tags of
# the release.
case "$name" in
  kapi)            module=kapi              package=./cmd/kapi         tags=fts5 ;;
  kapi-bowrain)    module=bowrain/plugin    package=./cmd/kapi-bowrain tags=fts5 ;;
  kapi-desktop)    module=apps/kapi-desktop package=.                  tags=production,fts5 ;;
  bowrain-desktop) module=bowrain           package=./apps/bowrain     tags=production ;;
  *) echo "binary-licenses.sh: unknown binary '$name'" >&2; exit 1 ;;
esac

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
texts=packaging/licenses
args=(-text "ICU=$texts/ICU.txt")
# The Windows binaries link their C runtime statically (cgo_ldflags in the
# release matrix). The other platforms load the system's.
if [ "$goos" = windows ]; then
  args+=(-text "MinGW-w64 runtime=$texts/MinGW-w64-runtime.txt" -text "winpthreads=$texts/winpthreads.txt")
fi

# The generator runs on this machine whatever platform the binary is for, so a
# GOOS the caller exports must not reach `go build`.
unset GOOS GOARCH
case "$name" in
  # An app shows this file on its own, so the file starts with the app's license.
  kapi-desktop)
    args+=(-own "Kapi=LICENSE" -text "goldmark, adapted=core/formats/markdown/internal/gfm/NOTICE") ;;
  bowrain-desktop) args+=(-own "Bowrain=bowrain/LICENSE") ;;
esac
# The packages in a desktop app's frontend bring their own texts
# (dist/licenses/packages.md), but for the few that ship none.
case "$name" in *-desktop)
  while IFS= read -r file; do
    package_name=${file#"$repo_root/$texts/packages/"}
    args+=(-text "${package_name%.txt}=${file#"$repo_root/"}")
  done < <(find "$repo_root/$texts/packages" -name '*.txt' | LC_ALL=C sort)
esac
tool=$(mktemp -d)
trap 'rm -rf "$tool"' EXIT
( cd "$repo_root" && CGO_ENABLED=0 go build -trimpath -o "$tool/thirdparty$(go env GOEXE)" ./scripts/thirdparty )

abs() { case "$1" in /* | ?:*) printf '%s' "$1" ;; *) printf '%s/%s' "$PWD" "$1" ;; esac; }
out=$(abs "$out")
[ -z "$binary" ] || args+=(-binary "$(abs "$binary")")
cd "$repo_root"
"$tool/thirdparty$(go env GOEXE)" -C "$module" -tags "$tags" -goos "$goos" -goarch "$goarch" \
  -added "$texts/modules" "${args[@]}" -o "$out" "$package"

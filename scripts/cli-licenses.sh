#!/usr/bin/env bash
#
# cli-licenses.sh: write THIRD_PARTY_LICENSES.txt for one command-line binary,
# the license texts of the libraries it is built from. Every download of the
# binary carries the file (scripts/package-cli.sh).
#
# release.yml and release-bowrain.yml run it right after a build and pass the
# binary, so a library that is in the binary and missing from the file fails the
# release. scripts/check-archive-licenses.sh runs it for every platform on each
# pull request, where no binary exists.
#
# Usage: cli-licenses.sh <kapi|kapi-bowrain> <goos> <goarch> <out-file> [binary]
set -euo pipefail

name="${1:?kapi or kapi-bowrain required}"
goos="${2:?goos required}"
goarch="${3:?goarch required}"
out="${4:?output file required}"
binary="${5:-}"

case "$name" in
  kapi)         module=kapi ;;
  kapi-bowrain) module=bowrain/plugin ;;
  *) echo "cli-licenses.sh: unknown binary '$name'" >&2; exit 1 ;;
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
tool=$(mktemp -d)
trap 'rm -rf "$tool"' EXIT
( cd "$repo_root" && CGO_ENABLED=0 go build -trimpath -o "$tool/thirdparty$(go env GOEXE)" ./scripts/thirdparty )

abs() { case "$1" in /* | ?:*) printf '%s' "$1" ;; *) printf '%s/%s' "$PWD" "$1" ;; esac; }
out=$(abs "$out")
[ -z "$binary" ] || args+=(-binary "$(abs "$binary")")
cd "$repo_root"
"$tool/thirdparty$(go env GOEXE)" -C "$module" -tags fts5 -goos "$goos" -goarch "$goarch" \
  -added "$texts/modules" "${args[@]}" -o "$out" "./cmd/$name"

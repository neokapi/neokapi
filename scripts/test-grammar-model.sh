#!/usr/bin/env bash
# Run the grammar rule of `kapi check` with its real model on this system.
#
#   scripts/test-grammar-model.sh <archive of the kapi-check plugin>
#
# The archive is the one that scripts/package-check-plugin.sh writes for this
# system. The test (kapi/e2e/grammar_model_test.go) builds kapi, installs the
# plugin, downloads the model from its publisher with `kapi models pull`, and
# compares the findings and their positions. KAPI_MODELS_CACHE keeps the model
# files for the next run.
#
# `go test` also exits 0 for a skipped test and for a pattern that matches no
# test, so this script fails unless the output has the PASS line of the test.
set -euo pipefail

readonly TEST=TestGrammarCheckWithItsModel

if [ "$#" -ne 1 ]; then
  echo "usage: $0 <archive of the kapi-check plugin>" >&2
  exit 2
fi
tarball="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"
# A Windows program opens no path in the form /d/a/file.
if command -v cygpath >/dev/null 2>&1; then
  tarball="$(cygpath -m "$tarball")"
fi

cd "$(dirname "$0")/.."
log="$(mktemp)"
trap 'rm -f "$log"' EXIT

KAPI_CHECK_TARBALL="$tarball" \
  go test -tags "fts5,e2e,onnx" -trimpath -count=1 -v -run "^${TEST}\$" ./kapi/e2e/ 2>&1 | tee "$log"
if ! grep -q "^--- PASS: ${TEST} " "$log"; then
  echo "test-grammar-model: ${TEST} did not run" >&2
  exit 1
fi

#!/usr/bin/env bash
# Check that a built program contains the telemetry key.
#
# The Go linker drops an -X flag for a variable that does not exist, and prints
# nothing. A renamed package or variable would then ship programs that can never
# send usage data, and the missing data would look like features nobody uses.
set -euo pipefail

if [[ $# -ne 2 || -z "$1" || -z "$2" ]]; then
  echo "usage: check-telemetry-key.sh <binary> <key>" >&2
  exit 2
fi
if ! grep -a -F -q -e "$2" -- "$1"; then
  echo "check-telemetry-key: $1 does not contain the telemetry key (host/telemetry.apiKey)" >&2
  exit 1
fi
echo "check-telemetry-key: $1 has the key"

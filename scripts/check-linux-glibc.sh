#!/usr/bin/env bash
# Inspect the final ELF version requirements, including libm and libc.
set -euo pipefail
export LC_ALL=C
minimum=2.28

check_versions() {
  local versions
  versions=$(awk '{ for (i=1; i<NF; i++) if ($i=="Name:" && $(i+1) ~ /^GLIBC_/) print $(i+1) }' | sort -Vu)
  if [[ -z "$versions" ]]; then
    echo "No glibc version requirements found" >&2
    return 1
  fi
  if ! printf '%s\n' "$versions" "GLIBC_$minimum" | sort -VC; then
    echo "The binary requires ${versions##*$'\n'} and must run with glibc $minimum" >&2
    return 1
  fi
}

if [[ "${1:-}" == --self-test ]]; then
  check_versions <<< $'Name: GLIBC_2.28\nName: GLIBC_2.9\nName: GLIBCXX_3.4.25'
  failed=0
  for dep in "libc6 (>= $minimum)" "glibc >= $minimum"; do
    if ! grep -Fq "$dep" packaging/nfpm.yaml; then
      echo "Missing package dependency $dep" >&2
      failed=1
    fi
  done
  for invalid in GLIBC_2.38 GLIBC_2.28.1 GLIBC_ABI_DT_RELR GLIBC_PRIVATE GLIBCXX_3.4; do
    if check_versions <<< "Name: $invalid" 2>/dev/null; then
      echo "Unexpectedly accepted $invalid" >&2
      failed=1
    fi
  done
  (( failed == 0 )) || exit 1
  echo "glibc version check passed its self-test"
  exit 0
fi

readelf --version-info --wide "${1:?usage: check-linux-glibc.sh <ELF binary>}" | check_versions

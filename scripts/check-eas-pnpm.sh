#!/usr/bin/env bash
# Guard: every EAS build profile of the mobile app installs the pnpm the
# repository pins.
#
#   scripts/check-eas-pnpm.sh              check the repository
#   scripts/check-eas-pnpm.sh --self-test  prove it on scratch files
#
# The root package.json pins pnpm in "packageManager", and pnpm refuses to
# install under any other version. EAS builders bring their own pnpm, so each
# build profile in bowrain/mobile/eas.json names the version in "pnpm" (a
# profile may inherit it through "extends"). When the pin moves and eas.json
# does not, nothing in CI fails: the next store build stops in its install
# phase with "This project is configured to use <pin> of pnpm".
#
# Exit status: 0 every profile installs the pinned pnpm, 1 one does not,
# 2 a file is missing or unreadable.
set -uo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# check <package.json> <eas.json> prints one line per profile whose pnpm
# differs from the pin and exits 1 when there is one.
check() {
  node - "$1" "$2" <<'JS'
const fs = require("fs");
const [pkgPath, easPath] = process.argv.slice(2);
let pkg, eas;
try {
  pkg = JSON.parse(fs.readFileSync(pkgPath, "utf8"));
  eas = JSON.parse(fs.readFileSync(easPath, "utf8"));
} catch (err) {
  console.error(`check-eas-pnpm: ${err.message}`);
  process.exit(2);
}
const m = /^pnpm@([^+]+)/.exec(pkg.packageManager || "");
if (!m) {
  console.error(`check-eas-pnpm: ${pkgPath} pins no pnpm in "packageManager"`);
  process.exit(2);
}
const pin = m[1];
const profiles = eas.build || {};
const resolve = (name, seen = new Set()) => {
  if (seen.has(name) || !profiles[name]) return undefined;
  seen.add(name);
  const p = profiles[name];
  return p.pnpm ?? (p.extends ? resolve(p.extends, seen) : undefined);
};
let bad = 0;
for (const name of Object.keys(profiles)) {
  const got = resolve(name);
  if (got !== pin) {
    console.error(`check-eas-pnpm: build profile "${name}" installs pnpm ${got ?? "(the builder's default)"}, but package.json pins ${pin}`);
    bad = 1;
  }
}
process.exit(bad);
JS
}

self_test() {
  local tmp rc fails=0
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' RETURN
  printf '{"packageManager":"pnpm@12.30.1"}\n' >"$tmp/package.json"

  expect() { # expect <want-exit> <label> <eas.json body>
    printf '%s\n' "$3" >"$tmp/eas.json"
    check "$tmp/package.json" "$tmp/eas.json" 2>/dev/null
    rc=$?
    if [ "$rc" -eq "$1" ]; then
      echo "✓ self-test: $2"
    else
      echo "✗ self-test: $2 (exit $rc, want $1)"
      fails=1
    fi
  }

  expect 0 "every profile names the pin" \
    '{"build":{"a":{"pnpm":"12.30.1"},"b":{"pnpm":"12.30.1"}}}'
  expect 0 "a profile inherits the pin through extends" \
    '{"build":{"a":{"pnpm":"12.30.1"},"b":{"extends":"a"}}}'
  expect 1 "a profile with no pnpm fails" \
    '{"build":{"a":{"pnpm":"12.30.1"},"b":{}}}'
  expect 1 "a profile with another pnpm fails" \
    '{"build":{"a":{"pnpm":"11.28.10"}}}'
  expect 1 "an extends cycle with no pnpm fails" \
    '{"build":{"a":{"extends":"b"},"b":{"extends":"a"}}}'
  expect 2 "an unreadable eas.json is an error" \
    'not json'
  return "$fails"
}

if [ "${1:-}" = "--self-test" ]; then
  self_test
  exit $?
fi

for f in package.json bowrain/mobile/eas.json; do
  if [ ! -f "$root/$f" ]; then
    echo "check-eas-pnpm: $f is missing" >&2
    exit 2
  fi
done
check "$root/package.json" "$root/bowrain/mobile/eas.json"

#!/bin/bash
# require-node-modules.sh: fail when this checkout's node_modules is missing or
# no longer matches pnpm-lock.yaml.
#
# A git worktree under .claude/worktrees/ sits inside the main checkout, so
# Node resolves a package it lacks from the main checkout's node_modules. The
# frontend suites, the oxfmt tests in host/ and the js/wasm store suites then
# run against whatever the main checkout last installed, and fail or pass for
# reasons the diff does not explain. `make pre-push` runs this first and stops
# until `vp install` has run in this checkout. It never installs anything.
#
# pnpm keeps a copy of the lockfile it installed from in node_modules/.pnpm/
# lock.yaml. A pnpm 12 lockfile holds two YAML documents, the package manager's
# and the workspace's, and the copy holds the workspace document alone, byte for
# byte. The installed tree is current when the copy equals the lockfile's last
# document.
#
# Usage:
#   ./scripts/require-node-modules.sh              # check this checkout
#   ./scripts/require-node-modules.sh --self-test  # check the checks on fixtures

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# check_root prints what is wrong with the installed tree under $1, and
# returns 1 when something is, 0 when it matches the lockfile.
check_root() {
    local root="$1"
    local wanted="$root/pnpm-lock.yaml"
    local current="$root/node_modules/.pnpm/lock.yaml"
    if [ ! -f "$current" ]; then
        echo "error: this checkout has no node_modules of its own."
        return 1
    fi
    # The line of the last document separator, or 0 when the lockfile holds
    # one document.
    local last_sep
    last_sep=$({ grep -n '^---$' "$wanted" || true; } | tail -n 1 | cut -d: -f1)
    if ! tail -n +"$(( ${last_sep:-0} + 1 ))" "$wanted" | cmp -s - "$current"; then
        echo "error: node_modules does not match pnpm-lock.yaml."
        return 1
    fi
    return 0
}

self_test() {
    local tmp failures=0
    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' RETURN

    # expect <name> <want status> <root>
    expect() {
        local got=0
        check_root "$3" > /dev/null || got=$?
        if [ "$got" -ne "$2" ]; then
            echo "self-test: $1: exit $got, want $2" >&2
            failures=$((failures + 1))
        fi
    }

    local workspace='lockfileVersion: '"'"'9.0'"'"'
importers:
  .: {}'
    local manager='---
lockfileVersion: '"'"'9.0'"'"'
importers:
  .:
    packageManagerDependencies: {}
'

    mkdir -p "$tmp/missing"
    printf '%s---\n%s\n' "$manager" "$workspace" > "$tmp/missing/pnpm-lock.yaml"
    expect "no node_modules" 1 "$tmp/missing"

    mkdir -p "$tmp/current/node_modules/.pnpm"
    printf '%s---\n%s\n' "$manager" "$workspace" > "$tmp/current/pnpm-lock.yaml"
    printf '%s\n' "$workspace" > "$tmp/current/node_modules/.pnpm/lock.yaml"
    expect "installed from this lockfile" 0 "$tmp/current"

    mkdir -p "$tmp/stale/node_modules/.pnpm"
    printf '%s---\n%s\n  web: {}\n' "$manager" "$workspace" > "$tmp/stale/pnpm-lock.yaml"
    printf '%s\n' "$workspace" > "$tmp/stale/node_modules/.pnpm/lock.yaml"
    expect "lockfile changed since the install" 1 "$tmp/stale"

    mkdir -p "$tmp/single/node_modules/.pnpm"
    printf '%s\n' "$workspace" > "$tmp/single/pnpm-lock.yaml"
    printf '%s\n' "$workspace" > "$tmp/single/node_modules/.pnpm/lock.yaml"
    expect "one-document lockfile" 0 "$tmp/single"

    if [ "$failures" -gt 0 ]; then
        echo "require-node-modules: self-test failed ($failures)" >&2
        return 1
    fi
    echo "require-node-modules: self-test passed"
}

if [ "${1:-}" = "--self-test" ]; then
    self_test
    exit $?
fi

if ! msg=$(check_root "$ROOT_DIR"); then
    echo "$msg" >&2
    echo "       Run 'vp install' at the repository root, then run the checks again." >&2
    exit 1
fi

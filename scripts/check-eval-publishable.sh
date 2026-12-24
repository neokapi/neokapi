#!/usr/bin/env bash
#
# check-eval-publishable.sh — Refuse to publish a sweep that carries a secret.
#
# Usage:
#   ./scripts/check-eval-publishable.sh [dir]        # default: bench/results/skill-eval
#   ./scripts/check-eval-publishable.sh --self-test  # prove it on scratch folders
#
# A folder named on the command line must exist and hold a file: a guard whose
# folder has moved would otherwise pass without reading anything. The default
# folder is untracked and exists only after a sweep, so its absence is fine.
#
# Exit status: 0 nothing found, 1 something found, 2 the named folder is
# missing or empty.
#
# Eval transcripts are no longer capped: every tool result is recorded whole. The
# agents that produce them run with bypassPermissions, a shell, and $HOME — so
# one *could* read a credential file and print it, and the result would reach
# whoever reads the eval. The skill eval's go to a public CDN; the authoring
# lab's are committed to this repository, which is a shorter path to the same
# place, so both are checked.
#
# The environment allow-list in scripts/skilleval/run.go removes the easy path
# (no key is in the process to begin with). This is the check on what is about
# to leave the machine, which is a different question and the last one asked.
#
# It scans for shapes rather than for known values, because the values are what
# we do not have: a run on someone else's laptop carries their keys, not ours.

set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"

# self_test runs a copy of this script in a scratch tree, so it covers how the
# folder argument is read as well as what the scan finds. The planted strings
# are assembled here, so this file holds nothing shaped like a credential.
self_test() {
  local tmp failures=0 rc
  tmp="$(mktemp -d)"
  mkdir -p "$tmp/scripts" "$tmp/clean" "$tmp/empty" "$tmp/key" "$tmp/export" "$tmp/home"
  cp "$root/scripts/check-eval-publishable.sh" "$tmp/scripts/check.sh"
  echo "The agent read the file and answered." >"$tmp/clean/a.md"
  printf 'token %s%s\n' AKIA ABCDEFGHIJKLMNOP >"$tmp/key/a.md"
  printf '%s=%s\n' OPENAI_API_KEY abcdefghijklmnop >"$tmp/export/a.md"
  printf 'read /%s/someone/notes.md\n' Users >"$tmp/home/a.md"
  expect() { # expect <want> <name> [args...]
    local want="$1" name="$2"
    shift 2
    rc=0
    bash "$tmp/scripts/check.sh" "$@" >/dev/null 2>&1 || rc=$?
    if [ "$rc" -ne "$want" ]; then
      echo "self-test: $name: exit $rc, want $want" >&2
      failures=$((failures + 1))
    fi
  }
  expect 0 "a clean folder" clean
  expect 1 "a credential-shaped string" key
  expect 1 "an exported credential" export
  expect 1 "an absolute home path" home
  expect 2 "a named folder that is missing" moved-away
  expect 2 "a named folder that is empty" empty
  expect 2 "an empty folder name" ""
  expect 0 "the default folder, before any sweep"
  mkdir -p "$tmp/bench/results/skill-eval"
  expect 2 "the default folder by name, empty" bench/results/skill-eval
  cp "$tmp/key/a.md" "$tmp/bench/results/skill-eval/a.md"
  expect 1 "the default folder, holding a credential"
  rm -rf "${tmp:?}"
  if [ "$failures" -gt 0 ]; then
    return 1
  fi
  echo "check-eval-publishable: self-test passed"
}

if [ "${1:-}" = "--self-test" ]; then
  self_test
  exit $?
fi

if [ $# -gt 0 ]; then
  dir="$1"
  if [ -z "$dir" ] || [ ! -d "$dir" ]; then
    echo "✖ the folder '$dir' does not exist, so nothing was checked." >&2
    echo "  If its files moved, name the new folder where this script is called." >&2
    exit 2
  fi
  if [ -z "$(find "$dir" -type f | head -1)" ]; then
    echo "✖ the folder '$dir' holds no file, so nothing was checked." >&2
    exit 2
  fi
else
  dir=bench/results/skill-eval
  if [ ! -d "$dir" ]; then
    echo "✓ $dir does not exist: no sweep has run here, so there is nothing to publish"
    exit 0
  fi
fi

# Credential shapes. Each is a prefix a vendor documents, so a match is a real
# key rather than a word that resembles one.
readonly SECRET_RE='sk-ant-[A-Za-z0-9_-]{16}|sk-[A-Za-z0-9]{32}|ghp_[A-Za-z0-9]{20}|gho_[A-Za-z0-9]{20}|github_pat_[A-Za-z0-9_]{20}|AKIA[0-9A-Z]{12}|ASIA[0-9A-Z]{12}|AIza[0-9A-Za-z_-]{30}|xox[baprs]-[A-Za-z0-9-]{10}|-----BEGIN [A-Z ]*PRIVATE KEY-----'

# An assignment that looks like a key being exported, which is what `env` in a
# transcript would produce.
readonly ASSIGN_RE='(ANTHROPIC_API_KEY|OPENAI_API_KEY|GEMINI_API_KEY|GITHUB_TOKEN|GH_TOKEN|AWS_SECRET_ACCESS_KEY|AWS_SESSION_TOKEN|NPM_TOKEN)[\"'\'']?[:=][\"'\'' ]?[A-Za-z0-9/+_-]{12}'

fail=0

if hits=$(grep -rIlE "$SECRET_RE" "$dir" 2>/dev/null); then
  echo "✖ credential-shaped strings:"
  printf '  %s\n' "${hits//$'\n'/$'\n'  }"
  fail=1
fi

if hits=$(grep -rIlE "$ASSIGN_RE" "$dir" 2>/dev/null); then
  echo "✖ what looks like an exported credential:"
  printf '  %s\n' "${hits//$'\n'/$'\n'  }"
  fail=1
fi

# Absolute home paths. The skill eval's artefacts are untracked, so
# check-abs-paths.sh never sees them; the authoring lab's are tracked and it
# does. Checked here for both, so one caller does not depend on the other.
if hits=$(grep -rIlE '/(Users|home)/[a-z][a-z0-9_-]*/' "$dir" 2>/dev/null); then
  echo "✖ absolute home paths:"
  printf '  %s\n' "${hits//$'\n'/$'\n'  }"
  echo "  scrubPaths (scripts/skilleval/transcript.go, scripts/authoringlab/agent.go)"
  echo "  should have removed these."
  fail=1
fi

if [ "$fail" -ne 0 ]; then
  echo
  echo "Stopped. These files reach the public — a CDN for the skill eval's, this"
  echo "repository for the lab's. Fix the run that produced them rather than"
  echo "editing the artefacts."
  exit 1
fi

n=$(find "$dir" -type f | wc -l | tr -d ' ')
echo "✓ $n file(s) under $dir carry no credential shape and no home path"

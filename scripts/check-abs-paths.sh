#!/usr/bin/env bash
#
# Reject machine-specific home paths in tracked files. See docs/internals/workspace-paths.md.
# Match macOS and Windows profiles. Require a trailing slash after Linux account
# names so that translation keys such as "/home/title" pass.
#
# Usage:
#     ./scripts/check-abs-paths.sh              # scan tracked files
#     ./scripts/check-abs-paths.sh --self-test  # prove the matcher both ways
#
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"

# ── the matcher ──────────────────────────────────────────────────────────────

# A user name: starts alphanumeric, so "/Users/..." in an elided example path
# ("Path is like /Users/.../MyApp/kapi.yaml") is not read as a name.
readonly NAME='[A-Za-z0-9][A-Za-z0-9._-]*'
readonly ABS_HOME_RE="(/Users/${NAME}|/home/${NAME}/|[A-Za-z]:\\\\+Users\\\\+${NAME})"

# 1. Documentation / fixture placeholders.
readonly PLACEHOLDER_USERS='me|dev|demo|user|test|you'
# 2. Fixed home directories for Homebrew, GitHub Actions and Node containers.
readonly SYSTEM_HOMES='linuxbrew|runner|node'
readonly ALLOWED_NAMES="${PLACEHOLDER_USERS}|${SYSTEM_HOMES}"

# 3. Exempt upstream files by path so the same text in authored files still fails.
readonly VENDORED_FILES=(
  # The SQLite amalgamation, verbatim from sqlite.org. Its documentation
  # comments use a Linux home directory as the database-URI example.
  core/internal/icu/sqlite3.h
)

# scan_files reads NUL-separated paths on stdin and prints "file:line:match"
# for every absolute home path that is not allowlisted. Returns 1 if it printed
# anything, 0 if clean.
scan_files() {
  local hits
  # -I skips binary files; -o reports one line per match, so a line holding both
  # an allowed and a disallowed path is judged per match; -H forces the filename
  # prefix, which grep otherwise omits when an xargs batch holds a single file.
  hits=$(xargs -0 grep -HnoIE "$ABS_HOME_RE" -- 2>/dev/null |
    grep -vE "(/Users/|/home/|Users\\\\+)(${ALLOWED_NAMES})/?\$" || true)
  [ -z "$hits" ] && return 0
  printf '%s\n' "$hits"
  return 1
}

# ── self-test ────────────────────────────────────────────────────────────────

self_test() {
  local tmp status=0
  tmp="$(mktemp -d)"
  # shellcheck disable=SC2064  # expand $tmp now, not at trap time
  trap "rm -rf '$tmp'" EXIT

  # Construct the leak at runtime so scanning this script still passes.
  local u=somebody
  cat >"$tmp/leak.txt" <<EOF
OKAPI_REPO ?= /Users/$u/src/okapi/Okapi
export CACHE=/home/$u/.cache/kapi
set WINPATH=C:\\Users\\$u\\AppData
EOF

  cat >"$tmp/clean.txt" <<'EOF'
# Project root: /Users/me/my-project
projectPath: "/Users/dev/projects/acme/kapi.yaml"
browsePath: "/Users/demo/exports/output.tmx"
resolvedPath="/home/user/project/resources/my-memory.db"
{"/home/linuxbrew/.linuxbrew/bin/kapi", SourceHomebrew},
i18nextKey := "/home/title"
seeAlso: http://uli.unicode.org/home/uli-documents
comment: // Path is like /Users/.../MyApp/kapi.yaml
windows: "Chemin : C:\\Users\\test"
EOF

  local out
  if out=$(printf '%s\0' "$tmp/leak.txt" | scan_files); then
    echo "✖ self-test: the matcher did NOT flag a planted absolute home path"
    status=1
  else
    local n
    n=$(printf '%s\n' "$out" | grep -c . || true)
    if [ "$n" -ne 3 ]; then
      echo "✖ self-test: expected 3 hits in the planted file, got ${n}:"
      printf '%s\n' "$out"
      status=1
    else
      echo "✓ self-test: flags /Users/, /home/ and C:\\Users\\ leaks (3 hits)"
    fi
  fi

  if out=$(printf '%s\0' "$tmp/clean.txt" | scan_files); then
    echo "✓ self-test: allowlisted placeholders, system homes and non-paths pass"
  else
    echo "✖ self-test: the matcher flagged allowlisted content:"
    printf '%s\n' "$out"
    status=1
  fi

  return "$status"
}

# ── main ─────────────────────────────────────────────────────────────────────

cd "$root"

if [ "${1:-}" = "--self-test" ]; then
  self_test
  exit $?
fi

# Run the self-test first: a matcher that silently stops matching is worse than
# no check at all, and it costs milliseconds.
if ! self_test >/dev/null; then
  echo "✖ check-abs-paths.sh: self-test failed — the matcher is broken."
  self_test || true
  exit 1
fi

# Scan tracked files only. Untracked build output and node_modules are not our
# problem; .gitignore'd machine-local files (e.g. .claude/settings.local.json)
# are expected to hold real paths.
exclude_re="$(printf '%s\n' "${VENDORED_FILES[@]}" | paste -sd'|' -)"

if hits=$(git ls-files -z |
  tr '\0' '\n' | grep -vxE "$exclude_re" | tr '\n' '\0' |
  scan_files); then
  echo "✓ no absolute home paths in tracked files"
  exit 0
fi

echo "✖ absolute home path(s) found in tracked files:"
printf '%s\n' "$hits"
echo ""
echo "Absolute home paths resolve on exactly one machine. Name the location"
echo "with an environment variable that has a repo-relative default instead:"
echo ""
echo "  Makefile      NEOKAPI_WORKSPACE_DIR ?= \$(abspath \$(CURDIR)/..)"
echo "  shell         : \"\${NEOKAPI_WORKSPACE_DIR:=\$(cd \"\$ROOT/..\" && pwd)}\""
echo "  prose         \$NEOKAPI_WORKSPACE_DIR/<repo>/…"
echo ""
echo "See docs/internals/workspace-paths.md."
exit 1

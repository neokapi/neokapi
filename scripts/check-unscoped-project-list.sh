#!/usr/bin/env bash
#
# Guard: Bowrain code lists one workspace's projects, never every project.
#
# ProjectStore.ListProjects returns the active projects of every workspace on
# the server. A request answers for one workspace, so it calls
# ListWorkspaceProjects(ctx, workspaceID), which narrows the query to that
# workspace. Listing everything and filtering in Go costs every tenant's rows
# on each request, and a missed filter shows one tenant another's projects.
#
# What fails: a call `.ListProjects(` in a non-test, non-generated Go file
# under bowrain/, unless the function that makes it is in PERMITTED below.
#
# PERMITTED is the fixed set of callers that must see every workspace: a
# process-wide background sweep, a deployment with no tenants, the store
# decorator that forwards the method, and the desktop app over its own local
# store. It is not an allowlist to extend: adding an entry needs the person's
# approval (CLAUDE.md, "A change to a check needs the person"). A new caller
# that answers for one workspace uses ListWorkspaceProjects instead.
#
# Usage:
#     ./scripts/check-unscoped-project-list.sh              # scan tracked files
#     ./scripts/check-unscoped-project-list.sh --self-test  # prove the matcher both ways
#
# Wired through scripts/guards/check-unscoped-project-list.mk into `make lint`,
# `make pre-push` and the Repo guards CI job.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"

# path:function  reason
PERMITTED='
bowrain/server/automation.go:storedAutomationRules        loads every enabled rule into the one process-wide automation engine
bowrain/server/review_deck_sorter.go:sortDecks           background sweep that classifies waiting translations in every project
bowrain/server/grpc.go:ListProjects                      standalone mode only (no AuthStore, so no tenants); members list per workspace
bowrain/server/mcp/authz_project.go:visibleProjects      no membership checker only (single-user deployment); members list per workspace
bowrain/event/store_events.go:ListProjects               EventEmittingStore forwarding the store method it decorates
bowrain/apps/bowrain/backend/project.go:ListProjects     desktop app over its own local single-user store
bowrain/apps/bowrain/backend/connectors.go:ListStoreProjects  desktop app over its own local single-user store
'

readonly CALL_RE='\.ListProjects\('

# calls <file>... prints `file:function:line` for each call, naming the
# function the call sits in.
calls() {
  awk '
    FNR == 1 { fn = "" }
    /^func / {
      sig = substr($0, 6)
      if (substr(sig, 1, 1) == "(") { sub(/^\([^)]*\) */, "", sig) }
      sub(/[\[(].*/, "", sig)
      fn = sig
    }
    /^[ \t]*\/\// { next }
    index($0, ".ListProjects(") { printf "%s:%s:%d\n", FILENAME, fn, FNR }
  ' "$@"
}

# permitted <file> <function> → 0 when PERMITTED names the pair.
permitted() {
  local key="$1:$2" entry
  while read -r entry _; do
    [[ -n "$entry" && "$entry" == "$key" ]] && return 0
  done <<<"$PERMITTED"
  return 1
}

# scan reads `file:function:line` and prints each call PERMITTED does not name.
scan() {
  local file fn line
  while IFS=: read -r file fn line; do
    [[ -z "$file" ]] && continue
    if ! permitted "$file" "$fn"; then
      printf '%s:%s: %s lists every workspace'"'"'s projects; use ListWorkspaceProjects(ctx, workspaceID)\n' "$file" "$line" "${fn:-<top level>}"
    fi
  done
}

if [[ "${1:-}" == "--self-test" ]]; then
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  mkdir -p "$tmp/bowrain/server"
  cat >"$tmp/bowrain/server/automation.go" <<'GO'
package server

func (s *Server) storedAutomationRules() {
	projects, err := s.ContentStore.ListProjects(ctx)
}

func (s *Server) handleSomething(c *echo.Context) error {
	// s.ContentStore.ListProjects(ctx) in a comment is not a call
	all, err := s.Services.Project.ListProjects(ctx)
}

func scoped[T any](ctx context.Context) {
	projects, err := cs.ListWorkspaceProjects(ctx, wsID)
}
GO
  out="$(cd "$tmp" && calls bowrain/server/automation.go | scan)"
  [[ "$out" == *"automation.go:9: handleSomething"* ]] || { echo "self-test: unscoped call not caught: $out"; exit 1; }
  [[ "$out" != *"storedAutomationRules"* ]] || { echo "self-test: permitted caller flagged: $out"; exit 1; }
  [[ "$out" != *":8:"* ]] || { echo "self-test: a comment was flagged: $out"; exit 1; }
  [[ "$(wc -l <<<"$out" | tr -d ' ')" == 1 ]] || { echo "self-test: expected one finding: $out"; exit 1; }
  echo "check-unscoped-project-list: self-test passed"
  exit 0
fi

cd "$root"
files=()
while IFS= read -r f; do files+=("$f"); done < <(
  git grep -lE "$CALL_RE" -- 'bowrain/*.go' ':!*_test.go' ':!*.pb.go' || true)
violations=""
if ((${#files[@]})); then
  violations="$(calls "${files[@]}" | scan)"
fi
if [[ -n "$violations" ]]; then
  echo "$violations"
  echo
  echo "A request answers for one workspace: list its projects with ListWorkspaceProjects."
  echo "PERMITTED in $0 is a fixed set; adding a caller to it needs the person's approval."
  exit 1
fi
echo "check-unscoped-project-list: no unscoped project listing outside the permitted platform-wide callers"

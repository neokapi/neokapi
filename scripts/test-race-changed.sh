#!/usr/bin/env bash
# test-race-changed.sh — race-test only the Go packages a PR touches.
#
# The PR CI profile deliberately drops -race (see the Makefile's event-aware
# GOTEST profile): the full race gate runs on push/nightly. But main is
# unprotected, so a race introduced in a PR can merge green. This script is the
# cheap middle ground: it computes the Go packages changed between BASE_SHA and
# HEAD_SHA and runs `go test -race -short -count=1` over just those, keeping
# the job well under the PR wall's budget.
#
# Scope guard: if the changed set is large (> RACE_CHANGED_CAP packages) or a
# workspace-global file changed (go.work, root go.mod/go.sum, Makefile), the
# run falls back to a fixed core set — ./core/flow ./core/tool for the
# framework plus one root package per changed module — so the job stays fast
# instead of silently becoming a full -race wall. Completeness is not the goal
# here; the push/nightly gate still races everything.
#
# Covered modules: the ones the PR test wall itself runs on plain ubuntu.
# Excluded: apps/kapi-desktop and bowrain/apps/bowrain (need the GTK/WebKit
# toolchain), plugins/sat (native ONNX stack), host/pluginhost (spawns plugin
# subprocesses — flaky under -race on a loaded runner), scripts/* tooling
# modules, and the e2e suites (build binaries; nightly concern).
#
# Parts: CI runs the set as two jobs side by side, RACE_PART=1/2 and 2/2. The
# tests of a package that needs most of the time limit on its own (is_large)
# are divided over the parts by name (scripts/go-test-shard.sh), and every other
# package is in one part. Together the parts run what a run without RACE_PART
# does.
#
# Env: BASE_SHA (default origin/main), HEAD_SHA (default HEAD),
#      RACE_CHANGED_CAP (default 30), GOTAGS (default fts5),
#      RACE_PART (<i>/<n>, default: everything),
#      RACE_LIST=1 to print the commands and run none.
set -euo pipefail

BASE_SHA="${BASE_SHA:-origin/main}"
HEAD_SHA="${HEAD_SHA:-HEAD}"
CAP="${RACE_CHANGED_CAP:-30}"
GOTAGS="${GOTAGS:-fts5}"
PART="${RACE_PART:-1/1}"
if ! [[ "$PART" =~ ^([1-9][0-9]*)/([1-9][0-9]*)$ ]] || [ "${BASH_REMATCH[1]}" -gt "${BASH_REMATCH[2]}" ]; then
  echo "race-changed: RACE_PART must be <i>/<n> with i from 1 to n, got '$PART'" >&2
  exit 2
fi
part_index="${BASH_REMATCH[1]}"
part_total="${BASH_REMATCH[2]}"

# Modules covered, longest path first so file→module assignment can take the
# first prefix match. Keep in sync with go.work (minus the exclusions above).
MODULES=(
  bowrain/plugin
  bowrain/core
  bowrain/cli
  bowrain
  host
  cli
  kapi
  .
)

# Fallback root package(s) per module, used when the changed set blows the cap.
fallback_pkgs() {
  case "$1" in
    .) echo "./core/flow ./core/tool" ;;
    host) echo "./" ;;
    cli) echo "./" ;;
    kapi) echo "./preset" ;;
    bowrain) echo "./service" ;;
    bowrain/core) echo "./store" ;;
    bowrain/cli) echo "./cmd/kapi-bowrain" ;;
    bowrain/plugin) echo "./" ;;
  esac
}

module_of() {
  # Prints the covered module a repo-relative file belongs to, or nothing.
  local f="$1" m
  for m in "${MODULES[@]}"; do
    if [ "$m" = "." ]; then
      # Framework module: any core/memory/terms/providers/bench path not
      # claimed by a longer module prefix above.
      case "$f" in
        core/*|memory/*|terms/*|providers/*|bench/*) echo "."; return ;;
      esac
    elif [[ "$f" == "$m"/* ]]; then
      echo "$m"
      return
    fi
  done
}

changed=$(git diff --name-only "$BASE_SHA"..."$HEAD_SHA" -- '*.go' ':(exclude)**/testdata/**')
if [ -z "$changed" ]; then
  echo "race-changed: no Go files changed — nothing to do"
  exit 0
fi

# Workspace-global changes make "changed packages" meaningless — fall back.
global_changed=$(git diff --name-only "$BASE_SHA"..."$HEAD_SHA" -- go.work 'go.work.sum' go.mod go.sum Makefile)

# pkgs_<module> accumulation via two parallel arrays (bash 3.2 compatible).
mod_names=()
mod_pkgs=()
add_pkg() {
  local mod="$1" pkg="$2" i
  for i in "${!mod_names[@]}"; do
    if [ "${mod_names[$i]}" = "$mod" ]; then
      case " ${mod_pkgs[$i]} " in
        *" $pkg "*) return ;;
      esac
      mod_pkgs[i]="${mod_pkgs[$i]} $pkg"
      return
    fi
  done
  mod_names+=("$mod")
  mod_pkgs+=("$pkg")
}

total=0
while IFS= read -r f; do
  [ -n "$f" ] || continue
  mod=$(module_of "$f")
  [ -n "$mod" ] || continue
  dir=$(dirname "$f")
  # Skip e2e suites (they build binaries; covered nightly).
  case "$dir" in */e2e|*/e2e/*) continue ;; esac
  # Skip the Wails desktop apps (need the GTK/WebKit toolchain, absent on the
  # plain-ubuntu race runner) and the native ONNX segmenter — the same packages
  # the ordinary PR test wall excludes. Documented above; enforced here.
  # host/pluginhost spawns real plugin-daemon subprocesses whose handshake
  # timing is flaky under -race on a loaded shared runner; the nightly full
  # -race gate covers it, and this fast best-effort job must not wedge on it.
  case "$f" in
    apps/kapi-desktop/*|bowrain/apps/bowrain/*|plugins/sat/*|host/pluginhost/*) continue ;;
  esac
  # Skip deleted/emptied package dirs.
  if ! ls "$dir"/*.go >/dev/null 2>&1; then continue; fi
  if [ "$mod" = "." ]; then
    rel="$dir"
  else
    rel="${dir#"$mod"/}"
    [ "$rel" = "$dir" ] && rel="." # file at the module root
  fi
  # Skip a package whose files are all behind a build tag this job does not
  # set. `ls *.go` above only catches an emptied directory; a package that is
  # entirely //go:build e2e resolves to no files under GOTAGS alone, and
  # `go test` reports "build constraints exclude all Go files" as a setup
  # failure — a red job for a package this lane was never meant to cover.
  buildable="$(cd "$mod" && go list -tags "$GOTAGS" -e \
    -f '{{if or .GoFiles .TestGoFiles .XTestGoFiles}}buildable{{end}}' \
    "./$rel" 2>/dev/null || true)"
  if [ "$buildable" != "buildable" ]; then
    continue
  fi
  before_names=${#mod_names[@]} before_pkgs="${mod_pkgs[*]-}"
  add_pkg "$mod" "./$rel"
  if [ "${#mod_names[@]}" -ne "$before_names" ] || [ "${mod_pkgs[*]-}" != "$before_pkgs" ]; then
    total=$((total + 1))
  fi
done <<<"$changed"

if [ "$total" -eq 0 ]; then
  echo "race-changed: no changed packages in covered modules — nothing to do"
  exit 0
fi

if [ -n "$global_changed" ] || [ "$total" -gt "$CAP" ]; then
  echo "race-changed: capping (${total} changed packages, cap ${CAP}; global changes: ${global_changed:-none})"
  echo "race-changed: falling back to fixed core set per changed module"
  for i in "${!mod_names[@]}"; do
    mod_pkgs[i]=$(fallback_pkgs "${mod_names[$i]}")
  done
  # A global change without any framework package in the diff still races the
  # framework core set — the workspace files affect every module.
  if [ -n "$global_changed" ]; then
    add_pkg "." "$(fallback_pkgs .)" || true
  fi
fi

# is_large reports whether the tests of a package are divided over the parts:
# host takes about 800s under -race on a normal runner, and bowrain/server about
# 300s. A slow runner needs up to 1.7 times that.
is_large() {
  case "$1 $2" in
    "host ./" | "host ./." | "bowrain ./server") return 0 ;;
  esac
  return 1
}

# race <module> <go test arguments...> runs packages with 900s for each test
# binary. That limit catches a hang. The job's timeout-minutes bounds the run.
status=0
ran=0
race() {
  local mod="$1"
  shift
  ran=1
  echo "race-changed: (cd $mod && go test -tags $GOTAGS -race -short -count=1 -timeout 900s $*)"
  if [ -n "${RACE_LIST:-}" ]; then return; fi
  if ! (cd "$mod" && go test -tags "$GOTAGS" -race -short -count=1 -timeout 900s "$@"); then
    status=1
  fi
}

dealt=0
for i in "${!mod_names[@]}"; do
  mod="${mod_names[$i]}"
  whole=()
  for pkg in ${mod_pkgs[$i]}; do
    if [ "$part_total" -gt 1 ] && is_large "$mod" "$pkg"; then
      if ! flags="$(scripts/go-test-shard.sh "$mod/$pkg" "$PART")"; then
        status=1
        continue
      fi
      # shellcheck disable=SC2086 # -run or -skip, and one pattern without spaces
      race "$mod" $flags "$pkg"
      continue
    fi
    if [ $((dealt % part_total)) -eq $((part_index - 1)) ]; then
      whole+=("$pkg")
    fi
    dealt=$((dealt + 1))
  done
  if [ "${#whole[@]}" -gt 0 ]; then
    race "$mod" "${whole[@]}"
  fi
done
if [ "$ran" -eq 0 ]; then
  echo "race-changed: part $PART has no package of the ${dealt} changed ones"
fi
exit $status

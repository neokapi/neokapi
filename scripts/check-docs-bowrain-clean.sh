#!/usr/bin/env bash
#
# Guard: the neokapi docs name bowrain in two pages and nowhere else.
#
# neokapi is the open engine, and Bowrain is a product built on it. The engine
# never depends on it, so the engine's documentation does not explain itself
# through it. A visitor still has to be able to find the product a team would
# use, so two pages may name it, each by its exact path:
#
#   - web/src/pages/index.tsx, the front page;
#   - web/docs/kapi/working-as-a-team.mdx, how a kapi project joins a team.
#
# Every other page of the site (the kapi, framework, react, reference and
# toolbox docs, and the site's own source) may hold only the sanctioned
# ":::note[Works with Bowrain]" callout, at most MAX_SANCTIONED_CALLOUTS of
# them across the site (R9).
#
# The architecture corpus and the implementation notes are held to zero: they
# describe the framework and nothing downstream of it, and no Apache module
# reaches a package under bowrain/ (asserted by make check-module-boundaries),
# so no cross-module fact needs the name. The one carve-out is
# web/docs/contribute/implementation/repo/, whose notes describe this
# monorepo's own build and publishing and may name its bowrain/ directory.
#
#   --self-test   prove on fixtures that the two pages pass by their exact path
#                 and that a mention anywhere else fails
set -euo pipefail

user_facing=(
  web/docs/contribute/architecture
  web/docs/contribute/implementation
  web/docs/framework
  web/docs/kapi
  web/docs/react
  web/docs/reference
  web/docs/toolbox
  web/src
)
# Compared as whole paths, never as patterns.
readonly NAMING_PAGES=(
  web/src/pages/index.tsx
  web/docs/kapi/working-as-a-team.mdx
)
readonly MAX_SANCTIONED_CALLOUTS=4
readonly CALLOUT_MARKER=':::note[Works with Bowrain]'

may_name_bowrain() {
  local page
  for page in "${NAMING_PAGES[@]}"; do
    [ "$1" = "$page" ] && return 0
  done
  return 1
}

# mask_callouts blanks the marker line, body, and closing ':::' of every
# sanctioned callout in a file, preserving line numbers so grep -n below still
# reports true line numbers for any *other* bowrain mention in the file.
mask_callouts() {
  awk '
    /^:::note\[Works with Bowrain\]$/ { skip = 1; print ""; next }
    skip && /^:::[[:space:]]*$/       { skip = 0; print ""; next }
    skip                              { print ""; next }
    { print }
  ' "$1"
}

# check_tree checks the tree in the current directory and returns 1 on a finding.
check_tree() {
  local fail=0 sanctioned_count=0 hits="" page f n file_hits dir
  local trees=()

  for dir in "${user_facing[@]}"; do
    if [ -d "$dir" ]; then
      trees+=("$dir")
    else
      echo "✖ no such directory: ${dir}. Point the guard at its new place."
      fail=1
    fi
  done
  for page in "${NAMING_PAGES[@]}"; do
    if [ ! -f "$page" ]; then
      echo "✖ no such page: ${page}. Remove it from NAMING_PAGES, or name the page's new path."
      fail=1
    fi
  done
  [ "$fail" -eq 0 ] || return 1

  # 1. No bowrain in user-facing neokapi docs, except in the two pages and
  #    inside a sanctioned callout, whose number is capped for the whole site.
  while IFS= read -r -d '' f; do
    may_name_bowrain "$f" && continue
    n=$(grep -c -F "$CALLOUT_MARKER" "$f" 2>/dev/null || true)
    sanctioned_count=$((sanctioned_count + n))
    if file_hits=$(mask_callouts "$f" | grep -inE 'bowrain'); then
      hits="${hits}${f}:"$'\n'"${file_hits}"$'\n'
    fi
  done < <(find "${trees[@]}" -type f \
    ! -path 'web/docs/contribute/implementation/repo/*' -print0)

  if [ -n "$hits" ]; then
    echo "✖ bowrain reference(s) in the neokapi docs outside the two pages and the 'Works with Bowrain' callouts:"
    echo "$hits"
    fail=1
  fi

  if [ "$sanctioned_count" -gt "$MAX_SANCTIONED_CALLOUTS" ]; then
    echo "✖ found ${sanctioned_count} sanctioned 'Works with Bowrain' callouts, exceeding R9's cap of ${MAX_SANCTIONED_CALLOUTS}:"
    grep -rn -F "$CALLOUT_MARKER" "${trees[@]}" || true
    fail=1
  fi

  # 2. No bowrain video assets staged in the neokapi static tree. They belong to
  #    the bowrain site; publish-docs-assets 'merges, never drops', so any left
  #    here get shipped into the neokapi docs-assets release.
  if compgen -G "web/static/video/bowrain*" >/dev/null; then
    echo "✖ bowrain video assets present under web/static/video/ (remove them):"
    ls -d web/static/video/bowrain*
    fail=1
  fi

  return "$fail"
}

self_test() {
  local tmp failed=0 dir page
  tmp="$(mktemp -d)"
  # shellcheck disable=SC2064  # expand $tmp now, not at trap time
  trap "rm -rf '$tmp'" EXIT

  # fixture <name> <file> <text>: a clean tree plus one file.
  fixture() {
    mkdir -p "$tmp/$1"
    for dir in "${user_facing[@]}"; do mkdir -p "$tmp/$1/$dir"; done
    for page in "${NAMING_PAGES[@]}"; do
      mkdir -p "$tmp/$1/$(dirname "$page")"
      echo "Share it on Bowrain." >"$tmp/$1/$page"
    done
    if [ -n "${2:-}" ]; then
      mkdir -p "$tmp/$1/$(dirname "$2")"
      printf '%s\n' "$3" >"$tmp/$1/$2"
    fi
  }
  # expect <pass|fail> <name> <what>
  expect() {
    local got=pass
    (cd "$tmp/$2" && check_tree >/dev/null 2>&1) || got=fail
    if [ "$got" = "$1" ]; then
      echo "✓ self-test: $3"
    else
      echo "✖ self-test: $3: want $1, got $got"
      failed=1
    fi
  }

  fixture two-pages
  expect pass two-pages "the front page and the team page may name bowrain"

  fixture sibling web/docs/kapi/working-as-a-team-2.mdx "Share it on Bowrain."
  expect fail sibling "a page beside the team page may not"
  fixture nested web/docs/framework/kapi/working-as-a-team.mdx "Share it on Bowrain."
  expect fail nested "a page of the same name in another place may not"
  fixture component web/src/components/home/Team.tsx "<p>Bowrain</p>"
  expect fail component "a component of the front page may not"
  fixture decision web/docs/contribute/architecture/context/store.md "The bowrain server keeps it."
  expect fail decision "an architecture decision may not"
  fixture note web/docs/contribute/implementation/engine/store.md "The bowrain server keeps it."
  expect fail note "an implementation note may not"
  fixture repo web/docs/contribute/implementation/repo/build.md "The bowrain/ directory builds on its own."
  expect pass repo "a note about this repository's build may"
  fixture callout web/docs/kapi/loop.mdx "$(printf '%s\nA Bowrain server runs it.\n:::' "$CALLOUT_MARKER")"
  expect pass callout "a sanctioned callout passes"
  fixture gone
  rm "$tmp/gone/${NAMING_PAGES[1]}"
  expect fail gone "a named page that is gone fails"

  return "$failed"
}

case "${1:-}" in
  --self-test) self_test; exit ;;
  "") ;;
  *) echo "usage: $0 [--self-test]" >&2; exit 2 ;;
esac

cd "$(dirname "$0")/.."

if ! check_tree; then
  echo ""
  echo "Only ${NAMING_PAGES[*]} may name bowrain. Move other bowrain content to"
  echo "bowrain/web/docs/. web/docs/contribute/implementation/repo/ (this monorepo's own build notes) may"
  echo "name the directory, and the rest of the site may hold ${MAX_SANCTIONED_CALLOUTS} '${CALLOUT_MARKER}' callouts (R9)."
  exit 1
fi

echo "✓ the neokapi docs name bowrain only where they may"

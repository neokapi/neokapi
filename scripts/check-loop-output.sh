#!/usr/bin/env bash
#
# Check generated content and agent rules before delivery. Reject other changes.
# See docs/internals/l10n-ci.md for the project store and the hold-back policy.
#
# Usage:
#     ./scripts/check-loop-output.sh                 # gate the working tree
#     ./scripts/check-loop-output.sh --repo DIR      # gate another checkout
#     ./scripts/check-loop-output.sh --derived 'a b' # override the derived set
#     ./scripts/check-loop-output.sh --pairs 'L a:b' # override the content pairs
#     ./scripts/check-loop-output.sh --locales 'L a'  # override each language's paths
#     ./scripts/check-loop-output.sh --hold-back     # withhold leaves, or a language
#     ./scripts/check-loop-output.sh --decisions N   # decisions the run brought home
#     ./scripts/check-loop-output.sh --self-test     # prove the gate both ways
#
# Wired into .github/workflows/converge-content.yml between `kapi up` and the
# delivery step, and self-tested in the repo-guards job of ci.yml.
set -euo pipefail

# The agent rules files kapi owns outright, as git pathspecs. Literal and glob
# magic keep the match exact: `*` in a glob pathspec does not cross a `/`, so
# only a `kapi-*.md` directly in `.claude/rules/` is one, and a person's own
# file there, or AGENTS.md and CLAUDE.md anywhere, is not.
readonly RULES_SPECS=(':(literal).kapi/rules.md' ':(glob).claude/rules/kapi-*.md')

# The reader that answers what was written. Kept beside this script so a
# checkout that has one has the other.
CONTENT_READER="$(cd "$(dirname "$0")" && pwd)/check-derived-content.mjs"
readonly CONTENT_READER

usage() {
  sed -n '/^# Usage:/,/^#     .*--self-test/p' "$0" | sed 's/^# \{0,1\}//'
}

# Count each path once, including untracked files. A rename touches both paths.
porcelain() {
  git status --porcelain=v1 -z --untracked-files=all --no-renames -- "$@"
}

# in_list returns 0 when the first argument appears in the rest. Compared as
# whole strings rather than matched, so a path is never a prefix of another.
in_list() {
  local needle="$1" item
  shift
  for item in "$@"; do
    [ "$item" = "$needle" ] && return 0
  done
  return 1
}

# report prints "  XY path" for each entry it is given.
report() {
  local entry
  for entry in "$@"; do
    printf '  %s\n' "$entry"
  done
}

# summary appends a markdown section to the job summary when running in Actions.
summary() {
  [ -n "${GITHUB_STEP_SUMMARY:-}" ] || return 0
  printf '%s\n' "$@" >>"$GITHUB_STEP_SUMMARY"
}

# outputs publishes the classification as step outputs when running in Actions,
# so the step that delivers the run can report what the run produced rather than
# what a delivery is shaped like. Counts only: the paths are in the log and the
# job summary, and the pull request carries the diff itself.
outputs() {
  [ -n "${GITHUB_OUTPUT:-}" ] || return 0
  printf '%s\n' "$@" >>"$GITHUB_OUTPUT"
}

# Report both defects and withheld strings for changed artifacts in each locale.
content_defects() {
  local pairs="$1" hold="$2"
  shift 2
  local paths=("$@")
  [ "${#paths[@]}" -gt 0 ] || return 0

  if [ ! -f "$CONTENT_READER" ]; then
    echo "check-loop-output: cannot read derived content — ${CONTENT_READER} is missing" >&2
    return 2
  fi
  if ! command -v node >/dev/null 2>&1; then
    echo "check-loop-output: cannot read derived content — node is not on PATH" >&2
    return 2
  fi

  local only=()
  local p
  for p in "${paths[@]}"; do
    only+=(--only "$p")
  done

  local hold_args=()
  [ -n "$hold" ] && hold_args=(--hold-back)

  local status=0 line args out rc
  while IFS= read -r line; do
    [ -n "${line//[[:space:]]/}" ] || continue
    set -f
    # shellcheck disable=SC2206  # deliberate word splitting, globbing disabled
    args=($line)
    set +f
    rc=0
    out="$(node "$CONTENT_READER" "${args[@]}" ${hold_args[@]+"${hold_args[@]}"} "${only[@]}" 2>&1)" ||
      rc=$?
    printf '%s\n' "$out"
    if [ "$rc" -ne 0 ]; then
      status="$rc"
      # The language the failure belongs to, for the gate to hold back.
      [ "$rc" -eq 1 ] && printf 'defective\t%s\n' "${args[0]}"
    fi
  done <<<"$pairs"
  return "$status"
}

# render_withheld turns the reader's withheld records into the lines a reviewer
# reads: which artifact, which leaf, what was wrong with it.
render_withheld() {
  local target key kind detail
  while IFS=$'\t' read -r _ target key kind detail; do
    [ -n "$target" ] || continue
    printf '  %s %s: %s (%s)\n' "$target" "$key" "$detail" "$kind"
  done <<<"$1"
}

# held_back_block is what the log and the job summary say about the leaves the
# run did not deliver.
held_back_block() {
  printf 'held back (%s): withheld from this run, so the surface falls back to\n' "$1"
  printf 'its source for these strings until the translation is sound.\n'
  render_withheld "$2"
}

# withheld_output publishes the withheld records as a multi-line step output, so
# the delivery step can name each one in the pull request it opens. A count
# alone would tell a reviewer that something is missing and not what.
withheld_output() {
  [ -n "${GITHUB_OUTPUT:-}" ] || return 0
  {
    echo 'withheld_detail<<CHECK_LOOP_OUTPUT_WITHHELD'
    if [ -n "${2:-}" ]; then held_language_line "$2"; fi
    if [ -n "$1" ]; then render_withheld "$1"; fi
    echo 'CHECK_LOOP_OUTPUT_WITHHELD'
  } >>"$GITHUB_OUTPUT"
}

# held_language_line names each held-back language and the reason, from the
# "<lang>\t<reason>" records the gate passes to its next pass.
held_language_line() {
  local lang reason
  while IFS=$'\t' read -r lang reason; do
    [ -n "$lang" ] || continue
    printf '  %s: every file of this language kept as it was before the run (%s)\n' \
      "$lang" "$reason"
  done <<<"$1"
}

# locale_changes prints the porcelain records of one language's paths. $1 is a
# line of the per-language list: the language, then its pathspecs.
locale_changes() {
  local specs=()
  set -f
  # shellcheck disable=SC2206  # deliberate word splitting, globbing disabled
  specs=($1)
  set +f
  [ "${#specs[@]}" -gt 1 ] || return 0
  porcelain "${specs[@]:1}"
}

# restore_locale puts one language's paths back as they were at HEAD: a
# tracked file is checked out again, and a file HEAD does not have is removed.
restore_locale() {
  local rec path
  while IFS= read -r -d '' rec; do
    path="${rec:3}"
    if git cat-file -e "HEAD:${path}" 2>/dev/null; then
      git checkout -q HEAD -- "$path"
    else
      git rm -q --cached --ignore-unmatch -- "$path" >/dev/null
      rm -rf -- "$path"
    fi
  done < <(locale_changes "$1")
}

# ── the gate ─────────────────────────────────────────────────────────────────
#
# $1 is the repository to inspect; $2 the whitespace-separated derived pathspecs;
# $3 the content pairs, one locale per line; $4 non-empty to hold defective
# leaves back; $5 the number of decisions the run brought home; $6 each target
# language's paths, one language per line. $7 and $8 carry one pass to the
# next and are empty on the first: the languages held back so far, one
# "<lang>\t<reason>" record per line, and the withheld records of the earlier
# passes. Returns 0 when the tree is committable, 1 when it refuses.
gate() {
  local repo="$1" derived_spec="$2" content_pairs="${3:-}" hold="${4:-}"
  local decisions="${5:-0}" locale_lines="${6:-}" held="${7:-}" carried="${8:-}"
  local rec path
  local all_entries=() all_paths=() derived_paths=() rules_paths=()
  local refused_foreign=() derived_entries=() rules_entries=()

  cd "$repo"

  # Pathspecs carry glob magic (the narration sidecars), so split them without
  # letting the shell expand any of it against the working tree.
  local derived_specs=()
  set -f
  # shellcheck disable=SC2206  # deliberate word splitting, globbing disabled
  derived_specs=($derived_spec)
  set +f

  # An empty set is refused rather than tolerated: `git status -- ` with no
  # pathspec after it lists the whole tree, which would classify every change as
  # derived and turn this gate into an approval.
  if [ "${#derived_specs[@]}" -eq 0 ]; then
    echo "check-loop-output: the derived set is empty — refusing to classify anything as derived" >&2
    return 2
  fi

  while IFS= read -r -d '' rec; do
    all_entries+=("$rec")
    all_paths+=("${rec:3}")
  done < <(porcelain)

  while IFS= read -r -d '' rec; do
    derived_paths+=("${rec:3}")
  done < <(porcelain "${derived_specs[@]}")

  while IFS= read -r -d '' rec; do
    rules_paths+=("${rec:3}")
  done < <(porcelain "${RULES_SPECS[@]}")

  local i=0
  while [ "$i" -lt "${#all_entries[@]}" ]; do
    rec="${all_entries[$i]}"
    path="${all_paths[$i]}"
    i=$((i + 1))
    if in_list "$path" ${derived_paths[@]+"${derived_paths[@]}"}; then
      derived_entries+=("$rec")
    elif in_list "$path" ${rules_paths[@]+"${rules_paths[@]}"}; then
      rules_entries+=("$rec")
    else
      refused_foreign+=("$rec")
    fi
  done

  # A run's own output is judged by what is in it. What a run *removed* has no
  # content to read, so the decisions the run brought home are the authority
  # there: a catalog or a sidecar that disappeared in a run that decided
  # nothing is an erasure.
  local refused_deleted=()
  if [ "$decisions" -eq 0 ]; then
    local j=0
    while [ "$j" -lt "${#derived_entries[@]}" ]; do
      rec="${derived_entries[$j]}"
      j=$((j + 1))
      case "${rec:0:2}" in
        *D*) refused_deleted+=("$rec") ;;
      esac
    done
  fi

  local content_status=0
  local content_out="" withheld_out="" defect_out="" withheld_count=0 defective_langs=""
  if [ "${#derived_entries[@]}" -gt 0 ]; then
    local derived_only=()
    for path in "${all_paths[@]}"; do
      in_list "$path" ${derived_paths[@]+"${derived_paths[@]}"} && derived_only+=("$path")
    done
    content_out="$(content_defects "$content_pairs" "$hold" ${derived_only[@]+"${derived_only[@]}"} 2>&1)" ||
      content_status=$?
    if [ "$content_status" -eq 2 ]; then
      printf '%s\n' "$content_out" >&2
      return 2
    fi
    # The reader answers on one stream: a tab-separated record for every leaf it
    # withheld, and the report a human reads for everything else.
    withheld_out="$(printf '%s\n' "$content_out" | grep $'^withheld\t' || true)"
    defective_langs="$(printf '%s\n' "$content_out" | grep $'^defective\t' | cut -f2 | sort -u || true)"
    defect_out="$(printf '%s\n' "$content_out" | grep -v $'^withheld\t' | grep -v $'^defective\t' || true)"
  fi

  # A leaf an earlier pass withheld is gone from its artifact, so this pass
  # cannot report it again. The earlier passes' records are merged in, and the
  # count is taken from the merged list.
  if [ -n "$carried" ]; then
    withheld_out="$(printf '%s\n%s\n' "$carried" "$withheld_out" | grep $'^withheld\t' | sort -u || true)"
  fi
  if [ -n "$withheld_out" ]; then
    withheld_count="$(printf '%s\n' "$withheld_out" | wc -l | tr -d ' ')"
  fi

  # A language whose output is unsound is held back rather than refusing the
  # run: its files go back to what HEAD has, and the other languages are
  # delivered. Each failing language is held back on its own, and the gate then
  # reads what is left again, which holds back at most every language once.
  # Only with --hold-back. A refusal outside the per-language lists (a foreign
  # file, a build-tier artifact), one the gate cannot tie to a single language,
  # or every target language failing still refuses the run, since each says
  # something about the run rather than about one language's translation.
  if [ -n "$hold" ] && [ -n "${locale_lines//[[:space:]]/}" ] &&
    [ "${#refused_foreign[@]}" -eq 0 ] &&
    { [ "$content_status" -ne 0 ] || [ "${#refused_deleted[@]}" -gt 0 ]; }; then
    local lang_line attributable=1 owners line_lang failing=""
    local all_langs held_langs
    all_langs="$(printf '%s\n' "$locale_lines" | awk 'NF {print $1}' | sort -u)"
    held_langs="$(printf '%s\n' "$held" | cut -f1 | awk 'NF' | sort -u)"
    if [ "$content_status" -ne 0 ]; then
      if [ -z "$defective_langs" ]; then
        attributable=0
      else
        failing="$defective_langs"
      fi
    fi
    local deleted_langs=""
    for rec in ${refused_deleted[@]+"${refused_deleted[@]}"}; do
      [ "$attributable" -eq 1 ] || break
      owners=""
      while IFS= read -r lang_line; do
        [ -n "${lang_line//[[:space:]]/}" ] || continue
        line_lang="${lang_line%% *}"
        while IFS= read -r -d '' path; do
          if [ "${path:3}" = "${rec:3}" ]; then
            owners="${owners}${line_lang} "
            break
          fi
        done < <(locale_changes "$lang_line")
      done <<<"$locale_lines"
      owners="${owners% }"
      if [ -z "$owners" ] || [ "$owners" != "${owners%% *}" ]; then
        attributable=0
      else
        deleted_langs="$(printf '%s\n%s\n' "$deleted_langs" "$owners" | awk 'NF' | sort -u)"
      fi
    done
    failing="$(printf '%s\n%s\n' "$failing" "$deleted_langs" | awk 'NF' | sort -u)"
    # A language already held back has nothing left to fail, so seeing it again
    # means the failure is not in its files.
    if [ -n "$failing" ] && [ -n "$held_langs" ] &&
      [ -n "$(comm -12 <(printf '%s\n' "$failing") <(printf '%s\n' "$held_langs"))" ]; then
      attributable=0
    fi
    local unknown
    unknown="$(comm -23 <(printf '%s\n' "$failing" | awk 'NF') <(printf '%s\n' "$all_langs"))"
    [ -z "$unknown" ] || attributable=0
    if [ "$attributable" -eq 1 ] && [ -n "$failing" ]; then
      local would_hold
      would_hold="$(printf '%s\n%s\n' "$held_langs" "$failing" | awk 'NF' | sort -u)"
      if [ "$would_hold" = "$all_langs" ]; then
        echo "check-loop-output: every target language failed, so no language is held back" >&2
      else
        local lang reason next_held="$held" lang_paths=""
        while IFS= read -r lang; do
          [ -n "$lang" ] || continue
          reason=""
          if grep -qxF -- "$lang" <<<"$defective_langs"; then
            reason="unsound output with no single string to withhold"
          fi
          if grep -qxF -- "$lang" <<<"$deleted_langs"; then
            reason="${reason:+${reason}; }files removed with no decision behind them"
          fi
          echo "check-loop-output: holding back ${lang}: ${reason}" >&2
          lang_line="$(printf '%s\n' "$locale_lines" | awk -v l="$lang" '$1 == l' | head -1)"
          while IFS= read -r -d '' path; do
            lang_paths="${lang_paths}${path:3}"$'\n'
          done < <(locale_changes "$lang_line")
          restore_locale "$lang_line"
          next_held="${next_held:+${next_held}$'\n'}${lang}"$'\t'"${reason}"
        done <<<"$failing"
        if [ "$content_status" -ne 0 ]; then
          printf '%s\n' "$defect_out" >&2
        fi
        if [ "${#refused_deleted[@]}" -gt 0 ]; then
          echo "removed with no decision behind it:" >&2
          report "${refused_deleted[@]}" >&2
        fi
        # The withheld records of a restored language went with its files.
        local keep="" target
        while IFS= read -r rec; do
          [ -n "$rec" ] || continue
          target="$(printf '%s\n' "$rec" | cut -f2)"
          grep -qxF -- "$target" <<<"$lang_paths" || keep="${keep}${rec}"$'\n'
        done <<<"$withheld_out"
        gate "$repo" "$derived_spec" "$content_pairs" "$hold" "$decisions" \
          "$locale_lines" "$next_held" "${keep%$'\n'}"
        return
      fi
    fi
  fi

  if [ "$content_status" -eq 0 ] && [ "${#refused_foreign[@]}" -eq 0 ] &&
    [ "${#refused_deleted[@]}" -eq 0 ]; then
    local held_list
    held_list="$(printf '%s\n' "$held" | cut -f1 | awk 'NF' | paste -sd, -)"
    outputs "derived=${#derived_entries[@]}" "withheld=${withheld_count}" "rules=${#rules_entries[@]}" \
      "held_locales=${held_list}"
    withheld_output "$withheld_out" "$held"
    if [ -n "$held" ]; then
      echo "check-loop-output: held back ${held_list}, so those languages keep what they had before the run:"
      held_language_line "$held"
      summary "### Loop output gate: ${held_list} held back" "" '```' "$(held_language_line "$held")" '```'
    fi
    if [ "${#derived_entries[@]}" -eq 0 ] && [ "${#rules_entries[@]}" -eq 0 ]; then
      echo "check-loop-output: the run left nothing to commit"
      summary "### Loop output gate" "" "The run left nothing to commit."
      return 0
    fi
    echo "check-loop-output: ${#derived_entries[@]} derived change(s) carry sound content;" \
      "${#rules_entries[@]} agent rules file change(s); ${decisions} decision(s) brought home"
    if [ -n "$withheld_out" ]; then
      held_back_block "$withheld_count" "$withheld_out"
    fi
    if [ "${#derived_entries[@]}" -gt 0 ]; then
      echo "derived:"
      report "${derived_entries[@]}"
    fi
    if [ "${#rules_entries[@]}" -gt 0 ]; then
      echo "agent rules files kapi owns:"
      report "${rules_entries[@]}"
    fi
    summary "### Loop output gate" "" \
      "${#derived_entries[@]} derived change(s) carry sound content. Agent rules files changed: \`${#rules_entries[@]}\`. Decisions brought home: \`${decisions}\`."
    if [ -n "$withheld_out" ]; then
      summary "" "\`${withheld_count}\` string(s) held back, so those surfaces fall back to their source:" \
        "" '```' "$(render_withheld "$withheld_out")" '```'
    fi
    return 0
  fi

  echo "check-loop-output: REFUSED — this run must not be committed" >&2
  if [ -n "$held" ]; then
    echo "check-loop-output: after holding back these languages, the rest still fails:" >&2
    held_language_line "$held" >&2
  fi

  if [ "$content_status" -ne 0 ]; then
    cat >&2 <<'EOF'

The run wrote artifacts the loop owns, and what it wrote in them is not sound.
Regeneration re-materializes these files rather than repairing them, so
committing them ships the defect and the next run reproduces it.
EOF
    printf '%s\n' "$defect_out" >&2
    cat >&2 <<'EOF'
Nothing here is coverage: a string the target does not carry falls back to its
source, which is the pending state this loop absorbs. These are strings the
target does carry and gets wrong.
EOF
  fi

  # A run can give up some leaves and still be refused over one it cannot. What
  # it did give up is reported either way, because those artifacts were edited.
  if [ -n "$withheld_out" ]; then
    echo "" >&2
    held_back_block "$withheld_count" "$withheld_out" >&2
  fi

  if [ "${#refused_deleted[@]}" -gt 0 ]; then
    cat >&2 <<'EOF'

The run removed artifacts the loop owns and brought no decisions home. A
removal carries no content to read, so with nothing decided behind it, it is an
erasure. The nightly passes the count of context operations `kapi up` sent
as --decisions; a run that shared none has nothing to account for a removal.

Refused, removed with no decision behind it:
EOF
    report "${refused_deleted[@]}" >&2
  fi

  if [ "${#refused_foreign[@]}" -gt 0 ]; then
    cat >&2 <<'EOF'

The run also changed files outside the artifacts the loop owns. A convergence
run does not author these, so a run that wrote them is not a run to deliver
from:

Refused, outside the loop's scope:
EOF
    report "${refused_foreign[@]}" >&2
  fi

  local n=$((${#refused_foreign[@]} + ${#refused_deleted[@]}))
  echo "" >&2
  echo "check-loop-output: refused ${n} file(s) the run may not deliver" >&2
  if [ -n "${GITHUB_ACTIONS:-}" ]; then
    echo "::error title=Sync refused::the run produced content that must not be committed — see the step log"
  fi
  summary "### Loop output gate: REFUSED" "" \
    "The run produced derived content that must not be committed." "" \
    '```' "$(printf '%s\n' "$defect_out"
      report ${refused_deleted[@]+"${refused_deleted[@]}"} ${refused_foreign[@]+"${refused_foreign[@]}"})" '```'
  return 1
}

# resolve_derived prints every committed artifact the pipeline owns, read from
# the Makefile so this gate and the delivery step can never disagree about what
# a convergence run is allowed to have written. An empty or failed read is fatal
# rather than permissive: a gate that cannot name the derived set would pass
# everything while looking armed.
resolve_derived() {
  local repo="$1" spec
  if ! spec="$(make -C "$repo" -s l10n-owned-paths 2>/dev/null)" || [ -z "${spec//[[:space:]]/}" ]; then
    echo "check-loop-output: cannot read the derived set from 'make l10n-owned-paths' in ${repo}" >&2
    echo "check-loop-output: pass --derived '<pathspecs>' for a checkout without the Makefile" >&2
    return 1
  fi
  printf '%s\n' "$spec"
}

# resolve_pairs prints the artifact:reference pairs the content reader measures
# against, one locale per line, read from the same Makefile for the same reason:
# what a derived artifact derives from is recipe knowledge, and two lists of it
# would drift.
resolve_pairs() {
  local repo="$1" pairs
  if ! pairs="$(make -C "$repo" -s l10n-content-pairs 2>/dev/null)" || [ -z "${pairs//[[:space:]]/}" ]; then
    echo "check-loop-output: cannot read the content pairs from 'make l10n-content-pairs' in ${repo}" >&2
    echo "check-loop-output: pass --pairs '<lang> <artifact>:<reference>...' for a checkout without the Makefile" >&2
    return 1
  fi
  printf '%s\n' "$pairs"
}

# resolve_locales prints each target language and the loop-owned paths that
# belong to it, one language per line, from the Makefile for the same reason:
# a language's share of the owned tier is recipe knowledge.
resolve_locales() {
  local repo="$1" lines
  if ! lines="$(make -C "$repo" -s l10n-loop-locale-paths 2>/dev/null)" || [ -z "${lines//[[:space:]]/}" ]; then
    echo "check-loop-output: cannot read each language's paths from 'make l10n-loop-locale-paths' in ${repo}" >&2
    echo "check-loop-output: pass --locales '<lang> <pathspec>...' for a checkout without the Makefile" >&2
    return 1
  fi
  printf '%s\n' "$lines"
}

# ── self-test ────────────────────────────────────────────────────────────────
#
# Every case runs the real gate against a real git repository, because what is
# being tested is a classification git performs: pathspec matching, untracked
# listing, and the ignore rules. A fixture that faked git output would prove
# nothing about any of them.

SELFTEST_STATUS=0

# The scratch repository's own shapes, so the content reader has real documents
# to measure against: an inventory whose `category` leaf is a machine identifier
# and whose `description` carries a placeholder, and a demo master with two
# narration scenes.
readonly SELFTEST_SOURCE='{"tools":{"qa":{"displayName":"Quality","category":"quality","description":"Checked {count} block(s)"}}}'
readonly SELFTEST_TARGET='{"tools":{"qa":{"displayName":"Kvalitet","category":"quality","description":"Kontrollerte {count} blokk(er)"}}}'
readonly SELFTEST_SV='{"tools":{"qa":{"displayName":"Kvalitet","category":"quality","description":"Kontrollerade {count} block"}}}'
readonly SELFTEST_QPA='{"tools":{"qa":{"displayName":"[Qualiti]","category":"quality","description":"[Chekked {count} blok(s)]"}}}'
readonly SELFTEST_MASTER='id: demo-a
kind: use-case
narration:
  - id: discover
    kind: title
    text: A company repository.
  - id: correct
    kind: terminal
    text: Fix it where it is read.
'
readonly SELFTEST_SIDECAR='id: demo-a
kind: use-case
narration:
  - id: discover
    kind: title
    text: Et bedriftsrepository.
  - id: correct
    kind: terminal
    text: Rett det der det leses.
'

# The fixture mirrors this checkout's ignore rules and starts without a sidecar.
planted_repo() {
  local dir="$1"
  mkdir -p "$dir/core/i18n/catalogs" "$dir/core/i18n/builtins" \
    "$dir/harness/demos/demo-a" "$dir/core/flow" "$dir/.claude/rules"
  printf '/.kapi/*\n!/.kapi/rules.md\n' >"$dir/.gitignore"
  printf '# House notes\n\n@.kapi/rules.md\n' >"$dir/CLAUDE.md"
  printf '@.kapi/rules.md\n' >"$dir/AGENTS.md"
  printf -- '---\npaths:\n  - "docs/**"\n---\nold rules\n' >"$dir/.claude/rules/kapi-docs.md"
  printf '%s\n' "$SELFTEST_SOURCE" >"$dir/core/i18n/builtins/metadata.json"
  printf '%s\n' "$SELFTEST_TARGET" >"$dir/core/i18n/catalogs/nb.json"
  printf '%s\n' "$SELFTEST_QPA" >"$dir/core/i18n/catalogs/qpa.json"
  printf '%s\n' "$SELFTEST_SV" >"$dir/core/i18n/catalogs/sv.json"
  printf '%s\n' "$SELFTEST_SOURCE" >"$dir/core/i18n/catalogs/qps.json"
  printf '%s' "$SELFTEST_MASTER" >"$dir/harness/demos/demo-a/demo.yaml"
  printf 'package flow\n' >"$dir/core/flow/executor.go"
  cat >"$dir/kapi.yaml" <<'EOF'
version: v1
name: planted
defaults:
  source_language: en
  target_languages: [nb, qpa, sv]
  formats:
    yaml:
      config:
        key_path_patterns:
          - narration.*.text
collections:
  - name: engine
    base: core/i18n
    content:
      - path: builtins/metadata.json
        format:
          name: json
          config:
            extract_all_pairs: false
            extraction_rules: '(displayName|description)$'
        target: catalogs/{lang}.json
  - name: demos
    base: harness/demos
    content:
      - path: "*/demo.yaml"
        target: "{dir}/demo.{lang}.yaml"
EOF
  git -C "$dir" -c init.defaultBranch=main init -q
  git -C "$dir" -c user.email=gate@example.invalid -c user.name=gate add -A
  git -C "$dir" -c user.email=gate@example.invalid -c user.name=gate \
    -c commit.gpgsign=false commit -qm "planted"
}

# expect runs the gate on the scratch repo and checks the exit code, then that
# every named path appears in the output.
expect() {
  local label="$1" repo="$2" want="$3"
  shift 3
  local out rc=0 path
  out="$(gate "$repo" "$SELFTEST_DERIVED" "$SELFTEST_PAIRS" "${HOLD:-}" "${DECISIONS:-0}" \
    "$SELFTEST_LOCALES" 2>&1)" || rc=$?
  if [ "$rc" -ne "$want" ]; then
    echo "✖ self-test: ${label} — expected exit ${want}, got ${rc}:"
    printf '%s\n' "$out" | sed 's/^/    /'
    SELFTEST_STATUS=1
    return
  fi
  for path in "$@"; do
    if ! grep -qF -- "$path" <<<"$out"; then
      echo "✖ self-test: ${label} — output does not name ${path}:"
      printf '%s\n' "$out" | sed 's/^/    /'
      SELFTEST_STATUS=1
      return
    fi
  done
  echo "✓ self-test: ${label}"
}

# expect_unchanged checks that a path is as HEAD has it.
expect_unchanged() {
  local label="$1" repo="$2" path="$3"
  if [ -z "$(git -C "$repo" status --porcelain -- "$path")" ]; then
    echo "✓ self-test: ${label}"
  else
    echo "✖ self-test: ${label}: $(git -C "$repo" status --porcelain -- "$path")"
    SELFTEST_STATUS=1
  fi
}

readonly SELFTEST_DERIVED='core/i18n/catalogs :(glob)harness/demos/*/demo.*.yaml'
readonly SELFTEST_PAIRS='nb core/i18n/catalogs/nb.json:core/i18n/builtins/metadata.json
qpa core/i18n/catalogs/qpa.json:core/i18n/builtins/metadata.json
sv core/i18n/catalogs/sv.json:core/i18n/builtins/metadata.json'
# Each language's share of the derived set. core/i18n/catalogs/qps.json is in
# the derived set and in no language's share: it stands for the build tier.
readonly SELFTEST_LOCALES='nb core/i18n/catalogs/nb.json :(glob)harness/demos/*/demo.nb.yaml
qpa core/i18n/catalogs/qpa.json :(glob)harness/demos/*/demo.qpa.yaml
sv core/i18n/catalogs/sv.json :(glob)harness/demos/*/demo.sv.yaml'

self_test() {
  local tmp start
  start="$PWD"
  tmp="$(mktemp -d)"
  # shellcheck disable=SC2064  # expand $tmp now, not at trap time
  trap "cd '$start'; rm -rf '$tmp'" EXIT

  # Keep scratch runs out of the host job's summary and outputs.
  local outfile="$tmp/step-output"
  export GITHUB_STEP_SUMMARY="$tmp/step-summary"
  export GITHUB_OUTPUT="$outfile"

  local repo="$tmp/repo"
  mkdir -p "$repo"
  planted_repo "$repo"

  expect "a clean tree commits nothing" "$repo" 0

  # #1882: a night that converged and approved nothing is a night like any
  # other. What it wrote is what decides whether it may be committed.
  printf '%s\n' "${SELFTEST_TARGET/Kontrollerte/Sjekket}" \
    >"$repo/core/i18n/catalogs/nb.json"
  expect "a rewritten catalog commits when its content is sound" \
    "$repo" 0 "core/i18n/catalogs/nb.json"

  # #2031: the residue class. The translation keeps its markers but loses the
  # parameter, so the reader gets the sentence with the count missing from it.
  printf '{"tools":{"qa":{"displayName":"Kvalitet","category":"quality","description":"Kontrollerte blokk(er)"}}}\n' \
    >"$repo/core/i18n/catalogs/nb.json"
  expect "a translation that dropped its placeholder is refused" "$repo" 1 \
    "tools.qa.description" "missing {count}" "placeholder"

  # #1937 on the JSON path: a leaf the recipe's extraction rule does not select
  # is a machine identifier, and a group-by splits on the two spellings.
  printf '{"tools":{"qa":{"displayName":"Kvalitet","category":"kvalitet","description":"Kontrollerte {count} blokk(er)"}}}\n' \
    >"$repo/core/i18n/catalogs/nb.json"
  expect "a translated machine identifier is refused" "$repo" 1 \
    "tools.qa.category" "identifier"

  printf 'not json\n' >"$repo/core/i18n/catalogs/nb.json"
  expect "a catalog that no longer parses is refused" "$repo" 1 \
    "core/i18n/catalogs/nb.json" "unparseable"

  git -C "$repo" checkout -q -- .
  printf '%s' "$SELFTEST_SIDECAR" >"$repo/harness/demos/demo-a/demo.nb.yaml"
  expect "a first narration sidecar commits when it overlays its master" "$repo" 0 \
    "harness/demos/demo-a/demo.nb.yaml"

  # #2032: the return leg translated the scene ids and kinds the harness matches
  # an overlay by, and every file-shaped gate agreed the run looked normal.
  printf '%s' "${SELFTEST_SIDECAR//id: discover/id: oppdag}" \
    >"$repo/harness/demos/demo-a/demo.nb.yaml"
  expect "a sidecar with a translated scene id is refused" "$repo" 1 \
    "harness/demos/demo-a/demo.nb.yaml" "oppdag" "identifier"

  printf '%s' "${SELFTEST_SIDECAR//kind: use-case/kind: brukstilfelle}" \
    >"$repo/harness/demos/demo-a/demo.nb.yaml"
  expect "a sidecar with a translated scene kind is refused" "$repo" 1 \
    "brukstilfelle" "identifier"

  printf 'id: demo-a\nkind: use-case\nnarration:\n  - id: discover\n    kind: title\n    text: Et bedriftsrepository.\n' \
    >"$repo/harness/demos/demo-a/demo.nb.yaml"
  expect "a sidecar that dropped a scene is refused" "$repo" 1 \
    "harness/demos/demo-a/demo.nb.yaml" "structure"

  git -C "$repo" checkout -q -- .
  rm -f "$repo/harness/demos/demo-a/demo.nb.yaml"
  rm -f "$repo/core/i18n/catalogs/nb.json"
  expect "deleting a catalog in a run that decided nothing is refused" "$repo" 1 \
    "core/i18n/catalogs/nb.json" "erasure"

  DECISIONS=0
  expect "deleting a catalog with --decisions 0 is refused" "$repo" 1 \
    "core/i18n/catalogs/nb.json" "erasure"

  # Decisions the run brought home account for the removal. They do not buy
  # anything else past the gate: what the run wrote is still read.
  DECISIONS=3
  expect "deleting a catalog with --decisions 3 commits" "$repo" 0 \
    "core/i18n/catalogs/nb.json" "3 decision(s)"

  printf '%s' "${SELFTEST_SIDECAR//id: discover/id: oppdag}" \
    >"$repo/harness/demos/demo-a/demo.nb.yaml"
  expect "decisions do not excuse unsound content beside a removal" "$repo" 1 \
    "harness/demos/demo-a/demo.nb.yaml" "oppdag" "identifier"
  rm -f "$repo/harness/demos/demo-a/demo.nb.yaml"

  printf 'package flow // edited\n' >"$repo/core/flow/executor.go"
  expect "decisions do not excuse a source edit" "$repo" 1 \
    "core/flow/executor.go" "outside the loop's scope"
  DECISIONS=""
  git -C "$repo" checkout -q -- .
  rm -f "$repo/core/i18n/catalogs/nb.json"

  printf 'package flow // edited\n' >"$repo/core/flow/executor.go"
  expect "a source edit is refused" "$repo" 1 \
    "core/flow/executor.go" "outside the loop's scope"

  # This repository ignores snapshots and stray files under .kapi/.
  git -C "$repo" checkout -q -- .
  mkdir -p "$repo/.kapi/work" "$repo/.kapi/state"
  printf 'store\n' >"$repo/.kapi/work/store.db"
  printf 'store\n' >"$repo/.kapi/store.db"
  printf '{"op":"approve"}\n' >"$repo/.kapi/state/decisions.jsonl"
  local store_out store_rc=0
  store_out="$(gate "$repo" "$SELFTEST_DERIVED" "$SELFTEST_PAIRS" 2>&1)" || store_rc=$?
  if [ "$store_rc" -eq 0 ] && ! grep -qF ".kapi/" <<<"$store_out"; then
    echo "✓ self-test: files the run left under .kapi/ are ignored, not refused as foreign"
  else
    echo "✖ self-test: the project store reached the classification (exit ${store_rc}):"
    printf '%s\n' "$store_out" | sed 's/^/    /'
    SELFTEST_STATUS=1
  fi

  # The agent rules files kapi owns are a run's legitimate output: the run
  # refreshes them from the context it read. A removal is one too, since kapi
  # deletes a folder's file once the folder has no rules of its own.
  git -C "$repo" checkout -q -- .
  mkdir -p "$repo/.kapi" "$repo/.claude/rules"
  printf 'rules\n' >"$repo/.kapi/rules.md"
  printf 'new rules\n' >"$repo/.claude/rules/kapi-help.md"
  rm -f "$repo/.claude/rules/kapi-docs.md"
  : >"$outfile"
  expect "the agent rules files kapi owns commit" "$repo" 0 \
    ".kapi/rules.md" ".claude/rules/kapi-help.md" ".claude/rules/kapi-docs.md" "agent rules file"
  if grep -qx 'rules=3' "$outfile" && grep -qx 'derived=0' "$outfile"; then
    echo "✓ self-test: the agent rules count is published as a step output"
  else
    echo "✖ self-test: the step outputs do not carry the agent rules count:"
    sed 's/^/    /' "$outfile"
    SELFTEST_STATUS=1
  fi

  # A hand-written AGENTS.md or CLAUDE.md is a person's file, and so is any
  # other file in .claude/rules/ or below it: a run that wrote one is refused.
  printf '# House notes\n\nrules section\n' >"$repo/CLAUDE.md"
  expect "a run that edits CLAUDE.md is refused" "$repo" 1 \
    "CLAUDE.md" "outside the loop's scope"
  git -C "$repo" checkout -q -- CLAUDE.md
  printf 'rules section\n' >>"$repo/AGENTS.md"
  expect "a run that edits AGENTS.md is refused" "$repo" 1 \
    "AGENTS.md" "outside the loop's scope"
  git -C "$repo" checkout -q -- AGENTS.md
  mkdir -p "$repo/docs" "$repo/.claude/rules/sub"
  printf 'rules\n' >"$repo/docs/AGENTS.md"
  expect "a run that writes a folder's AGENTS.md is refused" "$repo" 1 \
    "docs/AGENTS.md" "outside the loop's scope"
  rm -f "$repo/docs/AGENTS.md"
  printf 'mine\n' >"$repo/.claude/rules/house.md"
  expect "a run that writes a person's file in .claude/rules/ is refused" "$repo" 1 \
    ".claude/rules/house.md" "outside the loop's scope"
  rm -f "$repo/.claude/rules/house.md"
  printf 'rules\n' >"$repo/.claude/rules/sub/kapi-x.md"
  expect "a kapi-*.md below .claude/rules/ is not one of kapi's" "$repo" 1 \
    ".claude/rules/sub/kapi-x.md" "outside the loop's scope"
  rm -rf "$repo/.claude/rules/sub" "$repo/docs" "$repo/.kapi/rules.md" "$repo/.claude/rules/kapi-help.md"
  git -C "$repo" checkout -q -- .

  # A store write beside a removal does not make the removal deliverable.
  rm -f "$repo/core/i18n/catalogs/nb.json"
  expect "a removal is refused with the project store written beside it" "$repo" 1 \
    "core/i18n/catalogs/nb.json" "erasure"

  git -C "$repo" checkout -q -- .
  rm -rf "$repo/.kapi"

  printf '%s\n' "${SELFTEST_TARGET/Kontrollerte/Sjekket}" >"$repo/core/i18n/catalogs/nb.json"
  local out rc=0
  out="$(gate "$repo" '   ' "$SELFTEST_PAIRS" 2>&1)" || rc=$?
  if [ "$rc" -eq 2 ] && grep -qF "derived set is empty" <<<"$out"; then
    echo "✓ self-test: an empty derived set is refused, not read as approval"
  else
    echo "✖ self-test: an empty derived set did not stop the gate (exit ${rc}):"
    printf '%s\n' "$out" | sed 's/^/    /'
    SELFTEST_STATUS=1
  fi
  git -C "$repo" checkout -q -- .

  # What the delivery step tells a reviewer the run produced comes from here, so
  # a run that classified two derived changes must say so in its outputs and not
  # merely in its log.
  : >"$outfile"
  printf '%s\n' "${SELFTEST_TARGET/Kontrollerte/Sjekket}" >"$repo/core/i18n/catalogs/nb.json"
  printf '%s' "$SELFTEST_SIDECAR" >"$repo/harness/demos/demo-a/demo.nb.yaml"
  expect "two sound derived changes commit" "$repo" 0
  if grep -qx 'derived=2' "$outfile" && grep -qx 'withheld=0' "$outfile"; then
    echo "✓ self-test: the counts are published as step outputs"
  else
    echo "✖ self-test: the step outputs do not carry the counts:"
    sed 's/^/    /' "$outfile"
    SELFTEST_STATUS=1
  fi
  rm -f "$repo/harness/demos/demo-a/demo.nb.yaml"
  git -C "$repo" checkout -q -- .

  HOLD=hold

  printf '{"tools":{"qa":{"displayName":"Kvalitet","category":"quality","description":"Kontrollerte blokk(er)"}}}\n' \
    >"$repo/core/i18n/catalogs/nb.json"
  expect "a defective leaf is held back and the rest of the run is delivered" "$repo" 0 \
    "tools.qa.description" "held back" "missing {count}"
  if grep -q 'Kvalitet' "$repo/core/i18n/catalogs/nb.json" &&
    ! grep -q 'description' "$repo/core/i18n/catalogs/nb.json"; then
    echo "✓ self-test: the withheld leaf left the artifact and the sound ones stayed"
  else
    echo "✖ self-test: the artifact does not carry what the run delivered:"
    sed 's/^/    /' "$repo/core/i18n/catalogs/nb.json"
    SELFTEST_STATUS=1
  fi

  # The counts a reviewer reads come from the gate, so a run that withheld a
  # leaf says so in its outputs and not only in its log.
  : >"$outfile"
  git -C "$repo" checkout -q -- .
  printf '{"tools":{"qa":{"displayName":"Kvalitet","category":"quality","description":"Kontrollerte blokk(er)"}}}\n' \
    >"$repo/core/i18n/catalogs/nb.json"
  expect "a held-back run is still a delivered run" "$repo" 0 "held back"
  if grep -qx 'withheld=1' "$outfile"; then
    echo "✓ self-test: the withheld count is published as a step output"
  else
    echo "✖ self-test: the step outputs do not carry the withheld count:"
    sed 's/^/    /' "$outfile"
    SELFTEST_STATUS=1
  fi

  # The artifact may not be emptied to hold a leaf back: a catalog that came
  # back with nothing in it is an erasure, which is what l10n-collapse-check
  # refuses. A target carrying only the defective leaf holds its language back
  # instead, which leaves the catalog as HEAD has it. The defective leaf has a
  # sibling that is not a string, so the excision itself would succeed and
  # leave a document with no translations in it.
  git -C "$repo" checkout -q -- .
  printf '{"tools":{"qa":{"description":"Kontrollerte blokk(er)","weight":3}}}\n' \
    >"$repo/core/i18n/catalogs/nb.json"
  expect "an artifact whose only leaf is defective holds its language back" "$repo" 0 \
    "holding back nb" "tools.qa.description" "placeholder"
  expect_unchanged "the language held back is as HEAD has it" "$repo" core/i18n/catalogs/nb.json

  # A defect with no leaf to remove holds its language back. The other
  # language's changes are delivered.
  git -C "$repo" checkout -q -- .
  : >"$outfile"
  printf 'not json\n' >"$repo/core/i18n/catalogs/nb.json"
  printf '%s\n' "${SELFTEST_QPA/Chekked/Chekt}" >"$repo/core/i18n/catalogs/qpa.json"
  expect "an nb catalog that does not parse holds nb back and delivers qpa" "$repo" 0 \
    "holding back nb" "unparseable" "core/i18n/catalogs/qpa.json"
  expect_unchanged "the unparseable nb catalog is back to HEAD" "$repo" core/i18n/catalogs/nb.json
  if grep -qF 'Chekt' "$repo/core/i18n/catalogs/qpa.json"; then
    echo "✓ self-test: the qpa change stays in the tree for delivery"
  else
    echo "✖ self-test: the qpa change was not delivered"
    SELFTEST_STATUS=1
  fi
  if grep -qx 'held_locales=nb' "$outfile" && grep -qF '  nb: every file of this language' "$outfile"; then
    echo "✓ self-test: the held-back language is published as step outputs"
  else
    echo "✖ self-test: the step outputs do not name the held-back language:"
    sed 's/^/    /' "$outfile"
    SELFTEST_STATUS=1
  fi

  # A removal with no decision behind it holds back the language it belongs to.
  git -C "$repo" checkout -q -- .
  rm -f "$repo/core/i18n/catalogs/qpa.json"
  printf '%s\n' "${SELFTEST_TARGET/Kontrollerte/Sjekket}" >"$repo/core/i18n/catalogs/nb.json"
  expect "an erased qpa catalog holds qpa back and delivers nb" "$repo" 0 \
    "holding back qpa" "core/i18n/catalogs/qpa.json" "core/i18n/catalogs/nb.json"
  expect_unchanged "the erased qpa catalog is restored" "$repo" core/i18n/catalogs/qpa.json

  # A narration sidecar overlays its master scene for scene, so there is no leaf
  # to take out of one. A sidecar's defect holds its language back, and a
  # sidecar HEAD does not have is removed.
  git -C "$repo" checkout -q -- .
  printf '%s' "${SELFTEST_SIDECAR//id: discover/id: oppdag}" \
    >"$repo/harness/demos/demo-a/demo.nb.yaml"
  expect "a narration sidecar's defect holds its language back" "$repo" 0 \
    "holding back nb" "harness/demos/demo-a/demo.nb.yaml" "oppdag"
  if [ ! -e "$repo/harness/demos/demo-a/demo.nb.yaml" ]; then
    echo "✓ self-test: a new sidecar of the held-back language is removed"
  else
    echo "✖ self-test: the held-back language's new sidecar is still in the tree"
    SELFTEST_STATUS=1
  fi

  # A leaf withheld from one language survives another language being held
  # back: the rerun cannot see it, because the leaf is already gone.
  git -C "$repo" checkout -q -- .
  : >"$outfile"
  printf 'not json\n' >"$repo/core/i18n/catalogs/nb.json"
  printf '{"tools":{"qa":{"displayName":"[Qualiti]","category":"quality","description":"[Chekked blok(s)]"}}}\n' \
    >"$repo/core/i18n/catalogs/qpa.json"
  expect "nb held back beside a qpa string withheld" "$repo" 0 \
    "holding back nb" "tools.qa.description" "held back (1)"
  if grep -qx 'held_locales=nb' "$outfile" && grep -qx 'withheld=1' "$outfile" &&
    grep -qF 'core/i18n/catalogs/qpa.json tools.qa.description' "$outfile" &&
    grep -qF '  nb: every file of this language' "$outfile"; then
    echo "✓ self-test: the outputs carry the held language and the withheld string"
  else
    echo "✖ self-test: the outputs lost the held language or the withheld string:"
    sed 's/^/    /' "$outfile"
    SELFTEST_STATUS=1
  fi

  # Each failing language is held back on its own, and the rest is delivered.
  git -C "$repo" checkout -q -- .
  : >"$outfile"
  printf 'not json\n' >"$repo/core/i18n/catalogs/nb.json"
  printf 'not json\n' >"$repo/core/i18n/catalogs/qpa.json"
  printf '%s\n' "${SELFTEST_SV/Kontrollerade/Granskade}" >"$repo/core/i18n/catalogs/sv.json"
  expect "two failing languages are held back and the third is delivered" "$repo" 0 \
    "holding back nb" "holding back qpa" "core/i18n/catalogs/sv.json"
  expect_unchanged "nb is back to HEAD" "$repo" core/i18n/catalogs/nb.json
  expect_unchanged "qpa is back to HEAD" "$repo" core/i18n/catalogs/qpa.json
  if grep -qF 'Granskade' "$repo/core/i18n/catalogs/sv.json" && grep -qx 'held_locales=nb,qpa' "$outfile"; then
    echo "✓ self-test: sv is delivered and both held languages are named"
  else
    echo "✖ self-test: sv was not delivered, or the held languages are not named:"
    sed 's/^/    /' "$outfile"
    SELFTEST_STATUS=1
  fi

  # A defect in one language and a removal in another hold back both.
  git -C "$repo" checkout -q -- .
  printf 'not json\n' >"$repo/core/i18n/catalogs/nb.json"
  rm -f "$repo/core/i18n/catalogs/qpa.json"
  expect "a defect in one language and a removal in another hold back both" "$repo" 0 \
    "holding back nb" "holding back qpa"
  expect_unchanged "the removed qpa catalog is restored" "$repo" core/i18n/catalogs/qpa.json

  # Every language failing says something about the run.
  git -C "$repo" checkout -q -- .
  printf 'not json\n' >"$repo/core/i18n/catalogs/nb.json"
  printf 'not json\n' >"$repo/core/i18n/catalogs/qpa.json"
  printf 'not json\n' >"$repo/core/i18n/catalogs/sv.json"
  expect "every target language failing refuses the run" "$repo" 1 \
    "every target language failed" "core/i18n/catalogs/sv.json" "unparseable"
  if grep -qx 'not json' "$repo/core/i18n/catalogs/nb.json"; then
    echo "✓ self-test: a run refused for every language holds nothing back"
  else
    echo "✖ self-test: a run refused for every language changed the tree"
    SELFTEST_STATUS=1
  fi

  # A file outside the scope refuses everything, and no language is held back.
  git -C "$repo" checkout -q -- .
  printf 'not json\n' >"$repo/core/i18n/catalogs/nb.json"
  printf 'package flow // edited\n' >"$repo/core/flow/executor.go"
  expect "a file outside the scope refuses the run beside one failing language" "$repo" 1 \
    "core/flow/executor.go" "outside the loop's scope"
  if grep -qx 'not json' "$repo/core/i18n/catalogs/nb.json"; then
    echo "✓ self-test: a refused run holds nothing back"
  else
    echo "✖ self-test: a refused run changed the tree"
    SELFTEST_STATUS=1
  fi

  # A build-tier artifact belongs to no language, so its removal refuses.
  git -C "$repo" checkout -q -- .
  rm -f "$repo/core/i18n/catalogs/qps.json"
  expect "a removed build-tier artifact refuses the run" "$repo" 1 \
    "core/i18n/catalogs/qps.json" "erasure"

  HOLD=""
  git -C "$repo" checkout -q -- .

  # The gate arms itself in this repository: both lists come from the Makefile,
  # and a rename there must fail loudly rather than pass everything.
  cd "$start"
  local root spec
  root="$(cd "$(dirname "$0")/.." && pwd)"
  if spec="$(resolve_derived "$root")" && [ -n "${spec//[[:space:]]/}" ]; then
    echo "✓ self-test: the derived set resolves from the Makefile"
  else
    echo "✖ self-test: the derived set does not resolve in ${root}"
    SELFTEST_STATUS=1
  fi

  if spec="$(resolve_pairs "$root")" && [ -n "${spec//[[:space:]]/}" ]; then
    echo "✓ self-test: the content pairs resolve from the Makefile"
  else
    echo "✖ self-test: the content pairs do not resolve in ${root}"
    SELFTEST_STATUS=1
  fi

  if spec="$(resolve_locales "$root")" && grep -qE '^nb .*core/i18n/catalogs/nb\.json' <<<"$spec"; then
    echo "✓ self-test: each language's paths resolve from the Makefile"
  else
    echo "✖ self-test: each language's paths do not resolve in ${root}"
    SELFTEST_STATUS=1
  fi

  if [ -f "$CONTENT_READER" ] && node "$CONTENT_READER" --self-test >/dev/null 2>&1; then
    echo "✓ self-test: the content reader proves its own cases"
  else
    echo "✖ self-test: the content reader does not pass its own cases"
    SELFTEST_STATUS=1
  fi

  if (resolve_derived "$tmp" >/dev/null 2>&1); then
    echo "✖ self-test: a checkout with no Makefile resolved a derived set anyway"
    SELFTEST_STATUS=1
  else
    echo "✓ self-test: a checkout that cannot name its derived set is fatal, not permissive"
  fi

  local count
  for count in "" "three" "-1"; do
    rc=0
    out="$("$0" --repo "$repo" --decisions "$count" 2>&1)" || rc=$?
    if [ "$rc" -eq 2 ] && grep -qF "non-negative integer" <<<"$out"; then
      echo "✓ self-test: --decisions '${count}' is refused, not read as a count"
    else
      echo "✖ self-test: --decisions '${count}' was accepted (exit ${rc}):"
      printf '%s\n' "$out" | sed 's/^/    /'
      SELFTEST_STATUS=1
    fi
  done

  return "$SELFTEST_STATUS"
}

# ── entry point ──────────────────────────────────────────────────────────────

main() {
  local repo="" derived="" pairs="" locales="" mode="gate" hold="" decisions=0

  while [ $# -gt 0 ]; do
    case "$1" in
      --decisions)
        decisions="${2:-}"
        # A count that is not one is refused rather than read as zero or as
        # many: either reading would decide a removal on a typo.
        case "$decisions" in
          '' | *[!0-9]*)
            echo "check-loop-output: --decisions takes a non-negative integer, got '${decisions}'" >&2
            return 2
            ;;
        esac
        shift 2
        ;;
      --repo)
        repo="${2:-}"
        shift 2
        ;;
      --derived)
        derived="${2:-}"
        shift 2
        ;;
      --pairs)
        pairs="${2:-}"
        shift 2
        ;;
      --locales)
        locales="${2:-}"
        shift 2
        ;;
      --hold-back)
        hold=hold
        shift
        ;;
      --self-test)
        mode="self-test"
        shift
        ;;
      -h | --help)
        usage
        return 0
        ;;
      *)
        echo "check-loop-output: unknown argument: $1" >&2
        usage >&2
        return 2
        ;;
    esac
  done

  if [ "$mode" = "self-test" ]; then
    self_test
    return
  fi

  if [ -z "$repo" ]; then
    repo="$(git rev-parse --show-toplevel)"
  else
    repo="$(cd "$repo" && git rev-parse --show-toplevel)"
  fi

  if [ -z "$derived" ]; then
    derived="$(resolve_derived "$repo")" || return 2
  fi
  if [ -z "$pairs" ]; then
    pairs="$(resolve_pairs "$repo")" || return 2
  fi

  if [ -z "$locales" ]; then
    locales="$(resolve_locales "$repo")" || return 2
  fi

  gate "$repo" "$derived" "$pairs" "$hold" "$decisions" "$locales"
}

main "$@"

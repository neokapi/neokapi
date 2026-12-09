#!/usr/bin/env bash
#
# Guard: a pull request does not set files back to what a later main commit
# replaced.
#
# A branch squashed onto a moved main (`git reset --soft origin/main` after
# main gained commits the branch never had) yields a commit whose tree holds
# the branch's stale copy of every file those commits changed. Its diff
# against main reverts them, and CI passes, because the reverted tree was
# itself a passing past state. #3326 reverted #3323 and #3324 this way, and
# #4246 reverted #4236 and #4245.
#
# For each file the change touches, the guard reads what main's own commits
# did to that file over the lookback window before the merge base. A file
# whose new content is the exact blob one of those commits replaced is a
# revert of that commit. Deleting a file a commit added counts only beside
# such a file: on its own it is an ordinary removal, and a sweep of 300 main
# commits found nine of those and no squash revert among them. A revert that
# is meant passes when the pull request's title, body or commit
# messages name the reverted commit, by its pull request number or by at
# least seven characters of its hash, as `git revert` writes it. The failure
# message asks for a line "Reverts #N: <why>" in the body for each one.
#
# Usage:
#     ./scripts/check-main-reverts.sh [BASE [HEAD]]
#
# BASE defaults to the merge base of HEAD and origin/main, and HEAD to HEAD.
# PR_TEXT holds the pull request's title and body (CI sets it).
# REVERT_GUARD_DAYS sets the lookback window in days (default 30).
#
# Replay a merged squash commit C:  ./scripts/check-main-reverts.sh C^ C
#
# Needs main's history back to the window's start: CI checks out with
# fetch-depth 0. Exits 0 when clean, 1 when a revert is found, 2 on misuse.
set -euo pipefail

# --self-test builds a throwaway repository with the three shapes the guard
# tells apart and checks its verdict on each.
if [[ "${1:-}" == "--self-test" ]]; then
	self="$(cd "$(dirname "$0")" && pwd)/$(basename "$0")"
	repo="$(mktemp -d)"
	trap 'rm -rf "$repo"' EXIT
	g() { git -C "$repo" -c user.name=t -c user.email=t@example.invalid -c commit.gpgsign=false "$@"; }
	g init -q -b main
	printf 'one\n' >"$repo/a.txt"
	printf 'keep\n' >"$repo/b.txt"
	g add -A && g commit -qm "Start (#1)"
	g checkout -qb stale
	printf 'branch work\n' >"$repo/c.txt"
	g add -A && g commit -qm "Branch work"
	g checkout -q main
	printf 'two\n' >"$repo/a.txt"
	printf 'new\n' >"$repo/n.txt"
	g add -A && g commit -qm "Change a (#2)"
	# The squash onto a moved main: main's tree under the branch's stale files.
	g checkout -q stale
	g reset -q --soft main
	g commit -qm "Squashed branch work"
	fail=0
	check() {
		local want="$1" name="$2" base="$3" head="$4" text="${5:-}"
		local got=0
		(cd "$repo" && PR_TEXT="$text" "$self" "$base" "$head" >/dev/null 2>&1) || got=$?
		if [[ "$got" == "$want" ]]; then echo "ok   $name"; else echo "FAIL $name: exit $got, want $want"; fail=1; fi
	}
	check 1 "a squash onto a moved main reverts #2" main stale
	check 0 "the same revert passes when the pull request names #2" main stale "Reverts #2: on purpose"
	g checkout -q -b ordinary main
	printf 'three\n' >"$repo/a.txt"
	g rm -q n.txt
	g add -A && g commit -qm "Change a again and drop n"
	check 0 "a new edit, and deleting a file #2 added, is no revert" main ordinary
	exit "$fail"
fi

head="${2:-HEAD}"
if [[ $# -ge 1 ]]; then
	base="$1"
else
	base="$(git merge-base origin/main "$head")"
fi
days="${REVERT_GUARD_DAYS:-30}"
if ! git rev-parse --verify -q "$base^{commit}" >/dev/null || ! git rev-parse --verify -q "$head^{commit}" >/dev/null; then
	echo "check-main-reverts: cannot resolve $base or $head" >&2
	exit 2
fi
base="$(git rev-parse "$base^{commit}")"
head="$(git rev-parse "$head^{commit}")"
since=$(($(git show -s --format=%ct "$base") - days * 86400))

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# The files the change touches and the blob each ends as (all zeros when the
# change deletes it).
git diff --raw --no-abbrev --no-renames "$base" "$head" |
	awk -F'\t' '{ split($1, f, " "); print $2 "\t" f[4] }' >"$work/changed"
if [[ ! -s "$work/changed" ]]; then
	echo "check-main-reverts: no file changes between ${base:0:12} and ${head:0:12}"
	exit 0
fi

# What main's commits in the window did to those files: one line per commit
# and file, holding the blob before and after.
git log --first-parent --no-renames --raw --no-abbrev --format='C %H' \
	--since="@$since" "$base" |
	awk -F'\t' -v changed="$work/changed" '
		BEGIN { while ((getline line < changed) > 0) { split(line, p, "\t"); want[p[1]] = 1 } }
		/^C / { commit = substr($0, 3); next }
		/^:/ { split($1, f, " "); if ($2 in want) print $2 "\t" commit "\t" f[3] "\t" f[4] }
	' >"$work/history"

# A file is set back when its new blob is the blob a main commit replaced.
# The newest such commit is the one reported. A deletion ("D") is reported
# only for a commit that a modified file ("M") already names.
zero=0000000000000000000000000000000000000000
awk -F'\t' -v history="$work/history" -v zero="$zero" '
	BEGIN {
		while ((getline line < history) > 0) {
			split(line, h, "\t")
			n = ++count[h[1]]
			hc[h[1], n] = h[2]; hold[h[1], n] = h[3]; hnew[h[1], n] = h[4]
		}
	}
	{
		path = $1; blob = $2
		for (i = 1; i <= count[path]; i++) {
			if (hold[path, i] == blob && hnew[path, i] != blob) {
				kind = (blob == zero) ? "D" : "M"
				found[++nf] = hc[path, i] "\t" path; fkind[nf] = kind
				if (kind == "M") modified[hc[path, i]] = 1
				break
			}
		}
	}
	END {
		for (i = 1; i <= nf; i++) {
			split(found[i], f, "\t")
			if (f[1] in modified) print found[i]
		}
	}
' "$work/changed" >"$work/reverts"

if [[ ! -s "$work/reverts" ]]; then
	echo "check-main-reverts: no file is set back to what a main commit since $(date -u -r "$since" +%F 2>/dev/null || date -u -d "@$since" +%F) replaced"
	exit 0
fi

# What names a commit as intended: the pull request's text and the change's
# own commit messages.
{
	printf '%s\n' "${PR_TEXT:-}"
	git log --format='%B' "$base..$head"
} >"$work/text"

failed=0
while read -r commit; do
	subject="$(git show -s --format=%s "$commit")"
	pr="$(printf '%s' "$subject" | grep -oE '\(#[0-9]+\)$' | tr -d '()' || true)"
	if grep -qF "${commit:0:7}" "$work/text"; then
		continue
	fi
	if [[ -n "$pr" ]] && grep -qE "(^|[^0-9A-Za-z])${pr}([^0-9]|$)" "$work/text"; then
		continue
	fi
	failed=1
	files="$(awk -F'\t' -v c="$commit" '$1 == c { print $2 }' "$work/reverts")"
	nfiles="$(printf '%s\n' "$files" | wc -l | tr -d ' ')"
	what="${pr:-${commit:0:12}}"
	msg="This change sets $nfiles file(s) back to what they held before ${commit:0:12} (${subject}), which undoes it. Rebuild the branch on current main. If the revert is meant, add the line \"Reverts ${what}: <why>\" to the pull request body."
	if [[ "${GITHUB_ACTIONS:-}" == "true" ]]; then
		echo "::error title=Reverts ${what}::${msg}"
	fi
	echo "✗ $msg"
	printf '%s\n' "$files" | sed 's/^/    /'
done < <(cut -f1 "$work/reverts" | awk '!seen[$0]++')
exit "$failed"

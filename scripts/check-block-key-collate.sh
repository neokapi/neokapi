#!/usr/bin/env bash
#
# Guard: Bowrain SQL never casts a block-key column to another collation.
#
# blocks.id and blocks.item_name are COLLATE "C", and so is every column that
# joins them: each block_id and item_name column, and items.name.
# TestBlockKeyColumnsShareTheBlocksCollation (bowrain/migrations) holds the
# schema to that. A COLLATE clause in a query undoes it from the other side:
# `pr.block_id = b.id COLLATE "default"` compares in a collation no index on
# either column was built in, so the join probes the table by a sequential
# scan, once per row of the outer side. On prod, three such casts in the
# review deck joins made its query eight times slower (12,971 ms against
# 1,604 ms without them).
#
# What fails: in a Go file under bowrain/, a COLLATE clause directly after
#   - a block_id or item_name column, qualified or not, or
#   - an alias-qualified id or name column (b.id, i.name), since an alias
#     does not say whether it names blocks or items.
# Column definitions in migrations (`block_id TEXT COLLATE "C"`, `ALTER COLUMN
# item_name TYPE TEXT COLLATE "C"`) carry a type between the column and the
# clause, and pass. There is no allowlist: a query that needs another order
# sorts by an expression that is not a block key, and a column that needs
# another collation changes by migration, with the schema test changed beside
# it.
#
# Usage:
#     ./scripts/check-block-key-collate.sh              # scan tracked files
#     ./scripts/check-block-key-collate.sh --self-test  # prove the matcher both ways
#
# Wired through scripts/guards/check-block-key-collate.mk into `make lint`,
# `make pre-push` and the Repo guards CI job.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"

readonly CAST_RE='((^|[^A-Za-z0-9_])(block_id|item_name)|[A-Za-z0-9_]\.(id|name))[[:space:]]+COLLATE([^A-Za-z0-9_]|$)'

# scan <file>... prints `file:line: text` for each cast.
scan() {
  grep -nHiE "$CAST_RE" "$@" || true
}

if [[ "${1:-}" == "--self-test" ]]; then
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  cat >"$tmp/q.go" <<'GO'
package store

const deckJoins = `
	LEFT JOIN items i ON i.name = b.item_name COLLATE "default"
	LEFT JOIN pre_reviews pr ON pr.block_id = b.id COLLATE "default"
	WHERE t.block_id collate "C" = $3
	ORDER BY i.name COLLATE "C"`

const ddl = `
	ALTER TABLE translations ALTER COLUMN block_id TYPE TEXT COLLATE "C";
	CREATE TABLE f (block_id TEXT COLLATE "C" NOT NULL);
	SELECT 1 ORDER BY t.concept_id COLLATE "C", t.text COLLATE "C";
	SELECT b.id, b.item_name FROM blocks b ORDER BY b.item_name, b.id`
GO
  out="$(scan "$tmp/q.go")"
  for line in 4 5 6 7; do
    [[ "$out" == *"q.go:$line:"* ]] || { echo "self-test: cast on line $line not caught: $out"; exit 1; }
  done
  [[ "$(wc -l <<<"$out" | tr -d ' ')" == 4 ]] || { echo "self-test: expected four findings: $out"; exit 1; }
  echo "check-block-key-collate: self-test passed"
  exit 0
fi

cd "$root"
files=()
while IFS= read -r f; do files+=("$f"); done < <(
  git grep -liE "$CAST_RE" -- 'bowrain/*.go' || true)
violations=""
if ((${#files[@]})); then
  violations="$(scan "${files[@]}")"
fi
if [[ -n "$violations" ]]; then
  echo "$violations"
  echo
  echo "A COLLATE clause on a block-key column compares outside the collation its indexes"
  echo "use, so the join scans instead of probing. The columns already share blocks' \"C\""
  echo "collation; drop the clause. See $0."
  exit 1
fi
echo "check-block-key-collate: no COLLATE cast on a block-key column in bowrain/ SQL"

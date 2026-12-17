#!/usr/bin/env bash
#
# Guard: every section heading in the two docs sites carries an explicit id.
#
# Docusaurus derives a heading's anchor from its text. A translated page has
# translated headings, so without an explicit id its anchors change, and every
# link into it (`/page#section`, from the page itself or any other) breaks in
# that language. `## The heading {#the-heading}` keeps the anchor in every
# language: the MDX reader keeps the id in the skeleton, and each translation
# writes it as the source spells it.
#
# Checks every h2 to h6 in the .md/.mdx files under web/docs and
# bowrain/web/docs/docs, outside fenced code. A page title (h1) is not linked
# by anchor and is left out, which also leaves out the generated reference
# pages, whose only heading is their title. Docusaurus reads an id of ASCII
# letters, digits, `_` and `-` only, so an id with any other character fails
# too.
#
# Fix a finding with `vpx docusaurus write-heading-ids` in web/ or
# bowrain/web/docs/, which adds the id the heading has today.
#
#   --self-test   check the matcher against known cases and exit
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

# check_file prints "<file>:<line>: <heading>" for each heading with no id.
check_file() {
  awk -v file="$1" '
    /^[ \t]*(```|~~~)/ { fence = !fence; next }
    fence { next }
    /^#{2,6}[ \t]/ {
      if ($0 !~ /[ \t]\{#[A-Za-z0-9_-]+\}[ \t]*$/) print file ":" NR ": " $0
    }
  ' "$1"
}

if [[ "${1:-}" == "--self-test" ]]; then
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  cat > "$tmp/page.mdx" <<'EOF'
# A title needs no id

## Has an id {#has-an-id}

## Missing an id

### Non-ASCII id {#ᴘʟᴀᴄᴇ}

```bash
## a comment in a fence
```

#### Deep {#deep}
EOF
  got=$(check_file "$tmp/page.mdx" | sed "s|$tmp/||")
  want=$'page.mdx:5: ## Missing an id\npage.mdx:7: ### Non-ASCII id {#ᴘʟᴀᴄᴇ}'
  if [[ "$got" != "$want" ]]; then
    printf 'check-heading-ids self-test failed.\nwant:\n%s\ngot:\n%s\n' "$want" "$got" >&2
    exit 1
  fi
  echo "check-heading-ids: self-test passed"
  exit 0
fi

findings=""
while IFS= read -r f; do
  findings+=$(check_file "$f")$'\n'
done < <(git ls-files 'web/docs/*.md' 'web/docs/*.mdx' 'bowrain/web/docs/docs/*.md' 'bowrain/web/docs/docs/*.mdx')
findings=$(printf '%s' "$findings" | sed '/^$/d')

if [[ -n "$findings" ]]; then
  printf '%s\n' "$findings" >&2
  n=$(printf '%s\n' "$findings" | wc -l | tr -d ' ')
  cat >&2 <<EOF

check-heading-ids: $n heading(s) with no explicit id. A translated heading
changes a derived anchor, and links into the page break in that language.
Run \`vpx docusaurus write-heading-ids\` in web/ or bowrain/web/docs/ to add
the id each heading has today.
EOF
  exit 1
fi
echo "check-heading-ids: every docs section heading carries an explicit id"

---
sidebar_position: 3
title: ksed
description: ksed applies sed-style substitutions to the text inside any supported format, then writes the document back in the same format with its structure intact.
keywords: [ksed, sed, substitution, replace, docx, json, xliff, multilingual content]
---

# ksed

Apply `sed`-style substitutions to the human-readable text inside any supported
format, then write the document back in the same format. Only the editable text
changes: a `.docx` keeps its styles, a JSON catalog keeps its keys and shape.

```bash
ksed [flags] SCRIPT [FILE...]
```

`SCRIPT` is a substitution command, `s/regexp/replacement/flags`:

- Any single-byte delimiter works, so `s|a|b|` is equivalent to `s/a/b/`, which
  helps when the text contains slashes.
- The `g` flag replaces every match in a block (otherwise only the first); the
  `i` flag makes the match case-insensitive.
- Replacements support backreferences `\1`…`\9` and `&` for the whole match.
- Pass several substitutions with repeated `-e`.

By default the edited document is written to standard output, like `sed`. Use
`-i` to edit files in place, optionally keeping a backup (`-i.bak`). With no
file, or when the file is `-`, standard input is read.

Editing a binary document produces a binary document: a `.docx` goes back out as
a zip. When standard output is a terminal, ksed does not write those bytes
to it. Use `-i`, redirect stdout to a file, or pass `--force` to write the bytes to
the terminal anyway. Redirected and piped output is never inspected, so `ksed … >
out.docx` and `ksed … | kcat -` write the document as usual. `gzip` and `xz`
follow the same convention for the same reason.

ksed does not edit a Word file that holds tracked changes, because writing the
file would accept every one of them. Accept or reject them in Word first.

## Examples {#examples}

```bash
# Normalise spelling across a Markdown guide (to stdout)
ksed 's/colour/color/g' guide.md

# Rebrand in place across every Word document
ksed -i 's/Inc\./LLC/' *.docx

# Two substitutions, keeping a .bak backup of each file
ksed -i.bak -e 's/v1/v2/g' -e 's/beta//' locales/en.json

# Edit the French translations rather than the source
ksed --target fr 's/Bonjour/Salut/g' messages.xliff

# Reorder with backreferences
ksed 's/(\w+), (\w+)/\2 \1/' names.txt

# Edit a whole documentation tree in place
ksed -R -i 's/colour/color/g' docs
```

## Options {#options}

| Flag | Meaning |
| ---- | ------- |
| `-e, --expression SCRIPT` | Add a substitution script (repeatable). |
| `-i, --in-place[=SUFFIX]` | Edit files in place; append a backup `SUFFIX` if given (e.g. `-i.bak`). |
| `-R, --recursive` | Recurse into directory arguments. |
| `--target LOCALE` | Edit the translation for `LOCALE` instead of the source. |
| `--force` | Write an edited binary document to the terminal anyway. |
| `-f, --format` | Override format detection (e.g. `-f json`). |
| `--source-lang` | Source language (default `en`). |
| `--encoding` | Input/output encoding (default `UTF-8`). |

Recursion is `-R`, not the `-r` the other utilities use. In sed, `-r` means
`--regexp-extended`, and binding it to recursion here would rewrite a whole
directory tree for someone who only asked for a different regexp dialect. `-r`
is therefore left unbound, and typing it is an error.

## Faithful round-trips {#faithful-round-trips}

`ksed` reuses kapi's reader/writer pipeline, so editing a structured format and
writing it back preserves everything that is not the edited text. For formats
with a skeleton (Office Open XML among them) the document's structure, styles
and non-translatable content round-trip unchanged; the fidelity is *semantic*
(the same text and structure), not a byte-for-byte copy. Only the `s///`
substitution command is supported; compose multiple with `-e`.

Inline formatting *within* a block is preserved as well. The pattern matches the
block's text with its inline codes removed, so a substitution can span a bold or
linked span: `s/Hello world/Hi/` matches even when *world* is bold. Editing a
word inside a `<b>` span keeps the span around the new word. Words that a
substitution only adds go into a span when the whole match lies in it, and beside
the span otherwise: `s/Press Save/Press Save now/` leaves *now* outside a bold
*Save*.

When an edit removes the text a code applied to, what happens depends on whether
the code is *deletable*, the same vocabulary constraint the checks use (see
[Inline Formatting](/framework/inline-formatting#editing-text-that-carries-inline-codes)).
A deletable formatting span (bold, italic, a link) that is emptied collapses, so
ksed leaves no empty `<b></b>` behind. A non-deletable code (a line break, a
variable, a placeholder, a subblock reference) is always kept. When it stands
among the words that change, it follows the new text.

## Character references {#character-references}

HTML, Markdown and WebVTT can spell a character as a reference, such as
`&eacute;` for *é* or `&amp;` for *&*. The pattern matches the character a
reference stands for, so `s/café/coffee/` matches `caf&eacute;`, and
`s/caf ouvre/X/` does not match `caf&eacute; ouvre`.

A reference inside a match is part of the matched text:

- The replacement takes its place: `s/café/coffee/` turns `caf&eacute;` into
  `coffee`.
- Where the replacement still contains the reference's character, ksed keeps the
  reference in that place: `s/Le café/La café/` writes `La caf&eacute;`.

A reference outside the match is kept as it is spelled. ksed leaves a match
alone when it starts or ends on a reference and also spans another inline code,
because no position in the block's text maps to that reference.

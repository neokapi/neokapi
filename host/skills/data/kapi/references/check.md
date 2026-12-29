# Check what you changed

`kapi check` checks content against the context in force at its own location: the
voice profile bound there, the terms bound there, and the rule-based checks the
project declares. Run it on what you changed, read the report, repair, run it
again.

```bash
kapi check content/en/page.json --json
```

Read the `--json` report. The text output of a long report is a summary for a
person: the counts, the first 50 findings and one line per repeated warning.
`--all` prints every line of text.

Over MCP the same two questions are `check_file` (a file on disk) and
`check_text` (a draft, with `context_path` naming the destination it is written
for, so the draft is checked as that destination's content).

## Check the change, not the project

After editing files in a repository:

```bash
kapi check --diff-against HEAD --json
```

Only the content blocks the change touched are checked, each block whole.
`scope.files` lists every changed file and what became of it, and a finding's
`location.lines` gives the lines of its block.

Three more ways to name the change:

```bash
kapi check --diff-file patch.diff --json   # a diff you already hold; `-` reads stdin
kapi check --staged --json                 # exactly what the next commit records
kapi check --diff-range origin/main...HEAD --json
```

`--staged` reads each file from the index, so unstaged edits and untracked files
do not count. `--diff-range A...B` reads each file from B and nothing from the
working tree, and checks the change B made since its merge base with A. Finding
lines are the lines of the version checked.

## Read the report

Read `execution.contexts` to confirm the effective voice selection, profile and
channel, then the findings and `execution.analyzers`. Fix the relevant findings
within the requested scope and re-check.

Each finding has `fails`. The check fails (exit 3) when at least one finding
fails; `summary.failing` counts them. Fix every failing finding. A finding with
`fails: false` reports: an advisory rule, a voice pattern or style measure
nobody has marked `fails: true`, or `suggested: true` for a rule nobody has
confirmed yet. Weigh those
and fix what the context supports. The `score` is reported and decides nothing.
For the failing findings that have a `fix`, run `kapi fix --json` on the same
files: it applies each replacement through the change service and lists the
findings left for you to rewrite.

Every word rule is a term, and every word-rule finding has rule id
`terms.vocabulary` (`Forbidden term "x" found`, `Competitor term "x" found`,
`Retired term "x" found`) wherever the rule is stored. `metadata.from` names a
source other than the project's terms: a bound pack (`pack technical-docs`), a
rule established across the workspace, or `a rename that applies elsewhere in the
project`: the new name in a file where the rules file says to keep the old one.
Put the old name back there. The voice's pattern rules are
`voice.style` and its siblings, and a translation's term findings come from the
`terms.target` analyzer: `terms.terminology` for a required rendering that is
missing, and `terms.vocabulary` for a word to avoid in the translation's
language, which the message gives (`Forbidden term "x" found (fr)`).
A pattern the voice sets for a language is checked on translations into it (the
`voice.target` analyzer) and on words a file marks as that language, with the
language in the message as well.

A finding whose rule names a replacement has `fix`: a `replace_text`
operation that puts the replacement in place of the flagged words, naming the
revision the check read. Send the ones you mean to apply in a change set's
`ops`, to `apply_edits` or `kapi apply -`, rather than retyping the edit. A fix
names its words by their place in the text the check read, so put the fixes for
one block in one operation with their `edits` together: a second operation on
the same block works on the text the first one left. A fix whose block changed since
the check is refused as `stale` with the current text; check again and use the
new finding's fix. Read the sentence around the flagged words first: when the
replacement needs the words around it to change too, an article or an
agreement, write that edit yourself.

A finding with no `fix` is one to edit by hand: its words have an inline code
among them (a link, bold, a placeholder) that a plain-text replacement would
delete, or it is in the file of a translation. Read the block, write the
edit with the codes kept, and send it as your own `replace_text`.

A `links.wrong-address` finding is about a translation whose link or picture is
the one of the same words in another place, `metadata.other_file`. It never
fails. `suggestion` is the address its own source has. Read both sentences, and
when the address is wrong, send a `set_attribute` on the translation's edition
(`"edition": "nb"` in `at`) with the code in `metadata.code`, the attribute
`href` for a link or `src` for a picture, and the address as its value.

Unsupported semantic guidance still needs review against the retrieved context:
a passing verdict covers only the checks that ran. If the same finding persists or
contradicts the governing guidance, report the unresolved issue rather than
rewriting unrelated text around it.

A rule can be scoped, so the same word can be permitted in one place and retired
in another: the old name may be allowed in the migration guide and nowhere else.
When a check flags something that reads as correct in context, surface it to the
user instead of silently rewriting.

## Say what you checked against

`evaluation` names the state the run was evaluated against. Quote it when you
report a result, so the verdict can be read again later:
`evaluation.context.project` and `evaluation.context.revision` (the workspace
position the terms, voice rules and decisions were read at),
`evaluation.tool.version`, and `evaluation.analyzers`, which says which
analyzers covered the content and which did not. `kapi check --ship --json`
has the same object at the top level of its gate output, once for the whole
run, so a gate result quoted from a CI log can be read against the same facts.

`evaluation.context.stale` means the blocks kapi has stored were read from files that
have since changed, so anything counted over content is out of date. Run
`kapi up` to read the files again, then check again. Report the finding as
measured against files as they were if you cannot. When `stale_reason` says
kapi has read no content from the project yet, nothing is out of date: only the
term use counts are empty, and the verdict is valid without running anything.

A missing `evaluation.context` means the check ran on files outside any project:
no voice profile, terms or recorded decisions applied. Run the check from inside
the project, or with `-p`, before treating a pass as governed.

## Exit 4 is never a pass

Exit 4 means the check did not run. Read `did_not_run_cause` before you
continue:

- `checker_invalid`: a kapi checker is broken, and nothing the run reported can
  be trusted. Stop and report it.
- `nothing_to_check`: the change touched no content, or kapi found no text it
  can read in the file, such as a presentation made of pictures. `did_not_run`
  names such a file. Tell the person that its content was not checked.
- `content_not_checked`: content was left unchecked, and `did_not_run` names it.

A pass covers the files kapi found text in. `target.no_content` lists the
others, and with `--ship` each gate's `coverage.no_content` does. Name them when
you report the result.

## Warnings

The report's `warnings` list names configuration problems. A warning never
changes the verdict, the score or the exit code, and it clears only when the
configuration changes.

- `voice.unknown_key`: an unknown key in a voice profile, with the file in
  `source` and the key's dotted path in `key`.
- `format.no_reader`: a declared file, in `source`, that the check did not read
  because the plugin supplying its format is not installed. Nothing in that file
  was checked. Install the plugin the message names before relying on the result
  for it. A check of a directory or a glob lists each file it found and cannot
  read the same way.

A file the check found and could not parse is a failing `structure.unreadable`
finding whose message names the file and the parse error. Fix the file, or
report it; the rest of the report is still valid.

Fix the named configuration when it is in scope, or report it.

## Release gates

```bash
kapi check --ship --json
```

The ship gate adds the project's release policy: the voice gate, which fails
on a failing finding and reports the compliance score, and, where `kapi.yaml`
declares one, the translation-coverage bar in `ship_gate:`. See [project.md](project.md) and
[translate.md](translate.md).

The kapi Claude Code plugin runs two checks for you once it is installed. The
edit hook runs after each edit and checks the one file the edit wrote, as
`kapi check <file>` does: names, spellings and word rules fail, and tone
reports unless a rule marks it. A failing finding comes back beside the edit's
result, with the fix when the rule names one; correct the file before you
report the work done. The Stop hook runs these project gates when you finish.
Each run of either hook is recorded in the project's log under your session,
and `kapi context log` lists it: a finding one run reports and your next run
on the same file no longer finds counts as caught. The MCP tool `context_session_summary`
returns the counts `checked`, `failing`, `caught` and `files` for a session.
The hook records under the assistant host's session id. Without `session`, the
tool reads the session with the project's latest check run, or the session
that recorded last when no session ran a check, and names it in `chosen`; pass
`session` to read another.

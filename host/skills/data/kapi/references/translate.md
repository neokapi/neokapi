# Translate, enforce terminology, publish

Translate content, enforce terminology, and round-trip the result back into its
original format with the local `kapi` CLI. For ongoing work, bind the locales,
voice profile, and terms in a project first; see [project.md](project.md).

## First decide: one-off file, or a project?

**A single file you just need translated** (a document, a deck, one catalog):
translate it directly. There is nothing to set up. `kapi extract` with no `-o`
reads a *project's* content config (given loose files it fails, asking for
`-o <work.kpz>`); the ad-hoc form `kapi extract <files> -o work.kpz --target-lang
<lang>` builds a `.kpz` workspace instead and needs no project. For one file,
just round-trip it:

```bash
kapi pseudo-translate <file> --target-lang qps        # quick readiness pre-flight
kapi translate <file> --target-lang <lang> -o <out>  # reads the format, translates, writes it back
```

kapi preserves structure, tags, and placeholders (round-trip). Add `--credential
<name>` when it needs a model provider. That's the whole task for a one-off file.

**Ongoing work (a whole app, the same locales repeatedly), or translating it
yourself under voice + terminology guardrails**: bind a project first
(`kapi init`). When you write the translation yourself, write each block as an
edition of its source with `kapi apply` (below); `kapi extract → fill the
targets → kapi merge` is the route for a bilingual file a translator or a CAT
tool fills. Inside a project, `kapi extract` and `kapi merge` operate on the
project's content; run them inside one (or with `-p <path to kapi.yaml>`).

## Commands at a glance (use these exact forms)

Run these as written; don't guess flags. When in doubt, `kapi <cmd> --help`.

```bash
kapi extract --target-lang fr                  # → out/<file>.en-to-fr.xliff (comma-separate for several locales)
kapi merge -i out/*.xliff                       # XLIFF/PO come via -i (repeatable); only a .kpz may be positional
kapi check --ship --json                              # the gate: voice + terminology + rule-based checks in one shot (prefer this)
kapi exec term-check ./locales/en.json --target ./locales/fr.json --target-lang fr   # source POSITIONAL, its translation via --target; reports, exits 0
kapi terms lookup "board" -t fr              # approved wording; -s/-t, not --*-lang; -s defaults to the project's source language
kapi store locales/en.json                    # the voice and terms that apply to the file
```

Inside a project, prefer `kapi check --ship` over running `term-check` or the
rule-based checks by hand: it runs every bound gate together and pairs
source↔target for you.

## Translate the content yourself, through kapi (don't hand-translate files)

Translate the content yourself (no provider needed), but route the
translation **through kapi** so the guardrails actually apply. Don't read the source
file, translate it in your head, and write the target file directly: that quietly
skips terminology, placeholder and format integrity, and the voice profile, the very
things kapi exists to enforce, and the things a human reviewer will later hold you to.
Instead, let kapi pull out the text and the rules, do the translating, and let kapi
write it back. (Inside a project, the kapi Claude Code plugin enforces this with a
PreToolUse hook that blocks direct edits to generated target files; route the
change through kapi, or edit the source.)

### Write each block as an edition of its source

Inside a project, the file of a translation `kapi.yaml` keeps is an edition of
its source document. Read the source's blocks, write the translation of each one,
and send them to `kapi apply` (MCP: `apply_edits`) at the source document with
the language as the edition: one `set_content` per block, with `if_match:
"absent"` for a block the translation does not have yet and the source block's
`<x id="…"/>` tokens kept. The change set creates the translation's file, and
each block is checked against the voice and terms as it is written. See
[edit.md](edit.md), "Write a translation", for the operation.

```bash
kapi inspect docs/guide.md --jsonl     # the source blocks, each with its ref and rev
kapi context docs/guide.md             # the voice and terms that apply to the file
kapi terms lookup "<term>" -t fr       # the approved wording
printf '%s' '<change set>' | kapi apply -   # one set_content per block, "edition": "fr"
```

### Or fill a bilingual file and merge it

For a translator or a CAT tool that fills a bilingual file, extract one, fill it,
and merge it back:

```bash
kapi extract --target-lang fr        # bilingual file with source + empty targets (out/*.xliff)
kapi context <file>                  # the voice and terms that apply to the file
kapi terms lookup "<term>" -t fr  # the approved wording
```

Fill each entry's `<target>` following the voice and the approved terminology,
preserving placeholders; reuse any targets prefilled from content memory. Then merge
it back, and treat the task as unfinished until kapi confirms the result:

```bash
kapi merge -i out/*.xliff            # write translations back into the target files + content memory
kapi check --ship --json                   # in a project: voice + terminology + rule-based checks in one gate
kapi check ./locales/en.json --target ./locales/fr.json --target-lang fr --termstore <store>   # no project: name the terms store (default: ./terms.db, when it exists)
```

Each entry of the extract (an XLIFF `<unit>` or `<trans-unit>`, a PO message) has the revision of its
translation and of its source (`<mda:meta type="if-match">` and `type="basis"` in XLIFF,
`#. kapi-if-match:` and `#. kapi-basis:` in PO). Leave them as they are: merge checks the
file against them. Leave each entry's `<source>` (or `msgid`) as it is too: an entry whose
source is not its block's is stale. `kapi merge --json` counts each entry as `applied`, `stale` (its
source changed since the extract; run `kapi extract` again for it), `skipped` (empty,
or a translation that changed in the project meanwhile and
`defaults.merge.conflict_policy` kept), or `refused` (the target dropped a placeholder
or tag the source protects, or broke a term rule; stderr names the rule. Fix the target
and merge again). A non-zero `stale` or `refused` is work left. For a Markdown or HTML
source that gained or lost a paragraph since its translation was written, an entry you
leave out keeps the translation of its own text when kapi wrote the translated file.
kapi has no record of a file somebody translated without it, and merge refuses that file
unless you translate every entry.

`kapi check --ship` is the gate inside a project: read its findings, fix them, and re-run
until it passes. For a one-off file with no project, `kapi check <source> --target
<translation>` plays the same role: it exits 3 while a finding fails. `kapi exec
term-check` reports the same terminology findings and exits 0 whatever it finds, so a
clean exit from it proves nothing; a run that read no translation in `--target-lang`
exits 4 and names `--target`. Either way, a clean result, not a written file, is
the finish line.

## Or have kapi call a provider (unattended / CI)

When no assistant is in the loop, kapi can translate via a configured provider.
This needs a saved credential (`kapi credentials add`) or `--api-key`. The two
are not interchangeable when the provider is self-hosted: `--base-url` belongs
to the saved credential and applies only on the `--credential` route, because an
inline `--api-key` resolves before an endpoint is attached and calls the public
host.

```bash
kapi run translate-qa -i ./locales/en.json --target-lang fr --json   # translate + checks
kapi translate ./deck.pptx --target-lang ja -o ./out/deck.ja.pptx
```

`--target-lang` is single-valued and a list such as `fr,de` is refused before
anything runs, so run one command per locale. A bound voice
profile and terms still apply. Format is detected from the extension and
written back unchanged (round-trip), preserving structure, tags, and placeholders.

When a source block has changed since it was last translated, `translate` sends
the block's own prior approved translation to the model as reference, so the
model revises the settled wording rather than starting over; `kapi exec
translate --reuse none` turns that off (`--reuse prior` is the default). Fuzzy memory matches are
never sent to the model; `recycle` applies them before translation.

## Bring a project up to date (status → up → review)

In a project, don't translate file by file; bring the whole project up to date.
State is derived from the files on every command (like `git status`), so always
start by reading it:

```bash
kapi status                  # per-locale coverage + each scope's ship standing
kapi up                      # catch up: loop the project's default flow over ALL
                             #   content × every target language until each scope
                             #   ships or waits for review; runs locales concurrently
kapi up --plan               # dry run: pending work, content-memory leverage, token estimate
kapi up --json               # NDJSON event stream (one event per line, final
                             #   record = the result); use this to drive the loop
```

`kapi up` is the one verb that runs the loop. With no `defaults.flow` in `kapi.yaml` it
runs the built-in default flow (content memory recycle → AI translate) and materializes the
translated files. Drift is never an error: a behind locale is *pending*, and work
a machine can't finish *waits for review* (reported, exit 0), so neither blocks you.
The summary's `produced` counts the translation units this run wrote, each
counted once when it is written: a unit filled, and a unit redrafted after its
source changed. `waiting for review` counts the drafts not written because they need review
first, apart from it. The result record has both as `produced` and `waiting_for_review`.
Its `not_in_files` counts the translations that wait and that the language files do not
have: `kapi merge` writes them. A run
over a project with nothing new reports `produced 0`, whatever waits for
review, and a run that fails part-way says on stderr how many units it wrote
before it failed. A server run (kapi-bowrain)
writes to the server, so its summary leaves both figures out. To try kapi with no
credentials, `kapi translate --provider demo` (or `provider: demo` on a flow's
translate step) drafts offline with illustrative output.

When the source of a block changes after a person or an agent wrote its translation, in
the file or with `kapi apply`, `kapi up` leaves the translation and marks the block. It
never writes over it. Update the wording yourself with `kapi apply`, against the present
source, or run `kapi context redraft` for a new draft. `left_for_person` in
`kapi up --plan --json` counts these blocks, and `kapi status --review --json` marks each
with `left_for_person: true`. The same applies to a translation that was made outside
kapi, before the first run or beside it. `original_changed` in `kapi status --json` counts
those: they still ship, and `kapi check --ship` reports them without failing.

In `kapi up --plan --json`, `to_translate` is the number of blocks the next run works
on. `held` counts translations that are ready in a language that waits for a person;
another run does not change them. They are not in the language files yet.
`kapi status --review` lists them, and after the approval `kapi up` writes them.

Every flow run (`up`, `translate`, `pseudo-translate`, `run`, `exec`) writes a
file only while its content is still the same as when the run began: a file someone
saved meanwhile keeps their bytes, and the run reports it as changed while the
run worked (run again). In a project each file a run writes is recorded in the
block history as the flow's edit, with the source each translation was made
from, which is how `kapi status` tells a rewritten source under the loop's
translation from a new one. That record is part of the project's context: in a
fresh clone of a project connected to a server, `kapi up` and `kapi pull` read
it first. `kapi status` names `kapi context sync`, which reads the context
alone, while the translations on disk have no recorded history. To see
what a run would change, add
`--print-ops`: the run writes no file of the project and records no change, and
prints the change set (`set_content` per translation, with its `if_match`, its
`basis`, and in `origin` the tool that produced it). `kapi apply` of that
output writes the bytes the run would write. Under `materialize: on-converge`
a translation whose file does not exist yet is kept in the workspace instead,
and `kapi merge` writes its file.

```bash
kapi up --print-ops > change.json   # one pass, no file written, the change set on stdout
kapi apply change.json              # apply exactly what was printed
```

An empty `ops` list means there is nothing to apply, and `kapi apply` of it
changes nothing. Every file left out of the change set is named on stderr. A run writes a
target file whole from its source, and `kapi apply` edits the file as it
is, so a target file the two would write differently (an entry only the
target has, or a key the source gained that `kapi apply` cannot add there,
or adds in another place) is left out, and `kapi up` writes it. So are a file `kapi.yaml` does not keep there (an `-o` path), a
conversion, an archive, and every file of a locale `kapi up` would block at
its ship gate. In a project, `kapi translate`, `pseudo-translate` and `run` without
`-o` write no file, so they print nothing: use `kapi up --print-ops`. A printing
run reads the content memory as it is (a pass that writes first takes the
committed translations into it), and `kapi apply` records the change as yours,
not as the tool's draft: it does not keep the `origin` the printed operations
state, and prints a one-line `note:` saying so. Use
`--json` for the machine-readable event stream; the `up` and `up_plan` MCP tools
expose the same loop and dry run to an assistant. `kapi run <flow>` is only for a
*custom* one-off pipeline (one named flow, one pass); the daily loop is `kapi up`.

In a server-connected project (`kapi.yaml` has a `server:` block), `kapi up` runs on
the Bowrain server by default and streams progress back; `kapi up --local`
runs the loop on this machine and pushes the results. The server run outlives
the stream that watches it, so with `--json` the first record is `run_started`
with the run's `id`, and the result record has `run` (`id`, `state`,
`passes`) beside `watch`. A `watch.complete` of false means the stream ended
before the run did and the run may still be going: read `run.state`, and ask
`kapi status` about `run.id` rather than reporting a failed run.
`kapi push` / `kapi pull` are
**transport only**: they move project state and never translate. There is no
`kapi sync`.

Review approves a translation, moving it past `translated` to the approved rung.
Output a person reads says "approved"; JSON, `kapi.yaml` and `kapi apply` keep the
status value `established`. The queue and the approval are two commands:

```bash
kapi status --review              # blocks awaiting a person, in every language
kapi status --review --lang nb    # one language (repeat or comma-separate for several)
kapi inspect src/en.json --jsonl  # each block's editions, with the revision a decision names
# approve one: a decide operation on the edition, bound to the revision read
kapi apply <<<'{"ops":[{"op":"decide","at":{"doc":"src/en.json","block":"save.label","edition":"nb"},"if_match":"r:74dbfac2ed1c9d6e","outcome":"establish"}]}'
```

One queue covers every language. A row has `language` and, when the language
is the project's source, `is_source: true` with a `status` on the authoring
ladder (`written`/`established`); `languages` in the JSON counts the pending
blocks per language. A row's `ref` is the block a decision names: copy it into
`at`. Its `file` is the translated file, where the same key can be another
block, and an operation that puts the two together is refused as `ambiguous`.
`kapi apply` records a person's decision on a translation (`establish` or
`reject`) and on source wording (`establish` with no edition); a decision binds
to the revision it names, and one whose translation changed since it was read is
refused as `stale`. A row with `stale: true` has a translation of an earlier
original. An approval of it needs `basis`, the block's own `rev` in `kapi inspect`,
and only after somebody compared the two texts. Without it the whole change set is
refused (`stale`, subcode `earlier_original`). Subcode `newer_edition` means that a
newer translation is ready and not in the file: `kapi merge` writes it, then review
that one. `kapi status --review --earlier-original` lists the approved translations
that were made for an earlier original, each beside both originals: a person rejects
the ones that no longer fit.

Over MCP, each `review_queue` row has the `ref` a decision names, and
`review_block` reads it with the `rev` of the edition under review, and the
block's text, status and review context under `block`. An
assistant pre-reviews with `apply_edits`: a `decide` operation at that `ref`,
`if_match` the `rev`, outcome `prereview`, a `score` from 0 to 100 and its
`reasons`. The person working the queue reads it beside the block; an
assistant's `establish` or `reject` is refused as `not_permitted`.

The decision lands in the project store and counts the edition as approved,
so the next `kapi up` can ship it. `kapi check --ship` is the opt-in release
bar: it runs the project's voice, terminology and rule-based gates plus the
`ship_gate` / `source_gate` coverage gates and exits non-zero only when you ask
for it; ordinary target drift never blocks.

## Keep terminology consistent

```bash
kapi terms import terms.csv --format csv -s en -t fr --local   # also: json, tbx
kapi terms lookup "checkout" -s en -t fr --json
kapi exec term-check ./locales/en.json --target ./locales/fr.json --target-lang fr --json   # flag wrong/missing terms (reports; kapi check gates)
kapi exec term-check ./locales/en.json --target ./locales/fr.json --target-lang fr --term-rules rules.yaml   # ad-hoc rules from a file (a `term_rules:` list) instead of the project's terms store
kapi terms occurrences "checkout"                                        # where the term (or a concept id) is used in the extracted content
kapi terms validate                                                      # structural errors; terms with no forms
kapi terms expand --dry-run                                              # propose each target term's forms (plural, definite...)
kapi terms expand --locale en --dry-run                                  # the regular forms of English terms, without a model
```

`occurrences` reads the project's block cache, so the project must have been
extracted (`kapi up` or `kapi extract`); a concept id is searched under every
term it has, in every language.

A term's `forms` are the shapes it takes in its own language, such as the
Norwegian plural `varsler` for `varsel`. A rendering that changes the word is
recognised as the term only when the term lists that form, and
`kapi terms validate` warns about each target term in an inflecting language
that lists none. `kapi terms expand` asks a model for the forms, drops any that
do not open with the term's first three characters or that spell another term,
and writes the rest into the project's terms store. An English term gets its
regular forms from the spelling and needs no model; `--provider` also gets the
irregular ones ("children"). From your shell, run it with
`--dry-run` and give the user the command without it, because only a person
writes the terms of a project. Review the forms first: a wrong form makes a check accept
a word it should not.

When `term-check` reports a missing term, the finding names the preferred
wording and the concept, and lists the other renderings the terms accept. Any of
them passes, as written or in a form its term lists. When the target already
uses a correct inflection that the term does not list, add the form to the term
rather than rewording the translation. A source term matches as a whole word, so
`flow` matches in "the flow runs" and is skipped inside `workflow`. In an English
source a term also matches with -s, -es, -ed or -ing added (-d after a final e),
unless it is marked `"exact": true`. A source term in another
language matches as written or in its listed forms, which
`kapi terms expand --locale <source language>` proposes. A term inside the
source's inline code, a quoted `kapi` command, an example command line or a flag
name is not demanded, because code keeps its words in a translation. Source
word rules leave code out with `scope: prose` instead.

Use the approved (preferred) term; avoid deprecated/forbidden ones. A bound
terms store also feeds the translation step, and so does a `term_rules:` list in
the translate step's config (one term, its replacement, `advisory: true` for a
rule that only reports), the same
shape as every word rule, including the `terms:` a voice file contains. The ship
gate checks your translation against the same list, and a miss fails it unless the
rule is advisory.

## Publish (format round-trip)

```bash
kapi formats --json                 # what reads and writes
kapi inspect --stats ./report.docx --json          # translatable word/segment count
```

Direct round-trip, or a bilingual extract → translate → merge cycle for vendor
or human translation:

```bash
kapi translate ./report.docx --target-lang fr -o ./out/report.fr.docx
kapi extract -p kapi.yaml --target-lang fr --format xliff2          # emit XLIFF
kapi merge -i ./out/*.fr.xlf -p kapi.yaml                          # merge back
```

Native readers/writers cover document, data, catalog, and office formats,
offline, with no plugin. This includes mobile/app catalogs (Apple String Catalog
`.xcstrings`, `.strings`/`.stringsdict`, Android `strings.xml`, Flutter `.arb`,
i18next JSON, `.resx`) and content formats like Markdown and MDX. A few
specialized or legacy formats are available through the okapi-bridge; map an
extension to a bridge format on `kapi exec <tool>` with
`--map '*.sdlppx=okf_sdlpackage'`. When the bridge is installed it can
shadow a shared extension (e.g. `.strings`, `.xml`, `.resx`); pass
`--format <name>` to force the native reader.

## How to apply

1. Confirm the format reads **and** writes (`kapi formats`); for write-limited
   formats (e.g. PDF is read-only), extract to a bilingual format instead.
2. Bind a voice profile + terms so output is on-brand and consistent.
3. Pre-flight with `kapi pseudo-translate <file> --target-lang qps` to surface
   hardcoded or untranslated strings before real translation.

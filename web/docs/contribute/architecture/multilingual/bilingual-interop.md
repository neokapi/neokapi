---
id: bilingual-interop
sidebar_position: 1
title: "Bilingual format interop"
description: "kapi extract writes a bilingual file for a translator, and kapi merge applies the returned targets. The content memory supplies matches on extract and stores targets on merge. The native format is the lossless bilingual .kpz, and XLIFF 2.x and PO serve third-party tools."
keywords: [neokapi, architecture decision, bilingual, XLIFF, PO, extract, merge, content memory, interchange]
---

import { RoundTripDiagram } from "@neokapi/docs-shared";

# Bilingual format interop

## Summary {#summary}

`kapi extract` writes a bilingual file for a translator or reviewer. `kapi merge`
applies the returned targets to the translations of the project's sources
through the change service ([the change contract](../engine/the-change-contract.md)). The
project's
[content memory](../context/content-memory.md) takes part on both sides of
that loop. It pre-fills targets on extract and stores accepted targets on
merge, so each pass costs less than the one before.

Interchange has two tiers. The choice depends on who receives the file. The
**bilingual `.kpz`** is the native format. It is lossless, deterministic and
content-addressed, and a neokapi tool reads it at the other end
([Content packages](content-packages.md)). **XLIFF 2.x and PO** are the tier for
interoperability with other tools. Use them when the recipient works in a
third-party translation tool.

Both tiers use the same two verbs. Every unit records the revisions it was
extracted against. Segmentation is a stand-off overlay over the runs
([Segmentation](segmentation.md)). A project can therefore turn segmentation on
or off between extractions without breaking a merge.

<RoundTripDiagram
  forward={[
    { label: "sources", sub: "project content", role: "io" },
    { label: "extract", sub: "kapi extract", role: "tool" },
    { label: "bilingual file", sub: ".kpz · XLIFF · PO", role: "io" },
  ]}
  back={[
    { label: "returned file", sub: "targets filled in", role: "io" },
    { label: "merge", sub: "kapi merge", role: "tool" },
    { label: "sources", sub: "per-locale output", role: "io" },
  ]}
  hub={{ label: "content memory", sub: "project store" }}
  forwardIndex={1}
  backIndex={1}
  forwardLabel="pre-fill"
  backLabel="absorb"
  ariaLabel="The extract and merge round trip, with the content memory pre-filling on extract and storing targets on merge"
  caption="One loop for both formats: the native bilingual .kpz and the XLIFF/PO tier use the same verbs."
/>

## The two verbs {#the-two-verbs}

`extract` and `merge` are top-level commands, not named flows. An engineer who
reads `kapi --help` sees them next to `run`. Their flags (a repeatable `-i`, a
collection filter, a conflict policy) do not fit a flow step's config.

```bash
kapi extract                              # every target locale in the recipe
kapi extract --target-lang fr
kapi extract --target-lang fr,de,es
kapi extract --only mobile                # one content collection
kapi extract --pattern 'src/**/*.json'
kapi extract --format kpz                 # the native bilingual carrier
kapi extract --xliff-version 2.0
kapi extract --no-memory
kapi extract --redact                     # placeholders out, originals stay local

kapi merge -i out/app-en-to-fr.xliff
kapi merge -i file1.xliff -i file2.xliff -i file3.po
kapi merge -i 'vendor-return/*.xliff'
kapi merge -i vendor-return/
kapi merge -i vendor-return/ --no-memory-update
```

Both verbs handle every target locale in one pass. Without `--target-lang`,
they use the recipe's `target_languages`. A comma-separated subset limits the
run to those locales. Extract writes one output file per source→target pair,
and all files share one extraction batch id. On merge, `-i` is repeatable and
takes a path, a glob, or a directory. One invocation can therefore merge a
vendor's whole multi-language return. Merge detects the format of each input,
and one batch can mix XLIFF and PO. A failure on one pair or input is reported
for that item, and the rest still apply. The exit code shows whether any item
failed.

Both verbs resolve the project like every project-aware command: an explicit
`-p`, then `KAPI_PROJECT`, then the git-style upward walk to a `kapi.yaml`
recipe ([the project model](../context/project-model.md)). `merge` needs a project or a
`.kpz` workspace. `kapi merge work.kpz -o out/` writes the target-language
files of an ad-hoc workspace with no project in scope
([Content packages](content-packages.md)). Inside a project, `kapi merge` with no
`-i` writes the target-language files from the project's block store. This is
the output step for a process-only run. The targets stored for a source become
one change set on its translation, and the change service writes it from the
source's skeleton. If a translation already contains every stored target and
every block of its source, merge leaves it unchanged and does not count it. If
the source of a translated document gained or lost a block, merge writes the
document again, with the new block in the source's language. A collection
without a `target` is source-only and gets no file. With neither a project nor
a workspace, merge reports an error and does not guess.

## The monolingual round trip {#the-monolingual-sibling}

`extract`/`merge` are the **bilingual** round trip: source out, target back.
A parallel **monolingual** round trip uses the same content model for
source-language work. `kapi inspect` reads a file into blocks, each with its
reference and revision. `kapi apply` writes a change set of reviewed edits back
through the byte-faithful round trip
([the change contract](../engine/the-change-contract.md), [Agent surfaces: MCP and skills](../surfaces/agent-surfaces.md)).

The two pairs share the engine: a format reader and writer
([the format system](../engine/format-system.md)) and the skeleton store for
faithful reconstruction. They solve different problems, so they stay separate
verbs:

- `kapi apply` applies a **reviewed** change set (a content fix, a decision, or
  an edit to a term, a memory pair, a recipe field) whole or not at all. Each
  edit is guarded by the revision it read and by the inline-code fidelity
  guard. When an edit is stale, the command exits with the gate code, so a fix
  loop reads again. It never adds anything to the memory as a side effect.
- `kapi merge` applies a **translator's returned targets**. By default it adds
  every accepted target to the content memory. Building up the memory is the
  purpose of merge. Merge also sends the targets as a change set, guarded by the
  revisions recorded in the returned file. The conflict policy handles a
  translation that changed in the meantime.

If `apply` were part of `merge`, monolingual source edits would pollute the
memory. If `merge` were part of `apply`, the conflict policy and the bilingual
span mapping would be lost.

## Carriers {#carriers}

**Native: the bilingual `.kpz`.** This is a task-scoped profile of the `.kpz`
container ([Content packages](content-packages.md)). It contains one
source→target pair, the blocks with faithful inline codes, the segmentation
and alignment overlays, the skeleton of each source for the round trip, and the
relevant memory matches and term context. All of this is in one lossless,
deterministic, content-addressed file. You select it with `--format kpz`. It
is lossless where XLIFF loses data. It includes memory and term context inline
instead of as separate TMX/TBX attachments. Because it can be Merkle-hashed, it
supports review with verified integrity and diffs. It is interchange within the
*ecosystem*: both ends need a neokapi reader. A cross-vendor standard would
need an open specification and a second implementation. The file format alone
does not provide that.

**Interop: XLIFF 2.x and PO.** Use these for any recipient on a third-party
tool. `extract` writes XLIFF 2.2 by default, so an unknown recipient gets a
safe choice. The reader accepts the whole 2.x namespace family
(`urn:oasis:names:tc:xliff:document:2.0`, `…2.1`, `…2.2`) and keeps unknown
2.x attributes through the round trip. The writer takes
`--xliff-version 2.0|2.1|2.2` for tools that require an older version. You
select PO (gettext) with `--format po`. It writes one entry per segment span
(the whole block when there is no segmentation overlay), with kapi's
bookkeeping in developer comments (`#. kapi-block: <id>`).

A `<unit>` with a `<source>` and no `<target>` is the normal shape of an
extraction sent to a translation step. The reader records a zero-width target
position after `</source>`. The writer writes the `<target>` element there when
a translation exists. A file read without a target is written with one. A run
that translates nothing writes back the bytes it read.

Other bilingual formats (XLIFF 1.2, Qt TS, the timed-text formats) are still
supported as ordinary formats with their own readers and writers
([/formats](/formats)). You cannot select them as an extract format. A project
whose sources use one of them extracts *from* it into one of the formats above.

## Annotations in carriers {#annotations-cross-the-carrier}

A block's runs contain the structure of the source document. Conclusions from a
governance pass about that content are stored stand-off on an anchor
([the content model](../foundations/content-model.md)). XLIFF 2 has a place for such a
conclusion, and kapi keeps it in both directions.

**Reading.** An `<mrk type="term">` becomes a term overlay span. Every other
`<mrk>` type becomes an `xliff2:mrk` span with its declared type. A marker this
engine does not understand still records someone's decision, so the reader
keeps it. The reader collects `<sm>`/`<em>` pairs the same way, because XLIFF 2
uses them for a span that does not need to nest. An `<sm>` with no `<em>` marks
nothing and is dropped. The same cursor walk that builds the segment spans
moves the marker positions onto the block.

**Writing.** A writer declares that it can draw annotations. This is a writer
capability, like generative and interchange. An `InlineAnnotationWriter` lists
the annotation types it can draw. The registry records them in `FormatInfo`
without loading a plugin ([the format system](../engine/format-system.md)). The
declaration is an upper limit. `defaults.annotations.write` in the recipe can
narrow it but cannot widen it. A type that a format cannot write has no effect
and causes no failure, because one recipe describes many outputs. The XLIFF 2
writer draws a located term as an `<sm>`/`<em>` pair inserted into the inline
IR at write time. It never uses an `<mrk>`. Only the pair can mark a span that
does not nest inside one element, and anchors exist to express such spans. The
writer cannot draw a span that crosses two `<segment>` elements. It records
that span instead of drawing half of it.

## Returned unit identity {#what-a-returned-unit-names}

A returned unit identifies its block by the id the reader assigned: the XLIFF
unit's `id`, the PO entry's `kapi-block` comment, or the block of a `.kpz`
overlay. It records two revisions
([the change contract](../engine/the-change-contract.md)). The first is the revision of
the translation in the project at extraction time (`if-match`, or `absent` if
there was none). The second is the revision of the source the unit was read
from (`basis`). The basis is the source revision stored in the unit itself.
Extract reads each source the same way the change service reads it, so the
units of every target language use the ids the service gives the blocks. A
revision covers an edition's runs, including inline codes, and nothing else.
Segmentation is a stand-off overlay over those runs
([the content model](../foundations/content-model.md)) and does not rewrite them. It
changes neither the block's content hash ([Identity](../foundations/identity.md)) nor
its revision. A block's identity therefore stays stable if you toggle
segmentation between extractions.

The reader-assigned id next to the hash is made unique where it is assigned. A
container qualifies each delegated block by the member it came from (`sf2_tu1`,
the shape upstream Okapi uses for a subfilter). A document that repeats a
`trans-unit/@id` gets one store identity per unit. The block keeps the id as
the document spells it, so the writer can write it back
([the format system](../engine/format-system.md)).

With no segmentation overlay, a block becomes one XLIFF `<segment>` or one PO
entry over its whole content. With an overlay, the writer creates a
`<segment>`/`<ignorable>` (or a PO entry) for each span and gap. Merge maps
each returned target back to its source span through the alignment overlay and
inserts the target runs in place. Segment ids are stored inside the overlay.
The block hash is the join key.

Memory lookup per segment follows the same split. With no overlay, `Lookup`
uses the whole block as the key. With an overlay, extract goes through its
spans and calls `LookupSegment` for sentence-level matches
([Content memory](../context/content-memory.md)).

## Extraction bookkeeping {#extraction-bookkeeping}

Each `kapi extract` run records a manifest of the batch next to the skeletons
of each source in the checkout's state directory. The next extract can then
reuse a file's work when neither the file nor anything else that affects its
output has changed. `--force` skips the reuse. The manifest's location, its
fields and the reuse rule are described in [the bilingual interop note](/contribute/implementation/multilingual/bilingual-interop#extraction-manifest).

The bilingual file stores everything a merge needs from the extraction, so
losing the manifest does no harm. XLIFF 2.x stores file-level
`<note category="kapi">` notes with the batch id, the source path and the
source hash at extract time. It stores the target language in `trgLang`. On
each unit, an `<mda:metadata>` element has an
`<mda:metaGroup category="kapi">` with the `if-match` and `basis` revisions.
PO stores the same data as extracted comments (`#. kapi-batch:`,
`#. kapi-source-file:`, `#. kapi-source-hash:` on the header entry;
`#. kapi-block:`, `#. kapi-if-match:` and `#. kapi-basis:` on each entry) and
the language in the header's `Language` field. An editor can rewrite the header
so that its language is none of the recipe's target languages. In that case
merge uses the extraction that wrote the file, found in the batch's manifest by
the file name extract gave it. If no such extraction exists, merge rejects that
file. A `.kpz` records the revisions by block id in its interchange task. The
batch id identifies the local redaction vault and the memory provenance. The
source path identifies the document the units translate.

Merge writes each translation from the source as stored in the project, so it
needs the same project the extraction came from. This keeps the XLIFF or PO
file small and easy for a third-party tool to handle. It also keeps the memory
update cheap. The project directory is already the unit you move between
machines: `git push` sends it.

## The memory loop {#the-memory-loop}

**On extract**, kapi queries the project's content memory for every segment it
writes:

- an exact match pre-fills `<target>` with `state="translated"`;
- a fuzzy match at or above the recipe's threshold pre-fills with
  `state="fuzzy"` and a match-quality sub-state;
- an **ambiguous** match (several full-score exact matches with different
  targets) is never pre-filled. An unattended merge would publish an arbitrary
  choice. If the segment stays empty, it shows as untranslated and a person
  resolves it.

`--no-memory` turns the pre-fill off.

**On merge**, kapi writes every accepted target segment into the project's
content memory with provenance: origin source `merge`, the batch id as the
reference, the source file path as the key, and the block hash and original
filename as properties. `--no-memory-update` turns the write-back off.

Both halves are on by default because the loop depends on them. Without the
write-back, reuse drops to zero. If the write-back were opt-in, most projects
would have empty memories. kapi never writes to read-only memories imported
into a project, so imported TMX stays reproducible from its source file.

## Conflict policy and stale units {#conflict-policy-and-stale-units}

Merge compiles a returned file into one `set_content` per translated unit, on
the edition of the unit's language. Each operation uses the unit's `if-match`
as its `if_match` and the unit's `basis` as its `basis`. Merge applies the
change set through the change service under `require_basis` and the enforce
gate. The service reads the source and joins its translation from the file set
by the recipe's target template. It applies the operations and writes that file
(`filehome.Options.Materialize`). A translation in a document format is written
from the source's skeleton, so it follows its source's structure. A standalone
translation catalog (a PO catalog next to a PO source) is read and written in
its own language. While it contains every message of its source, it is written
through its own skeleton, so its header and comments stay. Once the source has
gained or lost a message, it is written from the source's skeleton, including
the header. Redacted originals are restored before the units are compiled
([Redaction and clearance](../context/redaction.md)).

If a unit's source changed since the extraction, the service rejects it as
`stale` on `basis`. Merge **reports** the unit. It does not apply it or add it
to the memory. If a unit includes its source text, merge also checks that text,
whatever its `basis`. The unit applies only while the block with its id still
has that source. A unit without a `basis` applies when its source text matches
the current source. For a format with no source text, it applies when the
source file's hash matches the hash recorded in the file. A unit whose block no
longer exists is also stale.

If a unit's translation changed in the project since the extraction, the
service rejects it as `stale` on `if_match`. `defaults.merge.conflict_policy`
then sets the outcome:

- `translator-wins` (default): merge sends the unit again against the current
  revision in the project, and the returned target replaces it.
- `existing-wins`: merge keeps the project's translation and skips the returned
  one.
- `newest-wins`: the returned target replaces it when the returned file is
  newer than the translation's file. Otherwise merge skips it.

Each pass drops the units that are rejected for good and sends the rest again
as one change set, so the units that apply are written atomically. There is no
interactive prompt, so merge stays scriptable in CI. Merge reports every other
rejection for each unit on stderr and counts it as `refused`. Examples are a
returned target that drops an inline code its source protects, and one that
adds a failing finding for a rule that applies to it (`gate_failed`,
[the change contract](../engine/the-change-contract.md)). If no unit of a file applies, the
file fails.

Partial returns are normal. Merge applies the translated units. A unit missing
from the return keeps the content in the translation file. This works as far
as the join can pair the file's blocks with the source's: first by key, then
by an address that does not change with translation, then by position. In a
format whose units have their own key (a JSON key, a PO message), every unit
pairs correctly whatever was inserted. A unit identified by its position in a
section (a Markdown or HTML paragraph) pairs by that position. Once the source
gains or loses a block, the blocks after it in that section pair with their
neighbours' translations. A return for such a file must therefore include
every unit.

## Recipe surface {#recipe-surface}

```yaml
defaults:
  source_language: en
  target_languages: [fr, de, es]
  merge:
    conflict_policy: translator-wins # | existing-wins | newest-wins
  segmentation:
    source: false                    # opt-in overlay on extract
    srx: rules.srx                   # optional SRX ruleset override
  annotations:
    write: [term]                    # narrows what a writer draws inline
```

kapi rejects unknown fields with a clear error and checks enum values against
the allowed set. When a section is absent, its defaults apply.

## Related {#related}

- [The content model](../foundations/content-model.md): runs, overlays, and why segmentation does not change a block's identity
- [Identity](../foundations/identity.md): the content hash that is the merge key
- [The format system](../engine/format-system.md): the XLIFF, PO and skeleton code the carriers use, the marks a writer can draw, and reader-assigned identity
- [Segmentation](segmentation.md): the overlay a segment span comes from
- [Content packages](content-packages.md): the `.kpz` container, its bilingual profile, and the ad-hoc workspace
- [The project model](../context/project-model.md): recipe resolution and the extraction cache
- [Content memory](../context/content-memory.md): lookup, segment lookup, and merge provenance
- [Redaction](../context/redaction.md): what `--redact` keeps out of a file that leaves the machine
- [Agent surfaces](../surfaces/agent-surfaces.md): the monolingual `inspect`/`apply` loop

## Implementation notes {#implementation-notes}

- [Bilingual interop: the extraction manifest](../../implementation/multilingual/bilingual-interop.md): the batch manifest and incremental reuse

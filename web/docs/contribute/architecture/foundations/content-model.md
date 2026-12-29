---
id: content-model
sidebar_position: 2
title: "The content model"
description: "A document is a stream of Part values. A Block's inline content is a flat sequence of Run values. Every interpretation of that content (segmentation, terms, entities, findings) is a stand-off overlay on top of the runs, and the runs themselves are not rewritten."
keywords: [content model, Part, Block, Run, overlay, stand-off annotation, anchor, geometry, timing, provenance, Origin, variant, target, architecture decision, neokapi]
---

import { TypeDiagram } from "@neokapi/docs-shared";

# The content model

## Summary {#summary}

A document is a stream of `Part` values. Each Part has a `PartType`
discriminator and a `Resource`. Modifiable content is a `Block`. A Block's
content is a flat `[]Run` per edition. `Run` is a discriminated union of `Text`,
`Ph`, `PcOpen`, `PcClose`, `Sub`, `Plural`, and `Select`. Each inline-code run
stores its own metadata: native markup, abstract identity, semantic type,
display text, text equivalent, canonical attributes and editing constraints.
Tools can therefore process content by meaning, and writers can replay native
markup exactly.

Interpretations *of* that content (sentence segmentation, terms, entities,
findings, alignment) are **stand-off overlays**. An overlay is a typed set of
spans anchored to runs. It is stored apart from the runs and never rewrites
them. There is no `Segment` type. A segment is a span in a segmentation overlay.

How a Block is **anchored** in its source depends on the medium: a run range in
text, a box on a rendered page, a time span in timed media. Content that was
*recognized*, as opposed to parsed, records the extracting engine and a
confidence. It uses the same `Origin` record as a translation. A block's content
is a set of peer **editions**. Each edition is a full record, keyed by a language
plus an optional tone or channel.

## Context {#context}

The content model must represent documents in a way that is format-independent,
type-safe and extensible. It must also handle recursive embedded content. Go's
composition and interface system leads to discriminated unions and explicit
resource types, in place of deep type hierarchies. The Part stream and the
inline-content model are both discriminated unions. The first is keyed by
`PartType`, the second by which `Run` field is set.

Real workflows also need more than structure:

- stable content identity across extraction cycles;
- extensible metadata;
- display hints that guide rendering without tying the model to a frontend;
- a format-independent inline-code model that works for memory matching,
  model-backed translation and editor rendering.

### The inline-code challenge {#the-inline-code-challenge}

Documents contain inline formatting (bold, links, images, variables,
placeholders) inside the text. Every source format writes these differently:

| Concept | HTML | Markdown | DOCX (OpenXML) | XLIFF 2.0 |
| --- | --- | --- | --- | --- |
| Bold | `<b>` | `**` | `<w:b/>` | `<pc type="fmt" subType="xlf:b">` |
| Link | `<a href="…">` | `[text](url)` | `<w:hyperlink>` | `<pc type="link">` |
| Line break | `<br/>` | two spaces + newline | `<w:br/>` | `<ph type="fmt" subType="xlf:lb"/>` |
| Placeholder | none | none | none | `<ph>` |

Memory matching, translation, verification and term lookup must work the same
whether the bold came from HTML or Markdown. Round-trip fidelity is also
required. `<b class="emphasis">` must come back as exactly that, and not as a
generic bold tag.

### The embedded-content challenge {#the-embedded-content-challenge}

Documents often contain content in a different format: HTML inside JSON values,
HTML in XML CDATA, Markdown in spreadsheet columns. A reader that reads
`"<p>Hello <b>world</b></p>"` only as a flat string misses the inline formatting.
Downstream results are then worse.

## Decision {#decision}

### Part and Resource {#part-and-resource}

One `Part` struct has a `PartType` enum and a `Resource`:

```go
type Part struct {
    Type     PartType
    Resource Resource // Block, Layer, Group, Data, or Media
}

type Resource interface {
    ResourceID() string
}
```

`PartType` values are `PartUnknown` (the zero value), `PartLayerStart`,
`PartLayerEnd`, `PartGroupStart`, `PartGroupEnd`, `PartBlock`, `PartData`,
`PartMedia`, `PartRawDocument`, and `PartCustom`. The constants have explicit
integer values for wire compatibility. Numbers are never renumbered, and retired
numbers stay reserved.

<TypeDiagram
  caption="A document is a stream of Parts. Layers nest. A Block has a flat Run sequence per edition plus stand-off overlays."
  boxes={[
    {
      name: "Layer",
      col: 0,
      role: "io",
      self: "nests, embedded content",
      fields: [
        { name: "Format", type: "string" },
        { name: "ParentID", type: "string" },
      ],
    },
    {
      name: "Block",
      col: 1,
      role: "translate",
      fields: [
        { name: "Editions", type: "map[EditionKey]*Edition" },
        { name: "Native", type: "[]EditionKey" },
        { name: "Overlays", type: "[]Overlay" },
        { name: "Annotations", type: "map[string]Payload" },
      ],
    },
    { name: "Run", col: 2, sub: "Text | Ph | PcOpen | …" },
    { name: "Overlay", col: 2, role: "qa", sub: "typed span set", fields: [{ name: "Spans", type: "[]Span" }] },
  ]}
  edges={[
    { from: 0, to: 1, label: "contains" },
    { from: 1, to: 2, label: "one flat sequence per edition" },
    { from: 1, to: 3, label: "anchored to runs" },
  ]}
/>

Resource types:

- **Layer**: structural grouping (document, section, embedded content),
  delimited by `PartLayerStart` / `PartLayerEnd`.
- **Group**: a nested structural group within a layer, such as a table,
  delimited by `PartGroupStart` / `PartGroupEnd`.
- **Block**: modifiable content. It has one run sequence per edition (the edition
  the document is written in, each translation, each tone or channel) and
  optional stand-off overlays.
- **Data**: non-content structure (skeleton, metadata).
- **Media**: binary content. A `Media` is a binary **reference**. It contains
  inline bytes only for small pipeline-internal assets. Resolution order is `BlobKey`
  (a content-addressed key in a blob store) `>` `URI` (an external reference)
  `>` `Data` (inline, for small pipeline-internal assets only). So a large
  raster or media track never passes through the Part channel or the plugin
  boundary. A single helper at the consuming boundary loads the bytes. The
  content model, path-based plugin IO and model-provider parts all use this same
  binary pattern ([Model and translation providers](../engine/model-providers.md)).
  A `Media` can also mark **the place of a picture** in a document
  (`model.NewPictureMedia`). It then has no bytes and no address of any of the
  three kinds, so nothing loads it by accident. It records which part of the
  file contains the picture, where the picture is, its size and its words, and
  `Media.Picture` reads that back. It is not content that a flow changes or a
  push sends.

`PartResult{Part, Error}` sends content and errors on the same channel. A tool's
author can decide how to handle an error (skip, retry, fail) without a second
channel.

### Block {#block}

```go
type Block struct {
    ID           string
    Name         string
    Key          string                  // durable identity, resolved by reconciliation ([Identity](identity.md))
    Type         string
    MimeType     string
    Translatable bool                    // eligible for modification or extraction
    SourceLocale LocaleID
    Editions     map[EditionKey]*Edition // every edition, as peers
    Native       []EditionKey            // the editions the document's bytes hold
    Overlays     []Overlay               // positional stand-off layers, each on one edition
    Annotations  map[string]Payload      // block-scoped typed metadata, keyed by type
    Identity     *BlockIdentity          // content-addressable hashes
    Properties   map[string]string       // opaque pass-through metadata only
    // …skeleton link, content ref, display hint, whitespace flag
}
```

A Block stores its content as peer **editions**. One is the edition the
document is written in. There is one more for every translation, tone or channel
that a reader or a tool added. Each edition is one run sequence: the whole
content, not segmented. There is no `Segment` container. Most blocks *are* a
single string and its translations, and the model stores exactly that. A
workflow may need sentence boundaries, for example a review surface, exact-match
memory keys, or XLIFF or TMX export. In that case a tool computes them and adds a
segmentation overlay. The overlay is stored apart from the runs. The runs are never
split, so segmentation can always be undone.

`Translatable` is a classification made at parse time. It is not a policy. A
reader marks which Parts are authored content and which are surrounding
structure. Unmarked Blocks stay in the skeleton. Tools that edit, check or
translate do not touch them.

#### Editions and their keys {#editions-and-their-keys}

An edition is a **full record**. It has a status, provenance and the edition it
was derived from. It is keyed by an **edition key**, which has more fields than
a locale:

```go
// Locale is the only required dimension; tone and channel are optional and
// zero-valued by default, so the common case carries no extra ceremony. The
// zero key names the edition the block was read in.
type EditionKey struct {
    Locale  LocaleID
    Tone    string
    Channel string
}

// Edition is one edition's content with its lifecycle, provenance and
// derivation. Candidate translations (memory hits, machine output, model
// proposals) stay as alt-translation annotations.
type Edition struct {
    Runs    []Run
    Status  Status      // its role's ladder; "" (new) is no committed status
    Origin  Origin      // how the content was produced, and what governed it
    Score   float64
    Derived *Derivation // the edition it was made from, and that edition's revision then
}
```

Each edition moves up the status ladder of its role. The authoritative edition
goes from `written` to `established` (`SourceStatus`). A source edit resets it. A
clean source check sets `written`. A person's approval sets `established`. A
derived edition goes from `draft` through `translated` to `established`
(`TargetStatus`).

The edition a block was read in is stored under the zero key, whatever language
`SourceLocale` contains. Every other edition is stored under its canonical key,
so `nb_NO` and `nb-NO` refer to the same edition. `Native` lists the editions
that the document's bytes contain. The first is the edition the block was read
in, under the zero key. After it comes each edition a bilingual reader stores
from the document, such as the target of an XLIFF unit or each language of an
xcstrings entry. An empty list means the document contains only the edition it
was read in.

A reader can store a translation under no language, for example a KBF bundle's
`unlabelled` edition. That translation is kept apart from the editions.
`TargetEdition("")` reads it, and `EachTargetEdition` returns it under the zero
key. Its overlays are kept apart with it, because an overlay with the zero key is
on the edition the block was read in. `TargetSegmentation(locale)` and
`SetTargetSegmentation(locale, spans)` access a translation's segmentation by
the same locale the target accessors use, including the empty locale.

One set of accessors in `core/model` addresses every edition by its key. Code
outside `core/model` reads and writes editions only through these accessors, so
the storage can change inside `core/model` alone. The zero key and the source
language both refer to the edition the block was read in. A same-language
edition with a tone or a channel (`en;channel=short`) is a separate edition.
A derived edition's derivation is current while its source edition still has
the recorded revision. It becomes stale when that edition changes. An edition can
be derived from another only when that other edition is at the translate-after
level or above on the ladder of its role
([the accessors, and how a basis is matched](../../implementation/foundations/content-model-in-go.md#edition-accessors)).

A bare `map[LocaleID][]Run` would mix two things that this design keeps
separate. One is the **committed edition**, with status and provenance. The other
is **candidate proposals**. There can be many of these per edition, each with a
score. Accumulated history across runs and review trails belong to persistence,
outside the content model.

Copying a block can give the copy its own edition set, or can also copy every
edition's runs ([the copy functions](../../implementation/foundations/content-model-in-go.md#copying-a-block)).

`model.EditionRevision(block, k)` identifies an edition's content. Its value is
`r:` followed by 16 hex digits of the SHA-256 of the edition key and its runs as
canonical JSON. Status, origin and the other editions are excluded, so a review
decision does not change the revision. A change made against a read records the
revision it read. The change applies only while the edition still has that
revision.

#### Content-addressable identity {#content-addressable-identity}

```go
type BlockIdentity struct {
    ContentHash string // SHA-256 of the whitespace-trimmed source text
    ContextHash string // SHA-256 of name, type, and identifying properties
}
```

Two buttons labelled “Save” share a content hash. Different names give them
different context hashes. Changing an inline link can leave both hashes intact
and still change the source edition's revision.

A reader can supply a file-local `ID`. Reconciliation assigns `Key` by matching
the two hashes against the previous read. `convergence.BlockKey` falls back to
`Name` until the key is set. [Identity](identity.md) describes how to follow a
block across edits, check a decision against a revision and locate a stored
overlay.

#### Properties {#properties}

`Properties` contains arbitrary key-value metadata. Readers, tools and connectors
add it as blocks move through the pipeline: a source path in an upstream system,
a format hint, a structural coordinate. It is **opaque pass-through metadata
only**. Analysis results that a tool produces (match scores, word counts,
findings) are overlays or annotations, and never properties. The tool IO
contract ([the tool system](../engine/tool-system.md)) declares which ones a tool
reads and writes.

A property has one value. Where a person can see a block's text in the
product (a story, a snapshot, the screens a run of the product showed it
on) is recorded with the block's preview hints. It is review context, and no
governance depends on it.

A property whose key begins with `@` is **advisory**. It is stored on the block
but skipped when hashing. Readers use it for derived locators, such as the line
a block starts on or a byte offset. These record *where to find this*, not *what
this is*. A locator changes whenever anything above it changes. If the context
hash included one, adding a blank line early in the file would mark every later
block as changed.

#### Overlays and annotations {#overlays-and-annotations-two-stand-off-carriers}

There are two kinds of typed stand-off interpretation of a Block. They are kept
in two fields, because they differ in shape and lifecycle.

- **Overlays** are *positional*. They are span sets anchored to runs, pointing
  into the content: segmentation, terms, entities, term candidates, findings,
  source-to-target alignment. Each `Span` has a run `Range` (its position),
  optional string `Props`, and an optional typed payload `Value`.
- **Annotations** are *block-scoped*. They are a keyed map of typed payloads
  that describe the whole block: alt-translations, notes, analysis results,
  format round-trip state, and the block's anchor and role facets. A source
  rewrite does not invalidate them.

Ranges anchor to runs, so a rewrite of an edition moves the spans on that
edition, both the source's and each target's. Every content write goes through
one applier (`change.ApplyBlock`, [the tool system](../engine/tool-system.md)).
It rebases the spans on the edition it rewrites with `model.RemapOverlays`. A
span follows the text it covers:

- an edit inside the span grows or shrinks it;
- an edit that replaces all of its text leaves it over the replacement;
- an edit across its start leaves it over the text the edit kept, and an edit
  across its end leaves it over that text and the new text;
- it is dropped only when the edits delete everything it covered.

A finding is a statement about the exact text under it, so an edit in that text
drops the finding. Every remaining span must resolve in the new runs.

A segmentation layer is the edition's whole segment list, and bilingual writers
read it as a whole. So it is kept or dropped as a whole. The segment that
contains an edit grows or shrinks with it. An edit across a segment boundary
drops the layer. An inline code has no width in the text. So a boundary keeps
its place among the codes beside it, and a code that ended a segment still ends
it.

A transforming tool's edit plan supplies the edits. Without an edit plan, the
applier uses the one region where the old and new text differ. An opaque
whole-block rewrite drops the edition's overlays.

```go
type Overlay struct {
    Type    OverlayType // segmentation | term | entity | qa | alignment | term-candidate | appearance | editor-anchor
    Edition EditionKey  // the edition its spans anchor to; the zero key is the one the block was read in
    Layer   string      // segmentation granularity; LayerPrimary ("") = primary
    Spans   []Span      // each with a run Range, string Props, and a typed Value
}
```

Whether an interpretation is positional is part of its *type* (it is an
`Overlay`). It is not a runtime flag. Annotations are accessed through the
`Anno`/`SetAnno`/`DelAnno`/`AnnoMap` helpers, keyed by type. Overlays are accessed
through `OverlayOf`/`AddOverlaySpan`/`OverlaySpan`/`RemoveOverlay`.

| Interpretation | Carrier | Purpose |
| --- | --- | --- |
| Segmentation | overlay `segmentation` | Sentence or chunk boundaries over runs |
| Terms | overlay `term` | Matched terms with their target forms |
| Term candidates | overlay `term-candidate` | Extraction candidates waiting for a decision |
| Entities | overlay `entity` | Named entities (people, places, dates) |
| Findings | overlay `qa` | Verification findings, each failing or reporting |
| Alignment | overlay `alignment` | Source-span to target-span links |
| Alt-translations | annotation `alt-translation` | Candidate translations with scores |
| Appearance | overlay `appearance` | Words that look different from the rest of their text ([below](#appearance)) |
| Editor anchors | overlay `editor-anchor` | A link into the native editor for the format (a Word content control, a Figma node), set by a connector and not by a tool |

#### Span facts {#span-facts}

Some facts apply to particular words and not to the whole block: a phrase in
another language, a quotation, a legal passage, a product name, a citation, a
code reference. These are **span facts**. They are stored as stand-off overlays,
next to the `NoTranslate` run flag and the term and entity overlays. A
`language` overlay records the BCP 47 tag of the words it covers. A `role`
overlay records their kind (quotation, legal, product name, citation, code).
Like every overlay, they anchor to runs and follow the text through edits.

Readers record them from the inline markup in a format, such as a `lang`
attribute or an inline code span
([which readers record which](../../implementation/foundations/content-model-in-go.md#span-facts-readers-record)).

A translation has them too, on the translation's edition. The translate tool
copies each source span fact it can place into the new translation. Each copied
span records the source range it came from. A span that the translation reworded
outside any code is not copied
([how a span is placed](../../implementation/foundations/content-model-in-go.md#carrying-span-facts-into-a-translation)).

A span fact is never a coordinate. A block is at a point in the context space
([Coordinates and governance](../context/coordinates-and-governance.md#three-levels-point-span-facts-governance)).
The governance bound at that point is resolved once for the whole block. Its rules
can target span kinds: keep a foreign-language quotation as written, keep a legal
passage verbatim, never translate a product name.

A source check does not apply the source language's rules to words in another
language. The terms and voice analyzers skip a finding that lies entirely inside
a span whose primary language differs from the source's
(`profile.InOtherLanguage`). So an English word rule does not apply to a German
quotation, and the analyzer's record counts what it skipped. Those words are
checked against the terms store's terms in their own language instead. The terms
analyzer queries the store in the span's language. It reports a forbidden,
retired or competitor term inside the span, and includes the language in the
finding (`coretools.StoreFindingsIn`). Its canaries include the store's terms in
each span language, so a store with terms only in that language still counts as
checked. Text that ships on its own is its own block, so a span never needs a
point of its own.

A preview shows span facts separately from judgements
([how](../../implementation/foundations/content-model-in-go.md#span-facts-in-a-preview)).

:::note[Not built yet]
Only [some readers](../../implementation/foundations/content-model-in-go.md#span-facts-readers-record)
record span facts. The others leave words in another language, quotations and
code unmarked ([#5323](https://github.com/neokapi/neokapi/issues/5323)).
:::

:::note[Not built yet]
A voice profile adjusts its tone and examples per language, but not its patterns
and style limits. So the words of a span in another language are checked against
that language's terms, and no rule of the voice applies to them
([#5324](https://github.com/neokapi/neokapi/issues/5324)).
:::

Overlay span values and annotation values are both typed payloads. They are
registered with one payload registry (`RegisterPayload` / `NewPayload`). The wire
and store layers use the type name to rebuild the typed value.

Tools read the overlays and annotations that earlier tools produced, and write
their own for later tools. They share the data model and stay loosely coupled.

Two annotations, `structure` and `geometry`, are stored outside the map. Every
accessor returns them exactly as if they were in `Annotations`. There is no
difference for the wire, the stores or any consumer
([why](../../implementation/foundations/content-model-in-go.md#structure-and-geometry-outside-the-map)).

#### Anchoring across media, and source provenance {#anchoring-and-provenance}

Two facts about a Block depend on where its content came from: **where it is in
its source**, and **how its source text was produced**. Both are block-scoped
typed annotations, stored the same way as the analysis results above.

**Anchor.** A Block's position in its source is a coordinate. The coordinate
system depends on the medium:

- **Text** is anchored by **run position**. This is the `Anchor` that every
  overlay, finding and stand-off annotation uses. Run anchoring is the text form
  of one general idea.
- **Rendered media** (an image, a page) is anchored **spatially**: a `geometry`
  annotation with a page and a bounding box.
- **Timed media** (audio, video) is anchored **in time**: a `timing` annotation
  with the time span in milliseconds.

A Block has whichever facets its medium defines, and they combine. Text burned
into a video frame has both a `geometry` box and a `timing` span.

Beside the anchor, a `structure` annotation records the block's logical **role**
and plane, independent of medium. The role vocabulary
(`core/model/structure.go`) is broad and follows document-structure standards:
paragraph, title, heading, caption, table cell, code, formula, picture, list,
footnote, section roles, and the form-field family. Some block names include the
text of their ancestors. For those blocks, the `structure` annotation also stores
`Address`. This is the same structural path, with each such segment replaced by
that ancestor's own identity, so it is the same in every language
([Identity](identity.md#identity-across-languages)). A tool reads only the facet
it needs. A Block with no media facet is plain text anchored by runs.

**The place of a cell and the size of its table are in the `structure`
annotation too.** Cells that are empty or covered by a merged one reach only the
reader. The reader therefore records which table, row and column a text is
in, and counts those cells too. **An empty cell has no block.** The texts around
it record how large the table is, and one layout fills in the empty cells, for
the writers and for every surface. The [implementation
note](../../implementation/foundations/content-model-in-go.md#tables)
lists the fields.

**The number of a list item is there as well**, in the characters that the document
shows before it, such as `3.` or `b)`. Only the reader has the start of the list
and the kind of its numbers, and a surface often shows a part of a list, so nobody
else counts. The number is no part of the text. An item without one has a bullet, or
a number that the reader does not know. The [implementation
note](../../implementation/foundations/content-model-in-go.md#numbers-of-list-items)
describes what each reader records.

The role also marks **non-modifiable content kept for context**. A block is not
always modifiable. A reader may write `Block{Translatable: false}` with a role
such as code or formula. The listing or equation is then visible to model and
retrieval ingestion, and translation skips it. This surfacing is on by default,
and each format can turn it off, as described in
[the format system](../engine/format-system.md).

**Source provenance.** A derived edition records its `Origin`. It contains how
the translation was produced (`human`, `agent`, `memory`, `mt`, `ai`), the
engine, a reference and a timestamp. A Block's **source** has the same `Origin`
when it was *recognized* and not parsed. In that case an OCR or speech engine, or
a model, produced the text. The `Origin` records that engine (`ocr`, `asr`, or
`llm-refined` for a recognition that a multimodal model re-read) and a
**confidence** in `[0,1]`. A block read losslessly from a text format has no
source `Origin`. A block produced by recognition has one. A confidence-gated
refinement step reads it to select what to re-examine
([Multimodal content](../multilingual/multimodal-content.md)). Every edition has
the same `Origin` record. The source's is stored in the block's source-origin
annotation (`SourceOrigin`), which every wire and store includes.

A target's `Origin.Kind` is read through `Block.TargetOriginKind`, which is
empty when the locale has no target or the target has no origin. Content
memory copies that kind onto the entry when an approval promotes the pair, so
how the approved translation was made stays recorded after the block is gone
([Content memory](../context/content-memory.md)).

**Governing context.** `Origin` records *how* a target was produced and *which
context governed it*. The second part is the `Profile` and `ProfileVersion` that
applied, and a `ContextFingerprint`. The fingerprint is a hash of the rendered
voice guidance and the terms, as they were passed to the producer. This part
cannot be reconstructed later. A profile is edited in place, and terms have no
version of their own. So the value is set at production time, or it is lost. The
fingerprint only detects change. It is not a snapshot. It shows whether the
governing inputs have changed since the content was produced, and nothing more.
It is narrower than an engine's config fingerprint. That fingerprint also changes
when the model or prompt changes, so a model swap would look like a governance
change.

Every non-pseudo producer sets it: model, machine translation, and recycled
content memory. It is always computed the same way
(`profile.GovernanceContext`). So targets written under one context share a
fingerprint, whichever engine produced them, and all become stale when the
context changes. A recycled memory hit computes its *own* fingerprint from the
context that governs the collection at fill time. It does not copy the
fingerprint of the matched entry's approval. A fill treats the entry as valid
under the current governance, so the fill must become stale when that governance
changes. Pseudo-translation uses no governing context and sets no fingerprint.
See [Freshness and the composite ref](../context/freshness.md).

#### What a document looks like {#appearance}

A coloured heading, a shaded table cell or a highlighted word shows a reader
what matters in a document. A format reader records this formatting under one
set of names, whatever the file format:

| Name | Values | What it records |
| --- | --- | --- |
| `align` | `center`, `end`, `justify` | Where the text is placed on the line. `end` is the side a line ends at, in the direction of the writing. The start side is `start`, which is the default. |
| `color` | a colour | The colour of the text |
| `background` | a colour | The colour behind the text: a highlight or a shaded paragraph |
| `size` | `x-small`, `small`, `large`, `x-large`, `xx-large` | The size of the text against the body text of the document |
| `cellBackground` | a colour | The colour of the table cell the text is in |

What covers the whole text is the `appearance` annotation of the block. What
covers a part of it is a span of the `appearance` overlay, on the edition the
document was read in. The colours of empty table cells are stored with the size of
their table. The contract has seven parts:

- **It is stored beside the text.** No run, inline code or property contains it. The
  hashes of the block, its key, its memory match and the prompt for a
  translation are the same with or without it. It counts for the
  [record hash](identity.md#the-record-hash-what-a-transfer-compares), so a new
  colour reaches a server and makes no translation outdated.
- **A colour is a value**, `#rrggbb`, with its role in the file's theme where
  the file sets one (`accent1`, `dark2`). The reader works the value out from
  the styles and the theme. An unknown role is dropped, and the value stays.
- **A default is not recorded.** Black text on white, the automatic colour and
  body size are defaults. The theme's colour for links is left out on a link,
  because every link has it.
- **A colour that cannot be read is no colour.** Where the background of a cell
  or a text cannot be read, the reader leaves out the colour of its text too:
  white text whose dark cell is missing would be invisible.
- **Only a value of these names is drawn.** A payload can come from a file, a
  plugin or another machine. `Block.Appearance` and `Block.TextLooks` drop
  everything else, and each surface checks the colour again, so no style of a
  file reaches a page.
- **A surface keeps the text readable.** It draws the colours for a light and a
  dark theme, and moves the colour of a text until its contrast with the
  background behind it is enough. Findings, terms and the selection are drawn
  over the document's colours.
- **A conversion keeps only the side of a table column.** A format keeps the
  colours of its own file as it keeps the rest of the file. A conversion to
  another format includes the side that a table column is aligned to, where that
  format has a way to write it, and leaves out the rest.

A size never changes a role: large text is no heading. Hidden text and tracked
deletions stay hidden, whatever colour they have.
[Authoring Vocabularies](/contribute/vocabularies#appearance) shows which format
reads which name.

### The Run sequence {#the-run-sequence}

Each edition's content is a flat sequence of `Run` values (`Edition.Runs`),
with no embedded marker characters:

```go
type Run struct {
    Text    *TextRun        // plain text chunk
    Ph      *PlaceholderRun // self-closing: variable, icon, <br>, redaction
    PcOpen  *PcOpenRun      // opening half of a paired code
    PcClose *PcCloseRun     // closing half of a paired code
    Sub     *SubRun         // reference to a nested Block (subfilter output)
    Plural  *PluralRun      // ICU plural with per-form Runs
    Select  *SelectRun      // ICU select with per-case Runs
}
```

Exactly one pointer field is set. That field is the run's *kind*. `Run.Kind()`
returns the discriminator, and `Run.RunID()` returns the id for the kinds that
have one. Named constructors (`TextR`, `PhR`, and the others) build each kind, so
callers do not write the union by hand. Text and inline codes are interleaved in
order. There is no parallel side table and there are no marker characters.

A `TextRun` marked `NoTranslate` is text that the reader classified as code and
not prose: the contents of a code span, a `<kbd>`, a `<samp>`. It stays a run, so
positions and round-trip are unaffected. Every translation path leaves it
unchanged ([the format system](../engine/format-system.md)).

### Stand-off overlays {#stand-off-overlays}

The runs are the content. Everything that *interprets* the content is a
stand-off overlay on top of the run sequence, and it does not rewrite the runs.
This includes sentence boundaries, which spans are terms or entities, what a
check flagged, and how a source span aligns to a target span.

The split depends on **origin**. A run records what the source document
contained structurally. An overlay records a conclusion about it. So a conclusion
never becomes a run, however a format writes it. An XLIFF `<mrk type="term">` is
read as a term overlay span, and not as a run kind. A term found by this engine is
written as a `<mrk>` that the writer places around runs without changing them.
Marking is a projection at write time and a reading at parse time. So the same
content round-trips through a format with marks and through a format without
them. What a writer can draw is a declared capability
([the format system](../engine/format-system.md)).

```go
type Span struct {
    ID    string            // overlay-local id (e.g. a segment id "s1")
    Range Anchor            // run-anchored, never a flattened-string offset
    Props map[string]string // type-specific, e.g. the "ignorable" marker
    Value Payload           // typed payload from the payload registry
}
```

`Anchor` is the one type that records a position inside a block. Every producer
records positions with it: overlays, check findings, and the stand-off
annotations in an [overlay sidecar](/reference/serialization/overlays). It
addresses one of four things, selected by `Kind`: the whole block, one run by id,
a half-open range of characters, or one branch of a plural or select run.

```go
type Anchor struct {
    Kind  AnchorKind // block | run | range | form
    Path  RunPath    // the run sequence addressed; empty is the block's own runs
    RunID string     // for kind run
    Start RunPos     // for kind range, half-open [Start, End)
    End   RunPos
    Key   string     // for kind form: a plural form or a select case
}

// RunPos is a character boundary: an index into a run sequence and a rune
// offset into that run's text.
type RunPos struct{ Run, Offset int }
```

Two properties make it robust.

- Positions are **run-relative**. A boundary stays where it was placed when a
  neighbouring run is rewritten. It can also be on either side of a
  placeholder. A flat character offset can do neither.
- Positions have a **path**. A block's content is a tree, so `Path` walks to the
  sequence being addressed. A term inside the `other` form of a plural can be
  addressed exactly, and is not approximated by a position in the flattened text.

Anchoring interpretations to runs, and not building them into structure, gives
four properties:

- **Segmentation is opt-in and dynamic.** Nothing segments by default. A tool
  computes boundaries and writes a `segmentation` overlay. Whole-block content is
  the norm. Document-level translation also needs whole blocks for coherence. The
  engine is pluggable and selected per run; see
  [Segmentation](../multilingual/segmentation.md).
- **Segmentation can always be undone.** Desegmentation is "drop the overlay."
  There is no inverse operation that could go wrong, and no inter-segment
  material that could be lost. The gaps between segment spans are runs that no
  span covers.
- **All interpretations work the same way.** Terms, entities, span facts and
  findings are the same kind of overlay, anchored to runs in the same way. None of
  them has to detect boundaries again at render time.
- **Several layers can exist together.** A primary sentence segmentation
  (`LayerPrimary`, the zero value, the one bilingual formats project to and from)
  can exist beside a token-budgeted chunking layer. Each is its own overlay, and
  `Layer` distinguishes them.

A span with `ignorable` in its `Props` is non-content structural material: an
XLIFF `<ignorable>`, inter-segment whitespace, an ICU plural selector. Tools keep
such a span's target verbatim and do not translate it. The span still covers its
run range, so neighbouring segment positions stay aligned. Native readers and
plugin-backed readers use the same format-independent marker.

### Inline-code run metadata {#inline-code-runs-carry-their-own-metadata}

`PlaceholderRun` and `PcOpenRun` store all inline-code metadata in their own
fields:

```go
type PcOpenRun struct {
    ID          string            // abstract identity; shared with the matching PcClose
    Type        string            // semantic type from the vocabulary ("fmt:bold")
    SubType     string            // format-specific refinement ("html:b", "xlf:b")
    Data        string            // native markup, replayed verbatim by writers
    Equiv       string            // plain-text equivalent ("" for bold, "\n" for <br>)
    Disp        string            // translator-facing label ("[B]")
    Attrs       map[string]string // canonical, format-neutral attributes
    Constraints *RunConstraints   // Deletable, Cloneable, Reorderable
}
```

`PlaceholderRun` has the same shape. It is self-closing, so it has no matching
partner. `PcCloseRun` has fewer fields. It shares `ID` with its opening run and
replays its own `Data`. It has no `Constraints`, because the closing half uses
its opener's behaviour. `SubRun` references a subblock produced by a subfilter.
`PluralRun` and `SelectRun` are structured ICU constructs whose branches are also
`[]Run`.

Three fields also work as **portable cross-format carriers**. With them, a
writer that cannot parse the source markup can still rebuild the construct in
its own format:

- **`Attrs`** contains canonical, format-neutral attributes: `href`, `src`,
  `alt`, `title`. A reader fills them from the source markup. A writer for
  another format writes a Markdown `[text](href "title")` or an HTML
  `<a href title>` from the same values. It does not parse the source format's
  literal `Data`. The set is open. Those four are the canonical keys.
- **`Equiv` and `Disp`** contain a plain-text equivalent and a translator label.
  They can also contain a format-independent rendering of an opaque payload.
  Equations use this. The OpenXML reader keeps the OMML in `Data`, which is
  replayed verbatim for a byte-exact round-trip. It puts portable LaTeX in `Equiv`
  and `Disp`. The Markdown writer renders the formula from these fields
  ([Math and equations](../multilingual/math-and-equations.md)).

`Equiv` and `Disp` are excluded from the parity canonical projection. Filling
them therefore never affects parity with the reference implementation
([Parity with the Okapi Framework](../assurance/parity.md)).

### Semantic types and format-specific refinement {#semantic-types-and-format-specific-refinement}

The `Type` field uses a **vocabulary**. A vocabulary is a registered,
data-defined type system. It maps format-specific markup to format-independent
semantic types, grouped by namespace prefix: `fmt:` for formatting, `link:` for
linking, `media:` for media, `struct:` for structural constructs, `code:` for
non-modifiable inline tokens, `entity:` for named entities. A vocabulary entry
defines what a type means, how it is rendered and labeled, and what a translator
may do with it. The authoritative catalog of types is the
[Vocabularies](/framework/vocabularies) concept page. The file format for
defining new types is in the [Authoring vocabularies](/contribute/vocabularies)
guide.

`SubType` refines a type for one format, with a prefix convention: `xlf:` for
XLIFF 2.0 subtypes, `html:` for element names, `md:` for Markdown constructs,
`docx:` for OpenXML run properties. Custom subtypes use a reverse-domain prefix
(`com.acme:custom-tag`).

### Run ID assignment and pairing {#run-id-assignment-and-pairing}

Readers assign sequential numeric IDs to inline-code runs within each run
sequence. A `PcOpenRun` and the `PcCloseRun` that closes it share the same `ID`.
A `PlaceholderRun` gets its own. IDs start at `"1"`. Pairs nest last-in,
first-out. Runs inside a `Plural` or `Select` branch have their own scope.

From `Click <b>here</b> for <a href="x">info</a>.` a reader produces:

1. the text run `Click `;
2. a `PcOpen{ID:"1", Type:"fmt:bold"}` before `here`, and its matching
   `PcClose{ID:"1"}` after it;
3. the text ` for `;
4. a `PcOpen{ID:"2", Type:"link:hyperlink"}` before `info`, and its
   `PcClose{ID:"2"}` after it;
5. a final `.`.

This gives stable structural keys for memory matching. HTML `<b>Click</b>` and
Markdown `**Click**` both produce `{1}Click{/1}`. So an entry created from HTML
matches a Markdown source at the structural tier.

### Run text projections {#run-text-projections}

A Run sequence is the single source of truth. Every text form that crosses a
boundary is a **projection**, computed from `[]Run` on demand. `core/model`
provides these projections
([the functions and what each is for](../../implementation/foundations/content-model-in-go.md#run-projections)).

For the run sequence `Click `, `PcOpen{ID:"1", Type:"fmt:bold",
Data:"<b class='x'>"}`, `here`, `PcClose{ID:"1", Data:"</b>"}`, ` for info`:

```
FlattenRuns():        Click here for info
RunsStructuralText(): Click {1}here{/1} for info
RenderRunsWithData(): Click <b class='x'>here</b> for info
```

A text projection contains one form of a plural or select run: the `other` form,
or, when there is none, the first form in sorted key order. Every projection
makes the same choice, on every call, so two projections of one block agree on
the text they show.

### Projections at boundaries {#boundaries-structural-inside-textual-at-the-edges}

The inline-code model is **structural-canonical**. `[]Run` is the single source
of truth for a Block's content. Every representation that crosses a boundary is
a projection computed on demand. Boundaries include a translator, a model, a
translation provider, an external editing tool, a runtime and a memory index.

| Projection | Surface | Consumer |
| --- | --- | --- |
| `[]Run` (no projection) | each edition's `Runs`, KBF wire | Pipeline tools, stores, readers and writers |
| `RenderRunsWithData` | native source markup | Format writers; replays `Data` verbatim |
| `RunsStructuralText` | `Click {1}here{/1} for info` | Memory matching, structural tier |
| `RunsGeneralizedText` | structural + entity placeholders | Memory matching, generalized tier |
| `RunsPlaceholderText` | `<x id="1"/>here<x id="/1"/>` | Comparing and matching coded text by the codes' own ids |
| `RunsModelText` | `<x id="b1"/>here<x id="e1"/>` | AI translation prompts: each code gets a plain id (`p` placeholder, `b`/`e` the ends of a pair, `s` sub-flow) that `ModelCodes.ParseRuns` maps back, so no id sent to a model contains a slash or another XML character |
| `RunsEditText` | `Fish & <x id="1"/>chips<x id="/1"/>` | The edit loop: `kapi inspect`, `kapi apply`, MCP `read_blocks` and `apply_edits` |
| `RunsSemanticHTML` | `<a href="…" data-kid="o1">here</a>` | Providers and prompts that expect HTML: each opening tag and placeholder is marked with its code (`o` paired, `p` placeholder), so `ParseRunsSemanticHTML` reads each element back as its code wherever the reply moves it, and reads an unmarked reply by position |
| `flattenRuns` (TypeScript) | `Click {=m1}here{/=m1}` | ICU runtime and the React i18n re-attach |
| `runsToCoded` (TypeScript) | private-use-area marker text + span info | The visual editor's styled chips |

This convention has two results:

1. **There is no single "translator format."** A user in the visual editor sees
   nested chips with semantic formatting. The same Block in an external editing
   tool is exported as XLIFF `<pc>`. The same Block sent to a model is sent as a
   placeholder or semantic-HTML projection. The structural Block is the same in
   every case.
2. **Extensions follow the same rule.** A new reader, extractor or translator
   surface writes `[]Run`, and the existing projections serve every consumer. A
   new text convention is added only when no existing projection is enough.

### Reader and writer contracts {#reader-and-writer-contracts}

**Readers** fill every field on each inline-code run they write:

- `ID`: a sequential ID, shared by a pair;
- `Type` and `SubType`: the vocabulary type plus a format-specific refinement;
- `Data`: the verbatim native markup;
- `Disp`: a short human-readable label;
- `Equiv`: a plain-text equivalent, where one applies;
- `Attrs`: the canonical attributes of the construct;
- `Constraints`: derived from format semantics.

**Writers** rebuild output from `Run.Data`, the native markup. They do not use
the semantic type for this. So round-trip fidelity is a property of the model and
not of each format's implementation: the writer replays exactly what the reader
captured. A writer for a *different* format than the source builds the output
from `Type` plus `Attrs`.

### Layers and embedded content {#layers-and-embedded-content}

Embedded content is modeled as nested Layers. A Layer has its own format
identifier and a `ParentID` that links it to the enclosing layer. When a reader
finds embedded content (an HTML string inside a JSON value), it writes a child
Layer with that format. The child Layer contains the parsed Blocks, nested
between the parent Layer's Parts:

```
PartLayerStart (format="json", id="doc1")
  PartBlock (key: "title", text: "Hello")
  PartLayerStart (format="html", id="sf1", parentID="doc1")
    PartBlock ("Welcome to <b>our site</b>")
  PartLayerEnd (id="sf1")
  PartData (structural JSON)
PartLayerEnd (id="doc1")
```

Each Layer can be processed independently. Layers nest recursively. HTML in JSON
in YAML is three levels deep and needs no special cases.

### Subfilter resolution {#subfilter-resolution}

A small interface coordinates embedding one format in another:

```go
type SubfilterResolver interface {
    ResolveReader(formatName string) (DataFormatReader, error)
    ResolveWriter(formatName string) (DataFormatWriter, error)
}
```

`FormatRegistry` implements it through its `NewReader` and `NewWriter` methods.
The interface separates readers from the registry, prevents circular imports, and
allows test doubles. Readers and writers that support subfiltering implement a
marker interface, `SubfilterAware`. The resolver is injected before `Open` or
`Write` is called. Any registered format (native, plugin, or bridged) can be a
subfilter.

Format configs declare subfilter mappings that bind content locations to a
format:

```yaml
subfilters:
  - pattern: "*.body"
    format: html
  - pattern: "*.description"
    format: markdown
```

Patterns use `filepath.Match` semantics with `.` as the separator. JSON readers
use key-path globs. XML readers use element-path patterns. When a reader matches
a pattern, it writes `PartLayerStart`, passes the content to the resolved
sub-reader, and writes `PartLayerEnd` when the sub-reader finishes. Writers
buffer the parts between matching Layer boundaries, pass them to the sub-writer,
and insert the rendered string into the parent format.

## Consequences {#consequences}

- Type dispatch with `switch part.Type` replaces run-time type inspection, and
  linters check that every case is handled.
- Adding a resource type needs only a new `PartType` constant and a struct that
  implements `Resource`.
- Tools that handle only Blocks pass every other Part type through, using the
  base tool behaviour ([the tool system](../engine/tool-system.md)).
- The Part stream stays a single ordered channel. The base pipeline has no
  fan-out complexity.
- Content-addressable identity allows incremental extraction and deduplication
  across documents.
- Properties, overlays and annotations let tools add metadata without changes to
  the content model.
- The semantic-type abstraction lets memory match across formats. It also gives
  prompts a consistent inline-code representation.
- Writers replay `Run.Data` verbatim, so round-trip fidelity is a property of the
  model and not of each format.
- Layers nest recursively with no special cases. Embedded content is handled by
  the pipeline like any other content.
- The Run union (paired `PcOpen`/`PcClose`, self-closing `Ph`, structured
  `Plural`/`Select`) maps directly onto XLIFF 2.0's `<pc>`/`<ph>` model. XLIFF
  serialization is therefore a mapping and not a lossy conversion.
- Segmentation, terms, entities and findings share one stand-off mechanism
  anchored to runs. Segmentation never changes content, so it is opt-in, can have
  several layers, and can be undone without loss.
- Anchoring is one idea with a facet per medium (run range, geometry, timing).
  Image, audio and video content uses the same Block model as text, and a
  recognized source has the same `Origin` as a translation. Multimodal work adds
  no new positional primitive.
- Bilingual interchange formats with sentence segments are mapped to and from
  segmentation and alignment overlays at the reader and writer boundary. The
  content model does not need a segment structure.
- Editions are full records keyed by language, tone and channel. A block can
  store a same-language channel edition beside its source, and call sites that
  use only a locale need no extra code.

## See also {#see-also}

- [The framework and its modules](framework-and-modules.md)
- [Identity](identity.md): hashes, reconciliation, and the store key
- [The content-model wire schema](wire-schema.md): the canonical serialization of these types
- [The processing engine](../engine/processing-engine.md): how Parts stream
- [The format system](../engine/format-system.md): readers and writers that produce Parts
- [The tool system](../engine/tool-system.md): tools that consume Parts
- [Model and translation providers](../engine/model-providers.md): multimodal messages that include a Block's media anchor
- [Document structure tiers](../engine/document-structure-tiers.md): where roles and geometry come from
- [Bilingual format interop](../multilingual/bilingual-interop.md): segment and alignment projection
- [Segmentation](../multilingual/segmentation.md): the producers of the segmentation overlay
- [Multimodal content](../multilingual/multimodal-content.md): the time facet and recognition confidence
- [Math and equations](../multilingual/math-and-equations.md): `Equiv` and `Disp` as portable math carriers
- [Vocabularies](/framework/vocabularies): the semantic type system

## Implementation notes {#implementation-notes}

- [The content model in core/model](../../implementation/foundations/content-model-in-go.md): edition accessors, span facts in readers and translations, and the run projection functions
- [Content-Model Parity Across Wire Projections](../../implementation/foundations/content-parity.md): the round-trip invariant across every projection

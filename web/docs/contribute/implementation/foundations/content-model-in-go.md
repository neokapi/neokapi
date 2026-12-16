---
sidebar_position: 2
id: content-model-in-go
title: "Note: The content model in core/model"
description: The edition accessors and how a derivation's basis is matched, the block copy functions, which readers record span facts and how a translation carries them, how a preview draws them, why structure and geometry sit outside the annotation map, and the run projection functions.
keywords: [core/model, editions, accessors, derivation, span facts, CarrySpanFacts, run projections, implementation note]
architecture: ../../architecture/foundations/content-model.md
---

# The content model in `core/model`

Implements [the content model](../../architecture/foundations/content-model.md).

## Edition accessors {#edition-accessors}

One set of accessors addresses every edition by its key: `Edition(k)`,
`SetEdition(k, e)`, `SetEditionStatus(k, s)`, `RemoveEdition(k)`,
`EditionKeys()`, `EachEdition`, `NativeEditions()` and `Authoritative(policy)`,
the edition every other one is derived from. With no policy that is the first
native edition, the one the block was read in; a project's policy names the
source language its recipe declares. The zero key and the source language name
the edition the block was read in, and a same-language edition with a tone or a
channel (`en;channel=short`) is an edition of its own. A bilingual file whose
two languages are one (an XLIFF file from en-US to en-US) holds an edition under
the source language. That key then addresses it, and only the zero key addresses
the source. `SetEdition` on the edition a block was read in is an edit, and the
block keeps the source as read (`SourceAsRead`); a status stamp goes through
`SetEditionStatus`, which changes the status alone. `EditionKeys()` lists the
keys in a stable order, and `EachEdition` visits every edition once without
sorting, the one the block was read in first, for loops over many blocks.
`TargetEdition(locale)`, `SetTargetEdition(k, e)` and the locale accessors
(`TargetText`, `SetTargetRuns`, …) address the editions other than the one the
block was read in. There the source language addresses an edition only when the
block holds one of its own, and `EachTargetEdition` visits each under the key it
is filed under.

A derived edition's derivation is read and graded from the content:
`Derivation(k)` and `SetDerivation(k, d)` reach it, and `DerivationStanding(k)`
reads it current while the edition it names still has the revision it records,
stale once that edition moves (`BasisStanding(d)` grades a derivation held
elsewhere, such as the basis of a recorded write). A revision covers the key its
edition is filed under, and readers of one document file its source under
different keys: none, the language the file declares, or a project's source
language. `SourceRevisions(source)` lists the revision of the source under each,
the property `PropReadSourceLocale` keeping a declared language on a block a
project read files under the project's, so a basis any reader took is matched
by content. `BasisStanding` matches a derivation from the source the same way:
where the edition it names is the one the block was read in, or a language the
block holds no edition in, it reads current while any of those revisions is the
basis. `TranslateAfterLevel.AdmitsDerivation(b, from)` is the derivation
gate: an edition is derived from `from` only once `from` is at that level or above on
the ladder of its role.

Code outside `core/model` reads and writes editions through these accessors, so
the storage can change inside `core/model` alone; `make fieldguard` fails on a
use of `Editions` or `Native` anywhere else outside a test.

## Copying a block {#copying-a-block}

`CopyEditionSet()` copies a block with a set of editions of its own, its own
entry for the edition it was read in, and each derived edition shared, so adding
or removing an edition on either block leaves the other's set as it was.
`CopyEditions(copyRuns)` also copies the runs of every edition and the source as
read.

## Span facts readers record {#span-facts-readers-record}

Readers record them from the inline markup a format carries
(`model.SpanFacts` reads them back):

- HTML, and inline HTML in Markdown: an element with `lang=` or `xml:lang=`
  gives a `language` span over its words, and `<q>`, `<cite>` and `<code>`,
  `<kbd>` or `<samp>` give a `role` span.
- Markdown: an inline code span gives a `code` role span.
- XLIFF 2: an `<mrk>` or `<sm>`/`<em>` marker with `xml:lang` or `its:lang`
  gives a `language` span, beside the marker the format keeps for its own
  round trip.
- Word and PowerPoint: a run whose language (`<w:lang w:val>`, the `lang`
  attribute of `<a:rPr>`) has a different primary language from the one the
  document is read as gives a `language` span. Adjacent runs in one language
  give one span. A run in the document's own language, or a regional form of
  it, records nothing, because Word marks nearly every run with a language.
- DocLang: a `<code>` block gives a `code` role span over all of its text.
  DocLang has no inline language or code markup.

## Carrying span facts into a translation {#carrying-span-facts-into-a-translation}

A translation carries them too, on the translation's edition. The translate
tool records each source span fact it can place in the new translation
(`model.Block.CarrySpanFacts`): a span that is the whole inside of a paired
code sits inside the translation's code of the same id, wherever the
translation moved it, and any other span sits where its words appear exactly
once as words of their own. Each carried span names the source range it came from, and a span the
translation reworded outside any code is not carried. An XLIFF 2 target's
markers record their languages the same way its source's do. A check of a
`keep_span` rule reads the carried position: the words inside the matching
code are what the translation kept.

## Span facts in a preview {#span-facts-in-a-preview}

The content tree a preview draws (`editor.BuildContentTree`) carries span facts
as overlays of type `language` and `role`, beside the terms and findings. The
shared preview marks their words with an underline and no fill, so a fact
reads apart from a judgement, and names the language or role on hover.

## Structure and geometry outside the map {#structure-and-geometry-outside-the-map}

Two annotations, `structure` and `geometry`, are held in private Block fields
rather than in the map, while every accessor presents them exactly as if they sat
in `Annotations`, so the wire, the stores, and every consumer see no difference.
They are set on nearly every structured block: a
role on any block a format gives structure to, a position on any block that comes
from a grid or a page. A map entry costs around 285 bytes, so a spreadsheet of a
million cells was paying a quarter of a gigabyte to hold one enum and four small
integers per cell. Nothing else in the vocabulary is common enough to be worth
taking out of the map, and the map stays for all of it.

## Run projections {#run-projections}

```go
// Plain flattening: TextRun content verbatim, placeholders contribute {equiv},
// paired codes contribute their inner content, plural/select take the 'other'
// branch. Use: word count, search, text comparison.
func FlattenRuns(runs []Run) string

// Structural text: inline-code runs become numbered placeholders ({1}, {/1},
// {2/}). Use: memory exact matching at the structural tier.
func RunsStructuralText(runs []Run) string

// Generalized text: entity placeholder runs become typed placeholders
// ({PERSON}), other inline codes numbered. Use: generalized memory matching.
func RunsGeneralizedText(runs []Run) string

// Markup-preserving render: re-emits each run's captured Data verbatim.
// Use: writers splicing opaque markup back into a string.
func RenderRunsWithData(runs []Run) string

// Placeholder and semantic-HTML forms for prompt and provider boundaries.
func RunsPlaceholderText(runs []Run) string
func RunsSemanticHTML(runs []Run, reg *VocabularyRegistry) string

// Edit text: the placeholder form with each character reference (&amp;,
// &rsquo;) written as its character. ParseRunsEditText reads an edit back and
// restores a reference where the edit kept its character.
func RunsEditText(runs []Run) string
```

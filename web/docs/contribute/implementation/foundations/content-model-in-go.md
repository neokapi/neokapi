---
sidebar_position: 2
id: content-model-in-go
title: "The content model in core/model"
description: The edition accessors and how a derivation's basis is matched, the block copy functions, which readers record span facts, how they are copied to a translation and how a preview draws them, why structure and geometry are outside the annotation map, and the run projection functions.
keywords: [core/model, editions, accessors, derivation, span facts, CarrySpanFacts, run projections, implementation note]
architecture: ../../architecture/foundations/content-model.md
---

# The content model in `core/model`

Implements [the content model](../../architecture/foundations/content-model.md).

## Edition accessors {#edition-accessors}

One set of accessors addresses every edition by its key: `Edition(k)`,
`SetEdition(k, e)`, `SetEditionStatus(k, s)`, `RemoveEdition(k)`,
`EditionKeys()`, `EachEdition`, `NativeEditions()` and `Authoritative(policy)`.
`Authoritative(policy)` returns the edition from which every other edition is
derived. With no policy, that is the first native edition, the one the block
was read in. A project's policy sets it to the source language that its `kapi.yaml`
declares.

The zero key and the source language both address the edition the block was
read in. A same-language edition with a tone or a channel (`en;channel=short`)
is a separate edition. A bilingual file whose two languages are the same (an
XLIFF file from en-US to en-US) has an edition under the source language. That
key then addresses that edition, and only the zero key addresses the source.
`SetEdition` on the edition a block was read in is an edit, and the block keeps
the source as read (`SourceAsRead`). A status stamp goes through
`SetEditionStatus`, which changes only the status. `EditionKeys()` lists the
keys in a stable order. `EachEdition` visits every edition once without
sorting, starting with the one the block was read in. Use it for loops over
many blocks. `TargetEdition(locale)`, `SetTargetEdition(k, e)` and the locale
accessors (`TargetText`, `SetTargetRuns`, …) address the editions other than
the one the block was read in. With these accessors, the source language
addresses an edition only when the block has a separate edition in that
language. `EachTargetEdition` visits each edition under the key it is filed
under.

The derivation of a derived edition is read and graded from the content.
`Derivation(k)` and `SetDerivation(k, d)` read and write it.
`DerivationStanding(k)` reports it as current while the edition it refers to
still has the recorded revision, and as stale once that edition changes.
`BasisStanding(d)` grades a derivation stored elsewhere, such as the basis of a
recorded write.

A revision covers the key under which its edition is filed. Different readers
of one document file its source under different keys: no key, the language the
file declares, or a project's source language. `SourceRevisions(source)` lists
the revision of the source under each key. When a project reads a file and files
it under the project's source language, the property `PropReadSourceLocale`
keeps the file's declared language on the block. A basis taken by any reader is
therefore matched by content. `BasisStanding` matches a derivation from the
source the same way. When the edition it refers to is the one the block was
read in, or a language in which the block has no edition, the derivation is
current while any of those revisions is the basis.
`TranslateAfterLevel.AdmitsDerivation(b, from)` is the derivation gate. An
edition is derived from `from` only once `from` is at that level or above on
the ladder of its role.

Code outside `core/model` reads and writes editions through these accessors, so
the storage can change inside `core/model` alone. `make fieldguard` fails on any
use of `Editions` or `Native` elsewhere, except in a test.

## Copying a block {#copying-a-block}

`CopyEditionSet()` copies a block. The copy has its own set of editions and its
own entry for the edition it was read in, and shares each derived edition.
Adding or removing an edition on either block leaves the other block's set
unchanged.
`CopyEditions(copyRuns)` also copies the runs of every edition and the source as
read.

## Span facts recorded by readers {#span-facts-readers-record}

Readers record span facts from a format's inline markup. `model.SpanFacts`
reads them back.

- HTML, and inline HTML in Markdown: an element with `lang=` or `xml:lang=`
  gives a `language` span over its words, and `<q>`, `<cite>` and `<code>`,
  `<kbd>` or `<samp>` give a `role` span.
  A `lang=` value that is not a language tag, such as a template's variable,
  gives nothing.
- KBF bundles of components: an HTML element in the text, such as
  `<code>` or `<span lang="fr">`, gives the same spans as in HTML. A component
  such as `<Code>` gives none.
- Markdown: an inline code span gives a `code` role span.
- AsciiDoc: text in monospace gives a `code` role span.
- WebVTT: a `<lang de>` tag gives a `language` span.
- XML: an inline element with `xml:lang` gives a `language` span. The elements
  of DocBook, DITA and HTML for a quotation, a citation and code, such as
  `<quote>`, `<cite>` and `<codeph>`, give a `role` span. The namespace of the
  element, the document type declaration or the DITA version on the root
  element identifies the vocabulary.
- XLIFF 2: an `<mrk>` or `<sm>`/`<em>` marker with `xml:lang` or `its:lang`
  gives a `language` span, beside the marker the format keeps for its own
  round trip.
- Word and PowerPoint: a run whose language (`<w:lang w:val>`, the `lang`
  attribute of `<a:rPr>`) has a different primary language from the one the
  document is read as gives a `language` span. Adjacent runs in one language
  give one span. A run in the document's own language, or a regional form of
  it, records nothing, because Word marks nearly every run with a language.
- OpenDocument: the language that the style of a paragraph or a `<text:span>`
  sets (`fo:language`, `fo:country`), its own or an inherited one, gives a
  `language` span by the same rule as in Word.
- DocLang and Docling: a code block gives a `code` role span over all of its
  text. These formats have no inline language or code markup.

XLIFF 1.2 and TMX have no markup for the language of a part of a text. Their
`xml:lang` belongs to a whole text. A tagged PDF can have it, and the PDF reader
does not read it.

`core/formats/internal/spanmarkup` has the parts that several readers share: the
reading of an HTML tag, the form of a language tag, and the joining of
neighbouring stretches in one language.

## Copying span facts into a translation {#carrying-span-facts-into-a-translation}

A translation also has span facts, on the translation's edition. The translate
tool records each source span fact that it can place in the new translation
(`model.Block.CarrySpanFacts`). A span that covers the whole inside of a paired
code is placed inside the translation's code with the same id, wherever the
translation moved that code. Any other span is placed where its words appear
exactly once as whole words. Each copied span records the source range it came
from. A span whose words the translation reworded outside any code is not
copied. The markers of an XLIFF 2 target record their languages the same way as
the source's markers. A check of a `keep_span` rule reads the position of the
copied span. The words inside the matching code are the words the translation
kept.

## Span facts in a preview {#span-facts-in-a-preview}

The content tree that a preview draws (`editor.BuildContentTree`) contains span
facts as overlays of type `language` and `role`, beside the terms and findings.
The shared preview marks their words with an underline and no fill, so a fact
looks different from a judgement. It shows the language or role on hover.

## Structure and geometry outside the map {#structure-and-geometry-outside-the-map}

Two annotations, `structure` and `geometry`, are stored in private Block fields
instead of the map. Every accessor returns them exactly as if they were in
`Annotations`, so there is no difference for the wire, the stores or any
consumer. They are set on nearly every structured block: a role on any block
that a format gives structure to, and a position on any block from a grid or a
page. A map entry costs around 285 bytes. In the map, a spreadsheet of a million
cells would use about a quarter of a gigabyte to store one enum and four small
integers per cell. No other annotation in the vocabulary is common enough to
justify moving it out of the map, so the map stores all the others.

## Numbers of list items {#numbers-of-list-items}

An item of a numbered list has its number in `StructureAnnotation.Marker`, with the
characters around it as the document shows them, such as `3.` or `b)`. The value is
empty for an item with a bullet, and for an item whose number the reader does not
know. `Block.SetListMarker` and `Block.ListMarker` write and read it.

A reader records the number on the first block of the item. A second paragraph of the
same item has none. Where a format stores the kind of the numbers and not the numbers
themselves, the reader counts, and `model.ListNumbering` turns the count into the
characters: decimal, or letters or Roman numerals in either case. A reader that does
not know a kind of number leaves the marker empty and does not guess.

In Word, each paragraph of a list counts, also an empty one and a heading, and the
lists of one definition count together. The numbering can come from the style of the
paragraph. A heading with a number is a heading and has no marker.

The number belongs to the layout of the document. It is no part of the text, so it
changes neither the content hash of a block nor its translation. A surface draws it in
place of the bullet. A passage leaves out a marker of more than 40 characters.

| Format | Where the number comes from |
| --- | --- |
| AsciiDoc | The markers, with the `start` attribute and the style of the list, such as `loweralpha` |
| Docling | The marker of an `enumerated` item |
| DocLang | The `<marker>` of the item, or its position in an ordered list |
| HTML | The position in `<ol>`, with `start`, `reversed` and `type`, and `value` on `<li>` |
| Markdown | The first number of the list, and the position of the item |
| Word | The definition of the list in `numbering.xml`, and the paragraphs of the part that have it |

## Tables {#tables}

A text of a table has its place in `StructureAnnotation.Cell`, a `CellPosition`:

| Field | What it contains |
| --- | --- |
| `Table` | The name of the table's first block, the same for each of its cells |
| `Row`, `Column` | The place from the start of the table, counted from one with empty and covered cells |
| `Columns` | How many columns the table has, where the format states it |
| `Rows` | How many rows it has, on the last text of a table that ends in empty rows |
| `Others` | How many other cells of the document show the same text |
| `Repeats` | The name of the block whose text the cell shows, on each of those other cells |
| `Blanks` | The colours of the empty cells before the text, and after it at the end of the table. Neighbours of one colour in a row are one entry. |

A cell with `Repeats` is not translatable, and its own runs are the source text. A
consumer that takes the blocks in order gets the words of every language from
`model.CellTexts` and `Block.Showing`.

`TablesBefore` and `TablesAfter` on the same annotation contain the sizes of
the tables without any text that are beside the block, and the colours of their
cells. `ColSpan` and `RowSpan` are the number of columns and rows a merged cell
covers.

A document can contain any number here, so the code checks these fields before
it uses them. `Block.TablePlace` limits a place to the largest table there is,
and `model.CheckedBlanks` drops what is no colour. `projection.TableCells` and,
in TypeScript, `tableGrid` turn the places into rows and columns. Both follow
`core/projection/testdata/table-layout.json`. A reader fills the fields through
`format.TableSizes`, which also limits how many coloured empty cells a table
records: 1,000, and 20 more for each of its texts. Beyond that the colour is
dropped, and the empty cell stays.

## Appearance {#appearance}

`core/model/appearance.go` defines the names ([the
decision](../../architecture/foundations/content-model.md#appearance)). A reader
collects a `model.Look` for each stretch of text and calls
`Block.MarkAppearance` once with the stretches and what covers the block.
`MarkAppearance` joins neighbours that look the same, moves what all of them
share onto the block, and writes nothing where nothing is left. A block drawn on
a surface is read through `Block.Appearance` and `Block.TextLooks`. Two reads of
one file give the same spans in the same order, so an unchanged file sends
nothing to a server.

**Word.** `core/formats/openxml/wml_appearance.go` resolves the styles in the
order Word does: document defaults, the table style with its conditional parts,
the paragraph style, the character style, then what the run states. A chain of
styles is followed for a limited number of links, and the chain ends at a style
that is already in it. `theme.go` reads the twelve colours of the theme and
works out tints and shades. The size is measured against the document's default
paragraph style over the document defaults. A document that states neither has
the 10 points of the standard. The size of a heading is measured against its own
style, because a heading is large by its role. The part of a table style
for the last row is applied only where the file marks the row with `w:cnfStyle`,
and a document that maps the theme colours to other names (`w:clrSchemeMapping`)
is read without that mapping.

**PowerPoint.** `pptx_appearance.go` in the same package follows a text from its
run to its paragraph, the list style of its shape, the placeholder of the layout,
the placeholder of the master, and the text styles of the master. A text in no
placeholder ends at the default text style of the presentation. The chain has
these links and no others, so nothing in it can refer to itself. A fill of the
theme that refers to another fill is a colour that cannot be read. Each layout,
master and theme is read once for a file, by its part name. The size is measured
against the size that the master gives this kind of text, and 18 points where
nobody states one. The fill of a shape is the background of its texts, unless it
is the page colour of the slide.

These parts of a presentation are not read:

- The background of a slide. White text on a dark slide is therefore recorded
  without its colour.
- A gradient, a picture and a see-through fill. The colour of a text on them is
  left out.
- A table style that the file refers to and does not define. The cells have no
  colour then.
- The factor by which a shape shrinks its text to fit.

**Excel.** `sml_appearance.go` in the same package takes the look of a cell from
the entry of `cellXfs` that the cell refers to: its font, its fill and its
alignment. A colour is a value, a place in the palette or a colour of the theme
with a tint. None of them refers to another style, so a reference cycle is not
possible. The stylesheet and the theme are read once for a file, and each entry
is worked out once. The size is measured against the first font of the workbook,
which is the one of its normal style. `left` and `right` become the start or the
end by the direction of the text: the one set on the cell, or the one of its
first letter.

A shared text looks like the cell where it is, and each other cell of the text has
its own look. A part of a text that has a font of its own is recorded where the
text is. In the other cells the parts are not marked.

These parts of a workbook are not read:

- The colour of a cell without a text. A worksheet can have thousands of them.
- What a conditional format, the style of an Excel table or a number format
  (`[Red]`) adds to a cell.
- A gradient. The colour of a text on it is left out.
- The place a spreadsheet gives a number by itself. A number is recorded at the
  end of its cell only where the cell sets that alignment.

**HTML and EPUB.** `core/formats/html/appearance.go` works out the style of an
element in the order a browser does: what HTML gives the element, its attributes
(`align`, `bgcolor`, `<font color>`), the style sheets of the page, and its own
`style`. A declaration with `!important` wins over the others. Both readers of
HTML use it, and a test compares them. `core/formats/internal/css` reads the few
properties that matter. It supports selectors made of tags, classes and ids,
with descendants and children, and skips every other rule. It follows neither
`@import` nor `var()`, so nothing in a style sheet can refer to itself.

An EPUB gives its chapters to this reader. The chapters share the style sheets of
the book, and each sheet is read once. A page on its own is read without the
style sheets it links to, because the reader has only the file.

Most pages state a colour and a size for all of their text, and a message repeats
them on every cell. The reader therefore goes through the page once and finds the
grey and the size that most of the text has. That grey is not recorded, and a size
is measured against that size. Where at least a quarter of the text has the size
of the page itself, it is measured against that one. The background of the page is
not recorded either, and white on a light page counts as the page. The size of a
heading is measured against its own style. A link keeps its colour only where it
has a background of its own, as a button does.

The style sheets of a page have a budget, and all chapters of a book share one
(`Budget` in `core/formats/internal/css`). It counts the bytes and the selectors
that are read, and the lookups and comparisons that find the rules for an element.
A page or a book that spends it loses colours in the view and nothing else. What
an element states itself still counts, and the text and the file that is written
are the same.

These parts of a page are not read:

- A rule for a state or a place, such as `:hover` or `:nth-child`, and one for a
  narrow screen, paper or a dark theme.
- A gradient, a picture and a see-through background. The colour of a text on them
  is left out.
- A colour or a size that is calculated, such as `var()` and `calc()`.
- The HTML part of a message in an `.eml` file. That format reads the plain text.

**Markdown and AsciiDoc.** Both set the side that the columns of a table are
aligned to: the delimiter row of Markdown, and `cols` with the specifiers before a
cell in AsciiDoc (`core/formats/asciidoc/tablespec.go`). They name the left and
the right. `model.AlignAt` turns a side into the start or the end by the direction
of the first letter of the cell, and records nothing for the side the text starts
at.

A conversion turns this back into a side for the text that is written
(`core/projection/side.go`). A Markdown column gets a side when all its texts are
on it, and AsciiDoc also marks the single cells that differ. HTML gets a
`text-align` on each cell. A heading counts for a Markdown column only where no
text is under it, because a heading is often centred over numbers that are not. A
worksheet is written to Markdown row by row, before its last cell has been read,
so its columns get no side.

These parts are not read:

- The attributes and styles of HTML inside Markdown.
- An AsciiDoc role, such as `[.text-center]` on a paragraph.

**On a page.** `drawLook` in `packages/kapi-format/src/look.ts` turns the names
into a colour for a light page and one for a dark page, for the web and the
phone. It keeps the colour of the document as long as its contrast with the
background is 4.5 to 1, and otherwise makes it lighter or darker. A light, pale
background becomes its dark counterpart in the dark theme. A strong colour, such as
the yellow of a highlighter, stays.

**On a server.** `model.ComputeLayoutHash` covers the place in the table, the
appearance, and whether the block is hidden or on no page. The server records it for each block when a file is pushed, under the
advisory property `@layout`, and compares it with the next push. A server filled by
a kapi that did not record one of these gets each such block once.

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

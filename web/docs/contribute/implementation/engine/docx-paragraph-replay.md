---
sidebar_position: 3
title: Docx paragraph replay
description: "How a WordprocessingML round trip writes an unchanged paragraph back as its original bytes, how an edit is written into those bytes, which original bytes a rendered paragraph keeps, and what the corpus tests and the parity slice measure."
keywords: [docx, WordprocessingML, paragraph replay, byte fidelity, skeleton, OpenXML, parity, neokapi]
architecture: ../../architecture/engine/format-system.md
---

# Docx paragraph replay

Implements [the format system](../../architecture/engine/format-system.md).

An untranslated round trip through `core/formats/openxml` returns 153 of the
185 docx fixtures that upstream Okapi ships byte for byte. For comparison, it
returns 86 of 87 xlsx and 86 of 86 pptx fixtures. This note describes the
mechanism that achieves this for WordprocessingML, the cases it does not
replay, and what the corpus test and the parity slice measure. The store
mechanics it builds on are in
[Skeleton store and streaming](/contribute/implementation/engine/skeleton-store).

The writer projects an extracted paragraph from the model, so a rebuilt
paragraph is re-serialised. The following all come out in the writer's form:
its start-tag attributes, the self-closing forms inside it, the character
references, the whitespace a producer indented it with, the runs the reader
merged, and the run properties the writer rebuilt. Replay keeps the source's
form wherever nothing changed.

## Losses in a rebuilt paragraph {#what-a-rebuilt-paragraph-loses}

These figures were measured over the 185 fixtures without replay. Each
differing paragraph was normalised one step at a time until both sides
matched. The first column counts fixtures in which the mechanism appears. The
second counts paragraphs. The third counts paragraphs where that mechanism alone
causes the whole difference.

| Mechanism | Fixtures | Paragraphs | Sufficient |
| --- | --- | --- | --- |
| `<w:t>` attributes rewritten (`xml:space`) | 154 | 1058 | 39 |
| `<w:p>` start attributes dropped (`w:rsid*`, `w14:paraId`, `w14:textId`) | 153 | 1758 | 0 |
| Self-closing form expanded | 147 | 824 | 4 |
| Skippable-element strip | 121 | 345 | 28 |
| Run boundaries merged | 102 | 488 | 92 |
| Run properties rebuilt from the model | 75 | 481 | 15 |
| Inter-element whitespace collapsed | 51 | 115 | 0 |
| Residual past all of the above | 54 | 132 | 54 |

The self-closing row counts the markup inside a paragraph, not the paragraph
itself. A drawing's `<mc:AlternateContent>` subtree passes through the model
and out through Go's `xml` encoder, so every empty element in the anchor came
back as a start and end pair. The residual row covers four cases: complex
fields whose result runs the writer reconstructs, `<w:lastRenderedPageBreak>`,
`<w:t>` splits that the run merger cannot express, and a `<w:sdtEndPr>` dropped
from a structured document tag.

A fixture comes back whole only when two conditions are met. The first
concerns the writer's skippable-element strip. When it ran over whole parts
after assembly, `word/styles.xml` included, 179 fixtures lost bytes in a part
the reader never touched. The strip applies only to rendered content
(`renderBlock`). A separate pass, `stripWMLRevisionElements`, removes revision
markup from whole parts, because accepting revisions is a decision about the
document. With the strip confined this way, replay is the second condition,
and it is what raises the count.

## The mechanism {#the-mechanism}

### Recording the span {#the-reader-records-the-span}

`rawxml.go` provides three functions for the reader. `d.Offset()` returns where
the last token from the decoder begins. `d.Pin(off)` keeps the source window
open across a subtree. `d.Range(from, to)` returns the bytes between two
offsets. `parseParagraph` pins the `<w:p>` start on entry, keeps the raw start
tag, and takes the paragraph's span at the end element. It therefore has the
exact source bytes: the start-tag attributes, the self-closing forms, the
character-reference forms and the whitespace.

The reader brackets the paragraph's skeleton with marker refs. The ODF writer
uses the same device for part boundaries (`skelPartStartPrefix` in
`reader.go`). No new skeleton entry type is needed, and a writer that does not
recognise the markers takes its ordinary path. `wml_replay.go` defines them:

- `@@SKEL_PARA@@` and `@@SKEL_PARA_BLOCK@@`, each followed by the paragraph's
  span, come before the paragraph's skeleton. The second marks the skeleton as
  the paragraph's frame around one block ref. This lets the writer replay the
  paragraph's unchanged children into a rendered block.
- `@@SKEL_REGION_END@@` closes the region after the paragraph.
  `@@SKEL_REGION_END_SPAN@@` followed by a span closes a region that contains
  several paragraphs. `@@SKEL_REGION_SKIP@@` closes it with no replay.
- `@@SKEL_REGION_START@@` opens a region before a paragraph that the reader
  defers until it finds where a complex field ends. The region then also
  covers the skeleton written between that paragraph and the next, and the
  replayed bytes come out in source order.

Every emission path in `parseParagraph` writes the same markers. So do the two
flushes in `wml.go` for deferred paragraphs. `replayParagraphBegin` and
`replayRegionEnd` keep the state. A paragraph that is dropped, or merged into
its neighbour, makes its region ineligible, because the region's span would
restore it.

The rendered paragraph reopens with the source's start tag. For a self-closing
tag, `wmlParagraphOpenTag` drops the slash, because the writer closes the
element itself. `w:rsidR`, `w14:paraId` and `w14:textId` therefore survive a
translation too.

### Comparing at render time {#the-writer-decides-on-the-render}

The writer uses the same method as `smlSourceContent` for a shared string: it
tests the content about to be emitted. `wmlReplayState` marks the part buffer at
the region's start and renders every block inside as usual. A block is unchanged
when its rendering for the target equals its rendering from the source runs.
`renderBlockFromSource` produces the source rendering with `Writer.fromSource`
set, so `preferredRuns` returns the source, including nested textbox blocks. At
the region's end, if no block differed, the buffer is truncated back to the
mark, and a placeholder takes the place of the span.

The second render happens only for a block whose rendering can differ.
`changedBlocks` lists every block with target runs for the locale. It also
lists, transitively, every block whose payload contains a drawing marker for
such a block. An untranslated round trip therefore renders each block once,
and a translated one renders each translated paragraph twice. A target that
matches the source, codes included, replays. A target with the same text and
no formatting counts as a change.

A tool such as `kapi sed` with no target locale edits a block's source runs in
place. A rendering from an edited source must then be compared separately. The
reader therefore stamps every block it emits with a digest of the source runs
(`source_fingerprint.go`, the `openxml-source-fingerprint` annotation). The
writer replays nothing over a block whose runs differ from the digest. The
docx region writes the edit into the paragraph's bytes
([below](#an-edited-paragraph)), and the SpreadsheetML and DrawingML source
forms are not replayed. A block that reaches the writer without the stamp is
treated as edited. A path that drops annotations therefore loses replay and
never loses an edit.

The spans stay as placeholders (`<!--kapi-replay-N-->`) until the part's
post-passes have run. These include the revision strip and the run fusions in
`postWML`. `restoreWMLReplays` puts the spans back last. No pass rewrites bytes
from the source.

### An edited paragraph {#an-edited-paragraph}

The runs of a paragraph can differ in color, size, language or font, and the
model has no code where one of these changes. A paragraph rendered from edited
runs would lose the difference. An edit of the source is therefore written into
the bytes of the region, and the paragraph is not rendered.

The rule for run properties:

- A character the edit leaves in place keeps the run it is in.
- New text goes into the run of the first character it replaces.
- An insertion goes into the run before it. At the start of a paragraph, or
  behind a code such as a line break, it goes into the run after it.
- An insertion with a code or the end of the paragraph on both sides gets a new
  run, for example behind a bold word that ends the paragraph. The run takes the
  properties of the nearest text with the same codes around it. When there is no
  such text, it takes those of the nearest text without the properties that the
  other codes represent.
- An icon, which is a `<w:sym>` or a private-use character in a symbol font,
  keeps its run, and new text never goes into that run.

`matchEdit` (`wml_edit.go`) pairs the edited text with the text as read by
position: the codes first, then the words between them, and then the characters
at both ends of each stretch that differs. `Block.SourceAsRead` contains the
text as read. For a block that lost it on the way, the writer reads the
original package again.

`patchRegion` (`wml_edit_patch.go`) finds each block's paragraph in the bytes of
the region, and replaces the content of the `<w:t>` elements that changed. A run
that the edit leaves without content goes, and so does a link whose text the edit
removed. A link that contains something else, such as a bookmark, the end of a
comment's range or hidden words, loses only the text. `newRuns`
(`wml_edit_insert.go`) writes the runs that an insertion needs. The copy of a text
box in `<mc:Fallback>` takes the same edit. When the copy contains other text, it
goes, because it would show the text from before the edit.

The writer rejects the edit of a block in four cases, and the document keeps its
bytes:

| Case | Reason |
| --- | --- |
| The edit adds, moves or removes a code: formatting such as bold, or an object such as a line break | `errEditMovesCodes` |
| The edit adds text where it would not show as such: in the instruction of a field, in a page number, in the run of an icon | `errEditHasNoRoom` |
| The text of the block is not in the bytes in exactly one place | `errEditNotPlaced` |
| Another block of the region has a translation, so the region is rendered | `errEditBesideTranslation` |

An edit that addresses more words than it changes is written like one that
addresses only those, because `model.ApplyTextEdits` leaves out the words both
texts start and end with. An edit that writes a word into formatting it did not
have is one of the first case.

### A translated paragraph {#a-translated-paragraph}

A translation has no characters to keep, so the writer renders it. When it has
as many text runs as the source, each one takes the properties of the source run
in its place. Otherwise every text run takes those that all runs share, and a
color, a highlight or a size of single words is lost.

An icon keeps its run in both cases. `translatedIcons` (`wml_icons.go`) cuts the
translation at each private-use character in the source, and gives that piece the
run of the character in the source. A piece of other text takes the properties of
the source run in the place of its own run when there are as many runs. Otherwise
it takes those of the source's piece in its place, when there are as many pieces,
and the shared ones when there are not. A source run that contains nothing but
icons never gives its font to text.

### Unchanged children of a changed paragraph {#a-changed-paragraph-keeps-what-did-not-change}

For a paragraph whose block rendered differently, `replayUnchangedChildren`
walks three lists of the paragraph's direct children: from the source span,
from the source rendering and from the target rendering.
`wmlParagraphChildren` lists the children the reader renders. It skips the
ones it never reads (`<w:pPr>`, proofing marks, permission ranges, Word's
`_GoBack` bookmark).

When the three lists have the same length, and a child has the same name in
all three and rendered the same from source and target, the output uses the
source's bytes for that child. Otherwise it uses the rendered child. A run
that the reader merged with its neighbour, or a revision wrapper that it
unwrapped, breaks the alignment or the name match, so it is rendered. This
keeps a wrapper's bytes out of an accepted document. A translated paragraph
therefore keeps the bytes of its unchanged drawing runs, bookmarks, comment
ranges and field markers, and renders its text.

### Exclusions from replay {#what-is-not-replayed}

**Tracked changes.** `AutomaticallyAcceptRevisions` is set by default. With it
set, the reader's pre-pass drops what a revision deletes, the paragraph parser
unwraps what it inserts, and the writer strips the markers. A replayed span
would restore the revision. While acceptance is on, `paragraphReplayable`
therefore renders any paragraph that contains a revision wrapper, a
paragraph-mark marker, a property-change snapshot or a move-range marker. With
acceptance off, the same paragraph replays. A file that contains any of these is
not edited in place (`Writer.CheckEdit` in `editcheck.go`), because the edit
would accept them all.

**Fields.** A complex field can cross paragraph boundaries. The reader defers
a paragraph while an extractable field is still open at its end
(`partFieldStraddle`). The region stays open while a field is open across a
paragraph's end. The paragraphs that a field crosses are therefore replayed
together or rendered together.
`pullLeadingFldCharEndIntoPrevParagraph` never receives a replayed paragraph
next to a rendered one.

**`xml:space`.** ECMA-376-1 §17.3.3.31 leaves whitespace handling in `<w:t>`
to XML. A consumer may collapse a leading or trailing space when the attribute
is missing. The writer adds the attribute: `declareWMLTextSpace` puts it into the
bytes that the paragraph replays, and the rest of the paragraph stays as it is.
SpreadsheetML renders such a string instead (`smlTextIsSpaceSafe`). XML
whitespace is space, tab, carriage return and line feed. A narrow no-break space
or a line separator at the edge of a `<w:t>` is content, and such a paragraph
replays without the attribute.

**Nested content.** A textbox paragraph inside a drawing, a `<m:nor/>` prose
span inside an equation, and a drawing's alt text are separate blocks. Each is
a ref inside the host paragraph's region, or a marker in the host block's
payload, and is compared like any other block. A translated textbox causes its
host paragraph to render.

**Paragraph content.** `paragraphContent` reads the content of a `<w:p>` for the body
and for a text box. Runs, links, content controls, insertions, moved text and smart tags
contain words to translate, and each can be inside another. A simple field and a formula
go into the block as one code. A deletion is left out, and so is a bookmark or a comment
range inside a control, an insertion or a smart tag. In a text box, the paragraphs can
also be in a table, a content control, a custom XML element or a smart tag
(`holdsTxbxBlocks`).

**Core properties.** `docProps/core.xml` keeps its byte order mark. Go's
decoder reports the mark as character data in the prolog, so
`parseCoreProperties` keeps it away from the decoder and writes it to the
skeleton unchanged. A property that the source wrote empty replays from its
source bytes wherever it appears, including in self-closing form. Upstream
Okapi omits a self-closing property written last inside
`<cp:coreProperties>`. The parity canonicaliser normalises this on both sides.

## The corpus test {#the-corpus-test}

`TestWMLParagraphReplay_CorpusIsByteIdentical` in
`wml_paragraph_replay_test.go` asserts that every docx fixture in
`okapi-testdata` comes back byte for byte on an untranslated round trip. The
exclusions are listed in `docxReplayExclusions`, with a reason for each group.
`TestWMLParagraphReplay_ExclusionsAreStillNeeded` fails for a fixture that no
longer needs its entry.

| Group | Fixtures | Reason |
| --- | ---: | --- |
| Revision acceptance | 30 | A paragraph containing revision markup is rendered, and the accepted document differs from the source by design |
| DrawingML paragraphs in chart parts | 1 | Rebuilt around the text, and an empty `<a:pPr/>` is left out |
| The `xml:space` repair | 1 | `952-1.docx` contains a `<w:t>` with a trailing space and no `xml:space="preserve"` |

`TestEditKeepsFormatting` in `edit_formatting_test.go` edits one word in every
paragraph of every Word, PowerPoint and Excel fixture at once. It compares the run
properties of each character before and after, and allows no difference. Three
fixtures (`Outsample.docx`, `Peeksample.docx` and `Tagsample.docx`) have a run
inside a `<w:t>`, where the schema allows only text, and their edit is rejected.
`TestTextAddedAtTheEnds` adds a word in front of every paragraph of the Word
fixtures and one behind it, and reads the paragraphs again. `noRoomAtAnEnd`
lists the paragraphs where this is rejected, all of them beside a field that
continues in the next paragraph or beside hidden text.
`TestEditOfAnyLengthKeepsFormatting` deletes a word, adds one, replaces two, and
replaces the whole text. `TestTranslationKeepsTheIconsOfEveryFile` in
`wml_icons_test.go` translates every paragraph as one text between two codes,
and compares the font of each icon.

`TestByteFidelity_CorpusUntouchedParts` states the weaker contract for parts
from which the reader extracted nothing. Its exclusions are the same
predicates applied to a part.

## The parity slice {#the-parity-slice}

The openxml chain in okapi-bridge's `parity/roundtrip/coverage_test.go`
compares native output with upstream Okapi's output after canonicalisation.
Replay restores what Okapi's filter drops, so the canonicaliser applies the
same omissions to both sides:

- `OpenXMLEffectiveRPr{StripSkippableElements: true}` drops the skippable
  properties, and the containers they leave empty, before the §17.7 cascade
  runs. A paragraph mark that one side dropped is then not filled with
  effective formatting on the other.
- `XMLCanonical{StripWMLSkippableElements: true}` drops `<w:lang>`,
  `<w:noProof>`, `<w:bidiVisual>`, proofing marks, permission ranges,
  `<w:lastRenderedPageBreak>`, the `_GoBack` bookmark and its end, `<w:bCs>`
  and `<w:iCs>` on a run with no complex-script text, every empty `<w:rPr>`,
  `<w:pPr>` and `<w:sdtEndPr>`, and every run that contains only its
  properties.
- `XMLCanonical{MergeAdjacentWMLRuns: true}` fuses adjacent runs with equal
  properties and the text elements inside them. This matches the shape that
  Okapi's `RunMerger` writes.
- `XMLCanonical{StripEmptyCoreProperties: true}` drops from
  `<cp:coreProperties>` every translatable child that contains no text. The
  property that Okapi's Jericho pending start tag leaves out then matches the
  one that native output replays.

Over the 185 docx fixtures, native output at the canonical tier was 146
without either change, 149 with the strip confined, and 155 with replay. The
bridge stays byte-equal on all 185. The slice has no tier floor for openxml
native, so the tier table in a verbose run is the measurement.

## Cost {#cost}

The table shows the write half of a round trip on the five largest fixtures.
It was measured with `go test -bench` on one machine, without and with replay
(milliseconds per write, median of three runs of five). "Translated" brackets
every text run.

| Fixture | Size | Before, untranslated | Before, translated | After, untranslated | After, translated |
| --- | ---: | ---: | ---: | ---: | ---: |
| `apissue.docx` | 988 KB | 4.2 | 4.3 | 2.5 | 6.4 |
| `large-attribute.docx` | 925 KB | 5.3 | 5.1 | 23.7 | 5.5 |
| `content_category_test.docx` | 706 KB | 1.4 | 1.4 | 1.3 | 1.5 |
| `delTextAmp.docx` | 554 KB | 3.1 | 3.0 | 2.7 | 3.1 |
| `Hangs.docx` | 279 KB | 11.3 | 11.4 | 7.1 | 23.5 |

An untranslated write renders each block once and replays. It is faster with
replay on four of the five fixtures. A translated write adds the second render
and the child alignment for every translated paragraph. This costs 50% more
on `apissue.docx` and twice as much on `Hangs.docx`, whose paragraphs contain
VML shapes that the source render must also expand. Allocation per write does
not change.

`large-attribute.docx` is the exception in the untranslated column. The extra
time is spent in deflate. Its one drawing has a megabyte of
base64 in an `o:gfxdata` attribute, with an `&#xA;` reference every 76
characters. The source form deflates in 21.6 ms, compared with 0.9 ms for the
same attribute with raw newlines. An XML parser normalises a raw newline in an
attribute value to a space (XML 1.0 §3.3.3), so the source form is the one
that keeps the shape.

The skeleton grows by one span per paragraph. That adds roughly the size of
the paragraph-bearing parts again.

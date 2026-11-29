# Source edits to XLIFF 1.2 units with seg-source

Design note for issue #3900. It describes what the XLIFF 1.2 reader and writer
in `core/formats/xliff/` do today with a `<trans-unit>` that carries a
`<seg-source>`, compares three ways to write a source edit to such a unit, and
recommends one.

## What the reader produces

A unit with a `<seg-source>` is read as one block. The block's source runs are
the runs of each `<mrk mtype="seg">`, concatenated in order. A primary
segmentation overlay lays one span per `<mrk>` over those runs, with the span
ID set to the `mid`. Each segment's inline IR is kept under its `mid`, and the
`<source>` body is kept in `xliff:source-body` with `SourceAsRead` and
`ReadWhole`.

Text between two `<mrk>` elements stays in the skeleton and reaches no run. For
the issue's unit, `<source>` holds `First. Second.` and the block's source reads
`First.Second.`. `ReadWhole` is then false: the runs written into the
`<source>` body do not give back the bytes read.

The target is read the same way: its `<mrk mtype="seg">` elements become target
runs with a target overlay keyed by `mid`, and the body is kept in
`xliff:target-body`.

## What a write does today

A probe on current main gives three outcomes for a source edit:

- **Text between segments** (the issue's example). The writer refuses the unit
  by name with "the file holds more for it than the content it was read as"
  (`errReadShort`, from #3919). Nothing is written. The silent writes the issue
  reports no longer happen for this shape.
- **Segments that hold all the text** (`<mrk>First. </mrk><mrk>Second.</mrk>`).
  `ReadWhole` is true, so `<source>` is written from the edited runs.
  `<seg-source>` has no skeleton reference and is written from the bytes read.
  The next read takes the source from `<seg-source>`, so the edit is lost. This
  is the defect that remains.
- **An unedited unit** is written from its original bytes (#3938).

A target edit is written by segment: each target span's runs go into the
`<mrk>` at the same position, and a word edit reads back as given. The probe
showed a second defect. Replacing the target runs with a different count of
runs leaves the overlay on the old run indices, and the writer dropped the last
segment's words without a refusal.

## How Okapi writes it

Okapi reads the unit into one `TextUnit` whose source container holds the
segments and, between them, non-segment `TextPart`s with the inter-segment text.
`XLIFFSkeletonWriter` renders `<source>` from the whole container and
regenerates `<seg-source>` from it in `getSegSourceOutput`, one `<mrk>` per
segment with the text parts between. Both copies agree after any edit, and
nothing is re-segmented on write.

## Options

### (a) Write the edit to both copies

The writer renders `<seg-source>` from its captured IR, putting each source
span's runs into the `<mrk>` with that `mid`, the way `renderBodyWithSegmentsOpts`
already does for a target body. `<source>` is rendered from the whole runs as
today. The writer keeps the `mid`s and never re-segments; a source whose spans
no longer divide it into the file's segments is refused by name, as a target is
(`errSegmentsDiffer`).

For the issue's shape to be writable, the reader must also give the text between
segments as content. The model has the means: an ignorable span
(`model.SpanPropIgnorable`), which `core/formats/xliff2` uses for `<ignorable>`.
The source then reads `First. Second.`, matching `<source>` and Okapi's
container.

Effect on stored content: every segmented unit with text between segments reads
a different source text, so its content key changes and its stored state is
orphaned. Whole-block content memory lookups start matching what `<source>`
says. Sentence-level leverage needs one change: `leverageSegments` in
`core/tools/memoryleverage.go` looks up every span and has no case for an
ignorable one, so a space between segments would miss and stop the unit from
being filled. It has to pass ignorable spans through as they are. Okapi parity improves on the content side,
and unedited bytes stay as read.

### (b) Refuse a source edit to a segmented unit by name

Extend the refusal to every unit read from `<seg-source>`. It closes the silent
loss in a few lines, with no change to read content. It also refuses every
legitimate source edit to such files, which Okapi writes.

### (c) One block per segment

Read each `<mrk>` as its own block. An edit maps to one `<mrk>`, but the writer
must compose `<source>` from several blocks. Block IDs change for every
segmented unit, orphaning stored content, decisions and review state. Content
memory matches segments as whole blocks. It diverges from Okapi's one unit per
`<trans-unit>` and from the model rule that extraction produces blocks and
segmentation is an opt-in overlay within a block.

## Recommendation

Option (a), with mids kept and no re-segmentation in the writer, in two steps.
First, refuse a source edit to any unit read from `<seg-source>` (option (b)),
so no write is silent while the rest lands. Then read inter-segment text as
ignorable spans and write `<seg-source>` from the overlay, which lifts the
refusal for every edit the overlay still describes.

Tests that would prove it, in `core/formats/xliff`:

1. A reader test: the issue's unit reads `First. Second.` with spans `s1`, an
   ignorable span, `s2`, on source and target.
2. A writer test: a word edit in `s1` writes `<source>Opening. Second.</source>`
   and `<mrk mtype="seg" mid="s1">Opening.</mrk>` with the space and attribute
   order as read, reads back as given, and leaves the target bytes unchanged.
3. A refusal test: an edit whose spans no longer divide the source (a segment
   removed, the run count changed with stale spans) is refused by name and
   writes nothing, for source and target.
4. The "around" case in `TestWriter_CodesTheFileCannotHoldAreRefused` moves to
   a written-and-read-back test once the pair around the segments is content.
5. A `<seg-source>` unit in `core/formats/testdata/opsmatrix/xliff.xlf.tmpl`,
   so every operations-matrix cell reaches the shape.
6. The differential run over the Okapi XLIFF test files: every segmented unit
   reads back a source edit.

## Open questions

1. Is changing the read source text of segmented units acceptable, given that
   their content keys change and stored state is orphaned? The standing
   decision to prefer a data reset suggests yes.
2. Should a source edit that changes the number of sentences be refused, or
   should a segmentation tool run before the write to supply new spans?
3. When a source segment changes, should the writer mark the paired target
   segment (its `state`), or leave that to the tool that made the edit?
4. Should the stale-overlay target loss and the `mid="0"` on a new target
   (both noted above and in the issue) be filed as separate issues?

## Decisions

Recorded with the founder on 2026-11-29.

1. **Refuse first, then write both.** A source edit to a segmented unit is refused by name until the writer can write it to `<source>` and `<seg-source>` together, keeping each `mid` and never re-segmenting, as Okapi writes the unit. Segmented units whose source text changes get new content keys; stored content for them is reset rather than migrated.
2. **A change in the number of segments is refused by name.** The writer keeps the segments it read. A person re-segments deliberately.
3. **The paired target segment is marked.** When a source segment changes, the writer sets the paired target segment's `state` to `needs-review-translation`, so a tool reading the file sees that the translation no longer matches its source.

---
sidebar_position: 4
title: Content-Fidelity Surfacing
description: "How a format author exposes non-translatable contextual content (alt-text, code, formulas, comments, metadata) for ingestion while keeping the byte-exact round-trip and Okapi parity. Covers the inverted disableNonTranslatableContent toggle, the getter, setter, ApplyMap and schema entries, the duck-typed parity switch, and the two surfacing channels (non-translatable Block, or Data/NoteAnnotation)."
keywords: [content fidelity, surfacing, non-translatable content, ExtractNonTranslatableContent, SemanticRole, skeleton, parity, format reader, neokapi]
architecture: ../../architecture/engine/format-system.md
---

# Content-Fidelity Surfacing

Implements [the format system](../../architecture/engine/format-system.md).

This is a practical guide for a format author who adds *content-fidelity
surfacing*. Surfacing makes contextual content visible to ingestion and to
LLM and RAG consumers. Machine translation skips this content, and the
round-trip stays byte-exact. The content includes image and shape alt-text,
code blocks, captions, formulas, do-not-translate strings, config-excluded
values, comments and document metadata. For the general port recipe, see
[Implementing Formats](/contribute/implementation/engine/implementing-formats).
For the skeleton mechanics, see
[Skeleton Store and Streaming HTML](/contribute/implementation/engine/skeleton-store).

Surfacing is a richer *default* and adds no new structural type. It uses
existing roles (`RoleCode`, `RoleFormula`, `RoleCaption`, … in
`core/model/structure.go`). A format adds a reader that *uses* these roles to
emit content that would otherwise exist only as skeleton bytes.

## The surfacing toggle: an inverted private field {#the-surfacing-toggle-an-inverted-private-field}

A config that supports surfacing has one boolean whose **zero value means
surfacing is ON**. The field is private and inverted, so `Config{}` has the
rich default without a `Reset()` assignment. This follows the `nonFoo`
convention documented in
[Implementing Formats](/contribute/implementation/engine/implementing-formats)
("`bool` defaults to `false`, so use `nonFoo` naming when you want the default
behavior to be `foo`").

```go
// core/formats/openxml/config.go
type Config struct {
    // … common toggles …

    // disableNonTranslatableContent, when set, keeps non-translatable
    // contextual content in opaque skeleton / verbatim parts instead of
    // surfacing it. Zero value = surfacing ON (the opt-out default).
    disableNonTranslatableContent bool
}
```

The field is named `disableNonTranslatableContent`. A positive
`extract_non_translatable_content bool` would need `Reset()` to set it to
`true`. With the inverted name, surfacing is on by default even for a
`Config{}` literal that never runs `Reset()`. Examples are a reader
constructed in a test, or a caller that changes one field and leaves the rest.
`Reset()` still sets the field explicitly, as documentation:

```go
func (c *Config) Reset() {
    // … other defaults …
    c.disableNonTranslatableContent = false // surfacing ON
}
```

## Getter, setter, ApplyMap and schema {#the-getter--setter--applymap--schema-quartet}

Four coordinated entry points expose the private field. Keep the names and the
public key (`extract_non_translatable_content`, positive sense) byte-identical
across all four. The duck-typed parity hook (below) and the generated reference
both look them up by name.

**Getter and setter** (`core/formats/openxml/config.go`) use the positive
sense and handle the inversion, so no caller ever deals with `disable…`:

```go
func (c *Config) ExtractNonTranslatableContent() bool {
    return !c.disableNonTranslatableContent
}

func (c *Config) SetExtractNonTranslatableContent(v bool) {
    c.disableNonTranslatableContent = !v
}
```

**ApplyMap key** (same file) decodes the positive public key. Project manifests, presets
and the CLI use `extract_non_translatable_content` and never the private field:

```go
case "extract_non_translatable_content":
    c.disableNonTranslatableContent = !toBool(val)
```

**`schema.Prop`** (`core/formats/openxml/schema.go`) publishes the toggle to the
generated `/reference/formats` page and to schema-driven config UIs. It sets
`Default: true` to match the zero value's behavior. The field is also listed in
a `ParameterGroup` (the `"general"` group), so it is rendered:

```go
"extract_non_translatable_content": schema.Prop(coreschema.PropertySchema{
    Type:    "boolean",
    Title:   "Extract non-translatable content",
    Default: true,
    Description: "If true (default), non-translatable contextual content is " +
        "surfaced, image/shape alt-text (descr/title on docPr/cNvPr) as " +
        "content blocks (visible to ingestion/LLM consumers, skipped by " +
        "machine translation), and PowerPoint/Excel comment text as data " +
        "parts, instead of being hidden in opaque skeleton. Disable to keep " +
        "it opaque.",
}),
```

## The duck-typed extension point {#the-duck-typed-extension-point}

`format.DataFormatConfig` has no method for surfacing. Surfacing is an optional
capability, detected by the config's structure. A consumer that needs to force
the toggle type-asserts the anonymous interface. A config without the setter
keeps its own default:

```go
// okapi-bridge parity/spec/runner.go (runNative)
if c := reader.Config(); c != nil {
    if d, ok := c.(interface{ SetExtractNonTranslatableContent(bool) }); ok {
        d.SetExtractNonTranslatableContent(false)
    }
}
```

The parity runner uses this to turn surfacing **off** for the head-to-head
comparison. okapi-bridge has no concept of surfacing, so the native reader must
reproduce the bridge's opaque-skeleton output when it receives the matching
semantic config. This implements the parity contract (*same semantic config →
same results*), and native readers can still use the richer default. A new
surfacing format must expose exactly `SetExtractNonTranslatableContent(bool)`
to take part in parity (see
[Parity Testing](/contribute/architecture/assurance/parity)).

## Channel 1: renderable content as a non-translatable Block {#channel-1-renderable-content-as-a-non-translatable-block}

Some content is *rendered* in the document but must not be translated:
alt-text, code, captions, formulas, do-not-translate strings and
config-excluded values. The reader emits it as a `model.Block` with
`Translatable: false`, tagged with a `SemanticRole`. The skeleton refers to the
block, so it round-trips by ID. The block contains the value. An untranslated
read therefore replays the original bytes, and a translated one inserts the new
text in place. The structure stays intact.

```go
// core/formats/openxml/dml.go (emitDrawingProp): image/shape alt-text
block := model.NewRunsBlock(id, []model.Run{{Text: &model.TextRun{Text: a.Value}}})
block.Type = "property"
block.Translatable = false
block.Properties["partPath"] = partPath
block.Properties["element"] = element
block.SetSemanticRole(model.RoleCaption, 0) // func (b *Block) SetSemanticRole(role string, level int)
emitBlock(block)
return id // caller writes a skeleton Ref to this id
```

The skeleton ref provides the byte-exact guarantee. The writer emits skeleton
text for the literal surrounding markup, and a `SkeletonRef` at the position of
the value:

```go
// core/model/skeleton.go
type SkeletonRef struct {
    ResourceID string // the surfaced block's ID
    Property   string // which property to reference, e.g. "target" / "source"
    Locale     string // target locale for locale-specific references
}
```

Pick the closest existing role from `core/model/structure.go`: `RoleCaption`
for alt-text and object titles, `RoleCode` for code, `RoleFormula` for
equations, and so on. Do not invent a role for a surfacing case. Semantic
export, the editor and ingestion use the role as a stable identifier to
recognize the content, and they do not treat it as MT input. MT skips the
content because `Translatable` is `false`
([Model and translation providers](../../architecture/engine/model-providers.md)).
RAG reads it because it is a part in the stream, outside the skeleton.

Equations are the more complex case of this channel. An *inline* formula
appears as a placeholder run with its portable rendering. A *standalone*
equation appears as a detached `RoleFormula` block. Natural-language prose
inside an equation is written back through a **sub-skeleton**. See
[OMML Math Conversion](/contribute/implementation/multilingual/omml-math) for
formula surfacing and its byte-exact splice.

### Stored values and display values {#a-stored-value-beside-its-display}

A spreadsheet value cell stores a number and displays it through a number
format. A date is stored as a serial day count, a percentage as a fraction, and
a price as a bare decimal. The worksheet reader emits such a cell as a
non-translatable grid anchor. Its text is the stored value, and the reader
records the displayed value beside it:

```go
// core/formats/openxml/sml.go (emitLiteralCellAnchor)
block := &model.Block{
    Type: "cell",
    Properties: map[string]string{
        "partPath":            partPath,
        "cell":                "A2",
        model.PropCellDisplay: "01-01-21", // what the sheet shows
        model.PropCellFormat:  "mm-dd-yy", // the number-format code it shows it through
    },
}
block.SetSourceRuns([]model.Run{{Text: &model.TextRun{Text: "44197"}}})
```

The stored value stays the block's content. The skeleton, the block's identity
and the round-trip therefore use only what is in the file. Every consumer that
renders a table cell reads the display through one function,
`projection.DisplayRuns`. It returns a single text run of the display when the
property is present, and the block's runs otherwise. The Markdown, HTML,
AsciiDoc and DocLang writers, the projection tree behind `kapi inspect` and the
preview, and the preview kit's own worksheet grid all render the date instead
of the serial number. A text cell has no display property. The grid shows its text.

The reader resolves a cell's `s` attribute through the stylesheet's `cellXfs`
to a `numFmtId`. It then resolves that to a custom `numFmt` code or to the
built-in table of ECMA-376 §18.8.30 (`core/formats/openxml/sml_styles.go`). It
also reads the workbook's `date1904` epoch. The renderer (`numfmt.go`,
`numfmt_date.go`) supports General, fixed decimals, thousands grouping and
scaling, percent, scientific notation, fractions, currency and accounting
literals, the date and time pattern letters with the 1900 leap-year quirk,
elapsed time, the text placeholder, conditions, and the
positive;negative;zero;text sections. It renders in invariant en-US. If the
renderer cannot handle a code, or the code cannot show a value, the display
equals the stored value.

### Texts that several cells show {#texts-that-several-cells-show}

A workbook stores its texts in a table of their own (`xl/sharedStrings.xml`), and a
cell refers to a text by its index. The table has no reading order. The reader reads
it first and sends each text as one block at the first cell that shows it and is not
hidden, in the order of the tabs (`core/formats/openxml/sml_shared.go`). A text that
only hidden cells show is sent at the first of those. The block keeps the name of
its entry, `xl/sharedStrings.xml/si[4]`, so its identity, its translations and its
approvals do not depend on the cells. A translation is written to the entry, and the
worksheets keep their bytes. An edit of the text is written into the entry as the
file has it: its attributes, its character references and its white space stay
(`core/formats/openxml/sml_edit_patch.go`). The table is in memory until the sheets have been
read. An entry is kept as its words, and as its source where it contains more than
words, and its block is made when it is sent.

- Each other cell with the same text is a block that nobody translates. It
  refers to the text it repeats (`CellPosition.Repeats`). A hidden one can come
  before that text, so a consumer that reads the blocks one after the other
  waits for the texts of the cells it keeps (`model.CellTexts`).
- A cell in a hidden sheet, row or column is hidden (`VisibilityHidden`).
- A merged range shows its first cell. A value in another cell of the range is
  hidden, and a text there is not sent for that cell.
- Texts that no cell shows come after the sheets, with the names of table columns
  and the properties of the file. Their layer is `metadata`.

The reader goes through each worksheet once before the first text is sent, to count
the cells of each text, the hidden ones apart, and to find the merged ranges. A sheet with merged ranges and
texts is read once more, because the ranges come after the cells.

A file can state any number of ranges and any extent for each. The reader keeps the
ranges and never the cells under them (`sml_merged.go`), up to a limit for the whole
workbook (`maxMerged`). The cells of a range past the limit are read as cells that
are not merged.

A cell that contains its text itself (`t="inlineStr"`) is a text of its own, at
its own address.

### Text in charts, SmartArt and shapes {#drawn-text}

An Office file keeps the text of a chart, of a SmartArt graphic and of the
shapes on a sheet in parts of their own. `drawnParts` in
`core/formats/openxml/chart.go` lists them for a slide, a layout, a master or a
sheet, and the type of the relationship determines how a part is read, whatever
its name is. Their blocks follow the slide, or the sheets and tables, and are
marked as hidden when the slide or the sheet is hidden. `translate_charts`,
`translate_diagrams` and `translate_shapes` turn each kind off, and the parts
are then copied unread.

Two things stay unread:

- The names of series and categories (`<c:strCache>`) repeat cells of the
  workbook inside the chart. A name changed in the chart alone is replaced when
  someone opens the chart's data.
- `<mc:Fallback>` in the drawing of a sheet. It contains a note for older programs,
  or a formula as plain characters.

A package stores the text of a SmartArt graphic twice: in the data part, and in
a finished drawing that Office shows until someone edits the graphic. The reader
takes the text from the data. When a paragraph of it changes,
`updateDiagramDrawing` in `diagram_drawing.go` puts the new words into the
drawing too. A `presOf` connection in the data leads from each point to the shape
that shows it. The words come from the data, and the size and font of each run
from the drawing. A drawing whose shapes do not match the data stays as it is.

## Channel 2: comments and metadata as Data or a note {#channel-2-comments-and-metadata-as-data-or-a-note}

Some context is *about* the content and is not rendered with it: authoring
comments, reviewer notes and developer metadata. It goes through the second
channel and never becomes translatable:

- **`model.Data` (`PartData`)** for standalone informational context whose
  source part is already stored verbatim in the skeleton. The Data part only
  adds information and cannot affect the round-trip. OpenXML uses this for PPTX
  comment bodies (`<p:text>`) through `emitPPTXCommentData` in
  `core/formats/openxml/dml.go`. The comment part is parsed verbatim for the
  skeleton, and the Data part is emitted separately. According to the config
  documentation, XLSX comment text (`<comment><text>`) works the same way.
- **`NoteAnnotation`** when the context is *anchored to a specific block*.
  Attach it with `Block.AddNote` so it stays with that block. PO-style
  translator and extracted comments belong here:

```go
// core/model/annotation.go
type NoteAnnotation struct {
    Text      string `json:"text"`                // note text content
    From      string `json:"from,omitempty"`      // who wrote it ("developer", "translator", …)
    Priority  int    `json:"priority,omitempty"`  // priority level (1 = highest)
    Annotates string `json:"annotates,omitempty"` // "source", "target", "general"
}

// core/model/annotation_access.go
func (b *Block) AddNote(n *NoteAnnotation)
```

Choose Data for document-level or standalone context, and a `NoteAnnotation`
when the context belongs to one block.

## Composed formats: inner reader surfacing {#composing-formats-opt-the-inner-reader-out}

A format that *composes* another reader inherits that reader's surfacing
default. When the inner reader's idea of "non-translatable content" is wrong for
the outer format, the outer config must turn off the inner surfacing
explicitly.

Design Tokens is the standard example. It uses the generic JSON reader. A
token's `$value`, `$type` and `$extensions` are structured machine data, so
surfacing them as content blocks would only add noise. The only translatable
field is `$description`. `applyToJSON` therefore disables the inner reader's
surfacing through the same setter that the parity runner uses:

```go
// core/formats/designtokens/config.go (applyToJSON)
func (c *Config) applyToJSON(jc *jsonfmt.Config) {
    jc.Reset()
    // Design-token values are structured machine data (colours, dimensions,
    // numbers), not contextual prose, do not surface the excluded values as
    // non-translatable content blocks. (The JSON reader's default is to surface
    // them for ingestion.)
    jc.SetExtractNonTranslatableContent(false)
    // … ExtractAllPairs=false + $description-only extraction rule …
}
```

The outer format may still offer its own positive toggle to the user
(`ExtractDescriptions` here) without exposing the inner reader's toggle. The
two settings are independent, and the embedded reader never surfaces content.

## Parity and surfaced parts {#parity-safety-of-the-carriers}

The canonical parity projection (okapi-bridge `parity/normalize.go`,
`CanonicalPart` / `Canonicalize`) compares only part type, identity,
`Translatable`, and rendered source and target text. It *omits*
`SemanticRole` and structure annotations, `Properties`, block annotations
(including notes), and the placeholder `Equiv`/`Disp` fields. Attaching any of
those to an existing part is therefore invisible to parity and needs no special
handling.

Emitting a *new* part **does** affect parity. A surfaced `Translatable:false`
Block adds a `BlockID` row to the canonical stream, and a comment `Data` part
adds a `DataID` row. Both make the stream differ from the bridge. The
duck-typed switch removes that difference. With surfacing off, the extra parts
are not emitted, and the stream matches byte for byte. A surfacing format
therefore *must* implement the setter, and must not emit these parts
unconditionally.

## Checklist for a new surfacing format {#checklist-for-a-new-surfacing-format}

1. Add a private inverted field `disableNonTranslatableContent bool`. Keep its
   zero value (surfacing ON) and set it explicitly in `Reset()` as
   documentation.
2. Add the `ExtractNonTranslatableContent() bool` getter and the
   `SetExtractNonTranslatableContent(bool)` setter. Both handle the inversion.
   The exact setter signature is the parity contract.
3. Decode the positive public key `extract_non_translatable_content` in
   `ApplyMap`.
4. Declare a `schema.Prop` with `Default: true` and place the field in a
   `ParameterGroup` so it appears in `/reference/formats`.
5. Surface rendered context through channel 1: `Block{Translatable:false}` +
   `SetSemanticRole(<closest existing role>, level)` + a `SkeletonRef`, so the
   round-trip is byte-exact. Surface comments and metadata through channel 2
   (`model.Data` or `Block.AddNote(&NoteAnnotation{…})`).
6. If the format composes another reader, call
   `SetExtractNonTranslatableContent(false)` on the inner config when its
   surfacing is wrong for your content (compare Design Tokens → JSON).
7. Add a test that asserts (a) surfaced parts appear by default, and
   (b) `SetExtractNonTranslatableContent(false)` produces the opaque stream
   that is identical to the bridge's.

## Related {#related}

- [The format system](/contribute/architecture/engine/format-system): the parent decision (reader output policy), the reader and writer contracts, and the skeleton store.
- [Content Model](/contribute/architecture/foundations/content-model): `Block`, `Translatable`, and the semantic-role taxonomy that this note uses.
- [Parity Testing](/contribute/architecture/assurance/parity): the *same semantic config → same results* contract that the duck-typed switch implements.
- [Implementing Formats](/contribute/implementation/engine/implementing-formats): the `nonFoo` default convention and the general port recipe.
- [Skeleton store and streaming](/contribute/implementation/engine/skeleton-store): how skeleton refs reconstruct documents byte-exactly.
- [OMML Math Conversion](/contribute/implementation/multilingual/omml-math): formula surfacing (`RoleFormula` blocks, placeholder renderings) and the sub-skeleton write-back for equation prose.

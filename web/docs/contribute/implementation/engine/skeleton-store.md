---
sidebar_position: 2
title: Skeleton store and streaming
description: "The SkeletonStore entry format and API, the wiring functions that every runner shares, the sub-skeleton, the streaming reader and writer protocol, which formats stream and which stay buffered, and the tokenizer-based HTML reader and writer."
keywords: [SkeletonStore, streaming, skeleton, bounded memory, tokenizer, HTML reader, implementation note, neokapi]
architecture: ../../architecture/engine/format-system.md
---

import { StreamDiagram } from "@neokapi/docs-shared";

# Skeleton store and streaming

Implements [the format system](../../architecture/engine/format-system.md).

This note covers the `SkeletonStore` framework type, the functions that connect
it to a run, and the streaming protocol that lets a reader and a writer share
it concurrently.

## SkeletonStore (`core/format/skeleton.go`) {#skeletonstore-coreformatskeletongo}

`SkeletonStore` is an append-only store of typed entries. The reader writes
entries during extraction. The writer reads them during reconstruction. The
pipeline never reads the skeleton. It passes only blocks.

### Entry format {#entry-format}

Each entry is:

```
[type:1 byte] [length:4 bytes big-endian] [data:N bytes]
```

| Type | Constant | Data |
| --- | --- | --- |
| `0` | `SkeletonText` | Non-translatable raw bytes |
| `1` | `SkeletonRef` | Block ID as a UTF-8 string |
| `2` | `SkeletonLang` | Source-locale `lang` / `xml:lang` attribute value (the raw bytes between the quotes), spliced for language retargeting |
| `3` | `SkeletonOriginal` | `EncodeSkeletonPair(rendered, original)`: the text the next ref renders to while unedited, and the source bytes to replay in its place |
| `4` | `SkeletonTrimmed` | `EncodeSkeletonPair(rendered, trimmed)`: the text the previous ref rendered to, and the bytes the reader trimmed after it |
| `5` | `SkeletonInserted` | Bytes the reader adds to the document that are missing from its source |

`Lang` lets a writer retarget the document language. When the stored value is
the same language as the source locale, the writer emits the target locale.
Otherwise it emits the stored value verbatim. The HTML and OpenXML readers emit
this entry. A writer without support for an entry type must treat it as inert.
Emitting nothing would drop the attribute value.

`Inserted` marks bytes that the output needs and the source lacks. For example,
the HTML reader adds a `Content-Type` meta to a head that declares no charset,
and writes it as an `Inserted` entry. A writer emits the bytes exactly as it
emits `Text`, so a writer that ignores the type drops them. The HTML writer and
the shared `BufferedSkeletonWrite` / `StreamSkeletonWrite` walker both write it.

`Original` and `Trimmed` make a no-op round trip byte-identical where
extraction normalized whitespace. An `Original` entry applies to the ref that
immediately follows it. If that block is unedited (its rendering equals the
recorded one), the writer emits the original bytes in place of the normalized
join. It also skips the encoding pass, because the bytes are already in the
document's own form. A `Trimmed` entry applies to the ref just before it. It is
emitted only when that ref rendered as expected. Any other entry between an
`Original` and its ref cancels the pairing. The HTML token reader and the ODF
reader emit these entries. `core/formats/html/writer.go` is the reference
replay.

The store is append-only during writing and sequential during reading. After
`Flush()`, the writer reads entries with `Next()` until `io.EOF`.

### API {#api}

```go
// Backings
func NewSkeletonStore() (*SkeletonStore, error)              // temp file in os.TempDir()
func NewMemorySkeletonStore() *SkeletonStore                  // in-memory buffer
func NewDiscardSkeletonStore() *SkeletonStore                 // keeps nothing; a read finds no entry
func NewStreamingSkeletonStore() *SkeletonStore               // channel-backed, for a concurrent pair
func NewSkeletonStoreAt(path string) (*SkeletonStore, error)  // persisted; left in place on Close
func OpenSkeletonStore(path string) (*SkeletonStore, error)   // read an existing persisted store
func NewSkeletonStoreFromBytes(data []byte) *SkeletonStore    // read mode over bytes

// Writing. Write errors are retained and surfaced by Flush and Bytes.
func (s *SkeletonStore) WriteText(data []byte)                // skips empty data
func (s *SkeletonStore) WriteRef(blockID string)
func (s *SkeletonStore) WriteLang(value string)
func (s *SkeletonStore) WriteOriginal(rendered, original []byte)
func (s *SkeletonStore) WriteTrimmed(rendered, trimmed []byte)
func (s *SkeletonStore) WriteInserted(data []byte)            // skips empty data
func (s *SkeletonStore) Flush() error
func (s *SkeletonStore) CloseWrite()                          // streaming: no more entries
func (s *SkeletonStore) Bytes() ([]byte, error)

// Reading
func (s *SkeletonStore) Next() (SkeletonEntry, error)         // io.EOF at end; blocks on a streaming store
func (s *SkeletonStore) IsStreaming() bool
func (s *SkeletonStore) OriginFormat() string                 // the format that wrote it
func (s *SkeletonStore) Close() error                         // removes a temp file
```

### Interfaces {#interfaces}

```go
// Implemented by readers that write skeleton data during extraction.
type SkeletonStoreEmitter interface {
    SetSkeletonStore(store *SkeletonStore)
}

// Implemented by writers that read skeleton data during reconstruction.
type SkeletonStoreConsumer interface {
    SetSkeletonStore(store *SkeletonStore)
}
```

### The wiring seam {#the-wiring-seam}

The store must be connected before `reader.Read()` is called, because the
reader writes entries as it reads. The writer is therefore created before
reading. Every runner connects the store through the same functions:

- `format.SkeletonPairEligible(reader, writer)` reports whether a pair has a
  skeleton path at all. This requires that the reader emits, the writer
  consumes, and both are the same format. A skeleton is useless to a writer of
  another format, and `format.WireSkeleton` never connects one.
- `format.NewWiredSkeleton(reader, writer)` creates the temp-file store and
  connects both ends. It returns `(nil, nil)` when the pair has no skeleton
  path. The writer then reconstructs from the content model, which is the
  documented lower-fidelity path. It returns `(nil, err)` when a store is
  needed and cannot be created. Never ignore that error. Ignoring it turns a
  byte-exact same-format pass into a re-serialization from the content model,
  and the command still reports success.
- `format.NewWiredStreamingSkeleton(reader, writer)` is the channel-backed
  version for a caller that runs the concurrent protocol below. It cannot fail,
  so it returns nil only for a pair with no skeleton path.
- `format.NewWiredReadSkeleton(reader, writer)` is for a pass that reads a
  document and writes nothing, such as the file home's reads. Some readers
  model a document differently when a store is connected. For example, the
  HTML reader numbers attribute blocks after their paragraph. A read therefore
  connects a store wherever a write would. The store keeps nothing
  (`NewDiscardSkeletonStore`), so the read creates no file.

The file runner (`core/flow/filerunner.go`) selects the store for each run with
two predicates. `streamingFeed(reader, preReadContent)` is true when the reader
declares `StreamingReader` and the source was not pre-read.
`wireSkeleton(reader, writer, streaming)` then picks
`NewWiredStreamingSkeleton` when the writer also declares `StreamingWriter`,
and `NewWiredSkeleton` otherwise.

The file home's pass (`core/change/filehome/pass.go`) commits change sets and
makes the same choice: `NewWiredReadSkeleton` for a read,
`NewWiredStreamingSkeleton` when both ends stream and the document was not
pre-read, and `NewWiredSkeleton` otherwise. The other call sites
(`host/toolrun.go`, the same-format conversion in `host/toolbox_conv.go`,
`host/venue/source`) call `NewWiredSkeleton` directly and fail the file on
error.

The runner closes the store explicitly on each error path and at completion. It
does not use a single `defer`, because the writer lives beyond the function
through the staged output that the file home commits
(`filehome.Home.Produce`).

## Locating blocks in the source (`core/format/extent.go`) {#locating-blocks-in-the-source-coreformatextentgo}

A diff refers to lines, and a check reads blocks. `format.LocateSkeleton`
connects the two. It returns a `format.Alignment`. The alignment contains a
`format.Extent` for each block that the skeleton places exactly: the half-open
byte span of the block's content, and the 1-based, inclusive line range of that
span. It contains a `format.Confined` for each block that it can only bound.

The content model has no field for a block's source position. The skeleton
already contains every byte that is not content, in document order. The bytes
that a ref replaces are therefore the gap between the text on either side of
it. Alignment matches that text against the source:

- `SkeletonText` and `SkeletonLang` bytes must occur in the source, in order.
- A `SkeletonOriginal` entry gives the next ref's source bytes directly.
- `SkeletonTrimmed` bytes belong to no block.
- `SkeletonInserted` bytes are missing from the source, so alignment skips
  them.

Some skeletons contain bytes that do not occur in the source, such as a
container format's skeleton of an inner part. For these, alignment returns an
error that wraps `format.ErrExtentsUnavailable`. Otherwise alignment runs
twice: once with each text at its earliest possible position, and once at its
latest. Every alignment that rebuilds the source puts each text between those
two positions. A text therefore has exactly one place when the two passes
agree on it.

Each block is assessed by the texts on its two sides. When both are fixed and
no other ref shares the gap between them, the block gets an extent. In two
cases more than one span rebuilds the source: when either text could be in
more than one place, or when two refs have no text between them to divide
their span. Alignment never picks one of those spans. The block gets a
`format.Confined` instead. Its `Region` runs from the earliest byte where the
block can start to the latest byte where it can end, and covers every line
that any of its spans covers. It also records why the span is open. One open
span does not affect the exact placement of every other block in the file.
`format.AlignSkeleton` is the strict form. It returns an error for a skeleton
in which any block is confined.

A caller that needs a position for every block must also check that each
translatable block received an extent. Bilingual readers write refs that
identify segments, and not block IDs, so their blocks stay unlocated even where
the text aligns.

`TestSkeletonExtents_InCoreFormats` (`core/formats/extent_alignment_test.go`)
aligns every in-core format's spec examples and testdata. For each input that
aligns, it rebuilds the source from the skeleton and the extents, and asserts
that the bytes match. Its log lists which formats align and why the others do
not. `TestLocateSkeleton_AgreesWithEveryAlignment`
(`core/format/extent_test.go`) uses brute force to list every assignment of
spans that rebuilds generated sources. It checks each extent against all of
them, each region against all of them, and each confined block against at
least two different spans.

`core/diffscope` supplies the lines. `diffscope.Parse` reads a unified diff
into the post-image lines that each file's change touched. `diffscope.Touched`
returns the extents that those lines overlap, each one whole. A deletion
leaves no line, so it is placed on the lines on either side of the removed
lines. Deleting a line inside a block therefore touches that block.
`diffscope.Bordered` lists the blocks that a deletion only borders.
`diffscope.Settle` drops each of these whose bytes are unchanged in the
pre-image, on the lines where they were. `File.PreImage` rebuilds that
pre-image from the post-image and the hunks, and `File.PreLine` maps a line
between the two.

In `kapi check`, `host/check_diff.go` reads a changed file's blocks through
`locatorFor`. It returns a `blockLocator` for the file, or nil when no reader
handles the file. The format-reader locator aligns the skeleton. Another
provider of blocks and extents can plug in by returning its own locator there.
The same locator reads the rebuilt pre-image when a deletion borders a block.
If a change's lines reach a confined block's region, the file is reported as
`did_not_run`, and the reason includes the block and its lines. The touched
blocks with exact positions are still checked.

## Sub-skeleton: translatable spans inside an opaque payload {#sub-skeleton-translatable-spans-inside-an-opaque-payload}

Some extractable content is embedded *inside* a payload that the reader
otherwise captures as opaque bytes and replays verbatim. An example is the
natural-language prose (`<m:nor/>` runs such as "where", "otherwise", units)
inside a Word equation's OMML. The equation is captured as one opaque sentinel
run for a byte-exact DOCX round trip
([Math and equations](/contribute/architecture/multilingual/math-and-equations)).
A flat `Text` / `Ref` skeleton cannot reach inside that blob.

The **sub-skeleton** applies the same `Text` / `Ref` mechanism recursively to
the opaque bytes. The reader does not emit the whole payload as one `Text`
entry. It emits the verbatim byte segments *between* the translatable spans as
`Text`, and a `Ref` to a translatable block for each span. No new entry type is
needed. These are ordinary `WriteText` / `WriteRef` calls whose `Text` is a
slice of an opaque blob instead of top-level structure.

For OMML (`core/formats/openxml/omml_math.go`, `writeOMathSubSkeleton`):

1. `xmath.NorSpans(raw)` (`core/math/nor.go`) returns each prose span's text
   plus its **byte offset range** into the raw OMML (captured via
   `xml.Decoder.InputOffset`).
2. The writer checks that the offsets are monotonic and in range. If they are
   not, or there are no spans, it writes the payload verbatim. A pure-math
   equation is therefore unaffected.
3. Otherwise it walks the spans. For each span it emits
   `skelText(raw[cursor:span.Start])` (verbatim OMML), then
   `skelRef(blockID)` for a translatable `omml-nor` block, and moves `cursor`
   past the span.

On write, the openxml `renderBlock` renders an `omml-nor` block as **bare
element-content text** (`xmlEscape`, matching `captureRawElement`'s CharData
escaping), so it goes directly inside `<m:t>…</m:t>`. An untranslated span
therefore reproduces the original bytes exactly. A translated span inserts the
translation in place, and the surrounding math is replayed byte for byte. The
cross-format writers (markdown, doclang) **skip** `omml-nor` blocks, because
the prose is already inside the formula's LaTeX form. The spans are translated
for the DOCX round trip and are not duplicated on export.

## Streaming {#streaming}

### The protocol {#the-protocol}

The executor reads directly from a reader that declares
`format.StreamingReader`, without first collecting its output into a slice.
The reader therefore runs concurrently with the writer. A writer that declares
`format.StreamingWriter` reads the channel-backed store interleaved with the
Part stream. It takes entries as the reader appends them, and takes each
`SkeletonRef`'s block from the stream when it needs it
(`format.StreamSkeletonWrite`). It does not keep the whole block map until a
flush. A streaming reader emits refs and their blocks in the same order, so
the window of pending blocks stays small.

The reader's feeder calls `CloseWrite` when the stream ends. Until then, a
writer that calls `Next()` on a streaming store blocks. For this reason the
streaming store is connected only when both ends stream and the feed is
concurrent (`streamingFeed`). With a buffered feed it would deadlock. The
output is byte-identical to the buffered path: the same entries in the same
order, read interleaved instead of after a flush. A writer detects the
streaming path by checking `SkeletonStore.IsStreaming()` in `Write`.

The markers are bare methods (`StreamingReader()` / `StreamingWriter()`),
probed with `IsStreamingReader` / `IsStreamingWriter`. Only an in-process
reader may declare them. A daemon-backed plugin reader never declares them,
because the plugin protocol reads fully before it writes.

### Which formats stream {#which-formats-stream}

A format streams when both its reader and its writer declare the markers. The
generated [Format Reference](/formats) is the authoritative list. The
substrates are:

| Substrate | Formats | How the reader bounds memory |
| --- | --- | --- |
| Line and record readers | `properties`, `srt`, `messageformat` | one record at a time from a `bufio` window; `messageformat` parses one message per line and surfaces a syntax error on the Read channel rather than from `Open`, which the file runner and the subfilter driver both propagate |
| JSON token stream | `json`, and `i18next` over it | `core/formats/json/streamscanner.go` tokenizes from an `io.Reader` behind the `tokenStream` seam (`tokenstream.go`), so the forward, ancestor-only walk (`walkTokenValue`) is unchanged and never materializes the token slice. `readContentStreaming` is taken for a same-format skeleton round trip with validation off; validation mode needs the buffer for its snippet windows and the cross-format path stores `json.original` |
| JSON-substrate catalogs | `arb`, `designtokens`, `xcstrings` | a bounded `streamScanner` / `json.Decoder` twin emits the identical token sequence. Each runs a two-pass over a re-openable file (pass 1 a bounded metadata pre-scan, pass 2 the stream). `xcstrings` scans the bytes itself and has one entry in memory at a time, with every language of it, and the skeleton has a ref for the value of each language. A non-file input falls back to the buffered walk |
| `encoding/xml` | `xml`, `tmx`, `ts` | a `CaptureReader` (`core/format/capturereader.go`) resolves `InputOffset()` ranges to raw bytes over a sliding window, and skeleton is flushed at record boundaries. `xml` runs a two-pass read: global `<its:rules>` are extracted from a re-opened copy first (`its.ExtractRulesReader`), then the extraction streams, since the ITS resolver is ancestor-only. `tmx` additionally requires UTF-8 input, because its UTF-16 transcode is whole-document |
| Custom tokenizers | `resx`, `androidxml` | a streaming variant of the format's own tokenizer buffers one entry subtree at a time and retains the `.original` layer property only when no skeleton store is wired |

The writers in the `encoding/xml` and custom-tokenizer groups also stream.
They use the shared `StreamSkeletonWrite` helper, or a small rolling window for
composite refs. Each streaming format is a separate byte-exact conversion. Its
skeleton suite validates it through the streaming path, and a bounded-memory
test runs it over a document fed through an `io.Pipe`. Each streaming writer's
`SkeletonRef` rendering is in a shared helper, so the buffered and streaming
skeleton paths are byte-identical.

### What stays buffered, and why {#what-stays-buffered-and-why}

- **HTML.** Leaf-or-container classification (`forwardScanForBlockChildren`)
  needs to look ahead to the parent's end tag, which can be any distance away.
  The streaming tokenizer's buffered window is a few kilobytes. Streaming would
  classify large leaf blocks as containers and break byte-exactness, so HTML
  uses the buffered reader.
- **YAML and Markdown / MDX.** `yaml.v3` and `goldmark` build a whole AST, and
  byte mapping needs the full parse.
- **applestrings.** The reader transcodes UTF-16 to UTF-8 and detects the BOM
  over the whole document before parsing.
- **Packaged formats** (OpenXML, ODF, EPUB, IDML, ICML) stream at the level of
  archive entries
  ([Flows and I/O binding](/contribute/architecture/engine/flows-and-io-binding)).
  They do not stream within an entry.
- **Validation mode and malformed-input byte offsets** need the buffer for
  every format, and are limited to the buffered path.

The `core/safeio` input cap and bounded concurrency protect the buffered
formats.

## HTML tokenizer reader (`core/formats/html/tokenreader.go`) {#html-tokenizer-reader-coreformatshtmltokenreadergo}

This is a single-pass reader built on Go's `html.Tokenizer` (from
`golang.org/x/net/html`). It uses no `html.Parse()`, no DOM tree and no
pre-scan pass. It writes skeleton entries as it processes tokens.

### Element classification {#element-classification}

When the tokenizer enters a block-level element, it must determine whether the
element is a **container** (it has block-level children) or a **leaf block**
(it contains only inline content). The reader does not pre-scan the whole
document. It **scans forward** from the current position through the element's
buffered content:

- If any direct child is a block-level start tag, the element is a
  **container**. This is mixed content mode: the element's start and end tags
  go to the skeleton, and the children are processed recursively.
- If the scan reaches the end of the element without finding block children, the
  element is a **leaf block**. Its content is extracted as a translatable block
  with inline spans.

The forward scan skips inline element subtrees and checks only direct children.
After classification, the scanner's buffered tokens are replayed for processing.

### End tags that are left out {#end-tags-that-are-left-out}

HTML lets a page leave out many end tags. `<li>` ends the item before it, and
`</ul>` ends the item that is open in it. The tokenizer reports only the tags in
the page, so the reader keeps a list of the elements that are open
(`openElements`, `core/formats/html/implied.go`) and applies the rules of the HTML
standard to it:

- `endedByStart` returns which open element a start tag ends, such as a cell,
  its row or a paragraph.
- `endedByEnd` returns which open element an end tag ends, together with
  everything that is open in it.

The forward scan, the reader of a leaf block, the structural names and the
colours of a page (`appearance.go`) all call the same two functions. A page
without its optional end tags therefore has the same blocks under the same names
as the page with them.

A tag that ends a leaf block from outside is read inside of the leaf. The leaf
hands it back (`deferredStart`, `deferredEnd`), and the main loop takes it where
the leaf was. No end tag is added to the skeleton, so an edited page has only the
end tags that its author wrote. A tag is looked up in the innermost 512 open
elements at most.

One case differs from the DOM. In `<li><a><h3>One</h3></a>`, where a block is in
an inline element, the heading is a block of its own named `ul/h3`, as if the
item had ended before it.

### Token processing {#token-processing}

| Token type | Action |
| --- | --- |
| Non-translatable element start (`<script>`, `<style>`) | Write raw bytes to skeleton, consume until close tag |
| Block-level element start (container) | Write start tag to skeleton, process children recursively |
| Block-level element start (leaf) | Extract translatable attributes as skeleton refs, buffer content, build a `[]Run` for the block |
| Inline element start/end | Part of leaf block content; becomes a paired-code run (`PcOpen` / `PcClose`) |
| Text token | Part of leaf block content; appended as a `TextRun` |
| Comment | Written to skeleton (non-translatable) |
| Doctype | Written to skeleton |

### Translatable attributes {#translatable-attributes}

For elements with translatable attributes (`title`, `alt`, `content` on meta
tags), the reader splits the raw tag bytes at the attribute value boundaries.
This creates interleaved skeleton text and ref entries:

<StreamDiagram
  title={'<p title="Tooltip">'}
  items={[
    { kind: "skeleton.WriteText", detail: `'<p title="'`, role: "meta" },
    { kind: "skeleton.WriteRef", detail: "tu1", role: "block", note: 'block for "Tooltip"' },
    { kind: "skeleton.WriteText", detail: `'">'`, role: "meta" },
  ]}
/>

The `findAttrValueRange` function finds the byte range of an attribute value
within the raw tag bytes. It scans for `attrKey=` followed by a quote
character.

`lang` / `xml:lang` attribute values are handled the same way. They are
written as a typed `SkeletonLang` entry instead of verbatim text
(`extractLangFromToken`). The writer can then retarget the document language
on output, instead of emitting the source-locale value.

### Run sequence building {#run-sequence-building}

For leaf block elements, the tokens between the start and end tag are
collected and built into a `[]model.Run` through the HTML `runBuilder`
(`core/formats/html/run_builder.go`):

- Text tokens append a `TextRun` (`AddText`, which coalesces adjacent text).
- Inline element open and close become a paired `PcOpenRun` / `PcCloseRun`
  (sharing an `ID`) with `Data = string(raw)`, which preserves the original
  quote style, attribute order and whitespace.
- A self-closing inline element becomes a `PlaceholderRun`.
- A comment within inline content becomes a `PlaceholderRun`.

Where the reader normalized a leaf block's whitespace, it writes the source
bytes next to the ref as a `SkeletonOriginal` entry. An unedited block then
replays the document's own bytes.

## HTML writer skeleton mode (`core/formats/html/writer.go`) {#html-writer-skeleton-mode-coreformatshtmlwritergo}

When a skeleton store is available, the writer reads entries sequentially and
fills in block content. It uses no tokenizer and no DOM. Its only state is the
pairing rules for `Original` and `Trimmed`. `writeFromSkeleton` handles each
entry type:

- `SkeletonText` and `SkeletonInserted`: written verbatim.
- `SkeletonOriginal`: decoded and kept for the ref that immediately follows.
- `SkeletonRef`: the block's text is rendered. If a kept `Original` matches
  the rendering, the original bytes are written in its place and the encoding
  pass is skipped. Otherwise the rendering is HTML-encoded and written.
  Attribute refs are still substituted inside a replayed span.
- `SkeletonTrimmed`: written only when the previous ref rendered as the entry
  expects.
- `SkeletonLang`: when retargeting, and the stored value is the same language
  as the source locale, the writer emits its target locale. Otherwise it emits
  the stored value verbatim.

### Writer fallback chain {#writer-fallback-chain}

The writer tries three modes in order:

1. **Skeleton store**, byte-exact: available when
   `SkeletonStoreConsumer.SetSkeletonStore()` was called.
2. **Re-parse original content**: re-parses the original HTML with a DOM
   walker, inserts translations into the tree, and renders it back. Requires
   `OriginalContentSetter.SetOriginalContent()` or
   `SourcePathSetter.SetSourcePath()`.
3. **Block-only output**: reconstructs a document from the content model and
   the structural layer. This is the cross-format path (DocLang, Docling or
   DOCX content rendered as clean HTML). It is also the last resort when no
   original content is available.

## Files {#files}

| File | Role |
| --- | --- |
| `core/format/skeleton.go` | SkeletonStore type, entry format, interfaces, the wiring functions |
| `core/format/skeleton_stream.go` | `StreamSkeletonWrite`, the shared streaming writer helper |
| `core/format/extent.go` | `LocateSkeleton`, `AlignSkeleton`, `Extent`, `Confined`, `LineRange`: where each block is in its source |
| `core/diffscope/diffscope.go` | Unified diff parsing, and the blocks a diff's lines touch |
| `core/format/capturereader.go` | `CaptureReader`, the sliding window for `encoding/xml` readers |
| `core/formats/html/tokenreader.go` | Single-pass tokenizer reader |
| `core/formats/html/implied.go` | Which open elements a tag ends |
| `core/formats/html/implied_test.go` | Pages with and without their optional end tags |
| `core/formats/html/reader.go` | Dispatch: skeleton store → tokenizer, else → DOM |
| `core/formats/html/writer.go` | Skeleton mode, re-parse fallback, block-only fallback |
| `core/formats/html/roundtrip_test.go` | Byte-exact, translation, and attribute round-trip tests |
| `core/formats/json/streamscanner.go`, `tokenstream.go` | The streaming JSON tokenizer and the interface that the walk reads through |
| `core/flow/filerunner.go` | `streamingFeed` and `wireSkeleton`: the per-run streaming and skeleton decision |
| `core/change/filehome/pass.go` | The file home's read, streaming and buffered passes, and the wiring function each one uses |
| `host/toolrun.go` | `NewWiredSkeleton` on the tool path, failing the file on error |

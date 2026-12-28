---
id: format-system
sidebar_position: 2
title: "The format system"
description: "Formats are pluggable reader/writer pairs that convert between files on disk and the Part stream. One skeleton store gives byte-exact write-back, and a three-way reader output policy exposes non-translatable context as content."
keywords: [neokapi, architecture decision, format system, DataFormatReader, DataFormatWriter, skeleton, streaming, detection, content fidelity, non-translatable content]
---

# The format system

## Summary {#summary}

Formats are pluggable readers and writers that convert between on-disk
representations and the Part stream. The framework ships a broad set of built-in
formats under `core/formats/`. Each implements `DataFormatReader` and
`DataFormatWriter` on top of the shared `BaseFormatReader` / `BaseFormatWriter`
embeds. A single `FormatRegistry` provides a factory-based lookup that treats
built-in and plugin formats the same way. Detection tries the extension, then
priority, then content sniffing. Byte-exact write-back uses one skeleton store,
and every reader and writer pair connects to it in the same way. A reader sorts
its input into **three** kinds: translatable content, pure structure, and
non-translatable but meaningful context, which the reader *surfaces* to tools.

## Context {#context}

The framework must read a large variety of file formats and write them back with
byte-exact fidelity. Every newline, entity reference and attribute quote style
must stay the same. Formats vary widely in structure: linear text (plain text,
Markdown), tree-structured markup (HTML, XML, OpenXML), line-oriented key-value
(Java properties, Apple strings), grid-based (CSV, spreadsheets), and
exchange-specific (XLIFF, TMX, Gettext).

Formats also often contain embedded content in another format (HTML inside
JSON, Markdown inside CSV). The reader/writer contract must support that nesting
without special cases.

A second consumer adds a requirement. The translation path needs only the prose
a human would translate. Model ingestion needs *all* textual context: code
listings, captions, alt-text, formulas, do-not-translate strings,
config-excluded values, and comments. With a two-way classification, each
fragment becomes either a translatable Block or opaque skeleton bytes. Everything
the first consumer skips would then be invisible to the second.

## Decision {#decision}

### Reader and writer interfaces {#reader-and-writer-interfaces}

These interfaces implement the `file` *source* and *sink* binding in
[Flows and I/O binding](flows-and-io-binding.md). Other bindings (the project store, a
`.kpz` workspace, interchange import/export) feed and drain the same `Part`
stream without a reader or writer. A flow therefore works the same wherever its
content comes from and goes to.

Each interface is composed of narrow facets. A consumer that only needs to
identify a format, or only needs to apply configuration, can depend on that facet
alone:

```go
type DataFormatReader interface {
    FormatDescriptor // Name, DisplayName, Signature
    Configurable     // Config, SetConfig
    PartReader       // Open, Read, Close
}

type DataFormatWriter interface {
    Name() string
    OutputSink // SetOutput(path), SetOutputWriter(io.Writer)
    SetLocale(locale model.LocaleID)
    SetEncoding(encoding string)
    PartWriter // Write, Close
}
```

The reader lifecycle is `Open → Read → Close`. `Open` attaches the reader to a
`model.RawDocument` (raw bytes or a streaming reader, plus metadata such as
source locale and file path). `Read` returns a channel of
`model.PartResult{Part, Error}`. The reader produces Parts until the document
ends or an error occurs, and then closes the channel. `Close` releases the
resources the reader opened.

The writer lifecycle is `SetOutput → Write → Close`. `Write` consumes a channel
of `*model.Part` until the channel closes, and writes output to the writer's
destination.

Every read and write runs inside a span on the framework's observation hook
(`format.read`, `format.write`;
[the processing engine](processing-engine.md#observation-seam)). The span does
nothing unless a host registers a tracer.

### BaseFormatReader and BaseFormatWriter {#baseformatreader-and-baseformatwriter}

`BaseFormatReader` and `BaseFormatWriter` provide shared behaviour that concrete
formats embed:

- Document-level Layer bracketing (`PartLayerStart`/`PartLayerEnd` for the root
  document layer)
- Locale metadata propagation and source/target locale accessors
- Consistent error handling and channel lifecycle

A concrete format implements the format-specific parsing and serialization. It
leaves the lifecycle to the base embed.

A document's **charset** is determined once, when the document is opened. Every
caller that reads a document opens it through `format.OpenDocument`.
`format.OpenDocument` decodes the bytes to UTF-8 before the reader receives
them. A byte-order mark takes priority. Next comes the declared encoding
(`--encoding`, the project manifest's `defaults.encoding`). With neither, the bytes pass
through as UTF-8. The reader records the resulting encoding on the root `Layer`.
Some readers have their own charset heuristic (the XML prolog, the PO header).
Such a reader applies it only when `format.OpenDocument` did not determine the
encoding. On output, `BaseFormatWriter.SetEncoding` installs the matching
encoder. A writer serialises UTF-8, and the base encodes the whole stream in the
run's charset. A format whose bytes are not text declares `Binary` on its
signature and its writer, and `format.OpenDocument` passes it the bytes
unchanged. The contributor guide's
[document encoding](../../formats.md#document-encoding) section gives the rule
for a format author.

`BaseFormatWriter` also implements the shared **byte-level output options**
(`format.OutputOptions`): `output.bom` (`add|remove|keep`), `output.newline`
(`lf|crlf|keep`), and `output.encoding` (any charset in `core/encoding`; an
explicit value overrides the run's encoding). Readers already normalize BOM and
newlines at parse time, so these options control only *output* style. They are
writer configuration and not a pipeline stage. You set them under the reserved
`output` key of the ordinary per-format config
(`defaults.formats[<id>].config` in a `kapi.yaml`). Every writer that
embeds the base gets the behaviour with no per-format code
([the output chain](../../implementation/engine/format-registry.md#the-output-chain)).

### Built-in formats {#built-in-formats}

The built-in formats under `core/formats/` span several families:

- **Markup**: HTML, XML, Markdown / MDX, AsciiDoc, and structured-document
  formats.
- **Translation exchange**: XLIFF 1.2 / 2.x, TMX, Gettext PO/MO.
- **Structured data**: JSON, YAML, CSV/TSV, and design-token and app
  message-catalog variants (`xcstrings`, `arb`, `i18next`, `resx`, Android
  strings, Apple strings, …).
- **Office and publishing**: OpenXML (`.docx`, `.xlsx`, `.pptx`), ODF, EPUB, and
  related packaged formats.
- **Subtitle and media**: SRT, VTT, plus audio, video and image readers. PDF
  and source code are plugin formats (`kapi-pdfium`, `kapi-sourcecode`;
  [the plugin system](plugin-system.md), [Document structure tiers](document-structure-tiers.md)),
  with their config definitions under `core/formats/` so each format has one
  schema wherever its reader runs.

The generated [Format Reference](/formats) is the full, authoritative list of
registered formats, with extensions, MIME types, and per-format options. It is
generated from the live registry, so it always matches the code.

Each built-in format is a package under `core/formats/<name>/`. The host
registers every built-in factory when it builds its registry
([package layout](../../implementation/engine/format-registry.md#package-layout)).

### FormatRegistry {#formatregistry}

A single `*registry.FormatRegistry` provides factory lookup. Names have the
`FormatID` string type. Registration takes a factory plus static metadata, so no
reader instance is built at startup ([the registry API](../../implementation/engine/format-registry.md#the-registry-api)).

There are two tiers of registration. Callers use built-in and plugin formats in
the same way:

1. **Built-ins**: `formats.RegisterAll` registers them when the host starts.
2. **Plugin formats**: `pluginhost.RegisterModeCFormats` registers them from the
   `formats` capability in each plugin's `manifest.json`. It reads the manifest
   from disk during discovery and does not launch a subprocess. The manifest
   provides the format's metadata: name, extensions, MIME types, the
   `generative`, `interchange` and `multilingual` capabilities, and the
   attributes and code types its writer writes. The reader and writer factories connect to the
   plugin's Mode-C daemon on demand ([the plugin system](plugin-system.md)). A
   plugin format with the same name as a built-in overrides it, because
   installing a plugin for a format is an explicit signal to prefer it. If two
   plugins register the same name, the first one registered is kept.

A format reference in user-facing configuration uses the syntax
`name[@engine][@version][:preset]`, e.g. `okf_html@1.46.0:wellFormed` or
`html@okapi-bridge`. A token after `@` that starts with a digit is a version.
Any other token is an engine: the reference then means that engine's format for
the same extensions (`FormatRegistry.EngineFormat`). The registry resolves the
reference to the appropriate factory.

The registry reports which formats are in use (`FormatRegistry.SetOnUse`). A
format counts as read when a caller gets a reader for it, and as written when a
writer gets its output (`format.OutputObservable`). A writer that embeds
`BaseFormatWriter` reports its output with no code of its own. The formats inside
a container count too. A caller that needs only the metadata of a reader uses
`InspectReader`, which is not reported. The programs count formats this way for
[usage data](../../../reference/telemetry.md).

### Format detection {#format-detection}

`Detect(path, DetectOptions)` resolves the format for a path.
`Resolve(path, DetectOptions)` is the same call, and it also reports the
result: the format, its engine, the rule that selected the engine, and every
format that matched. Every surface that detects a format for a given file uses
it: the tool and flow runners, the toolbox, project content resolution, merge
and the desktop. A file therefore resolves to the same format on each surface.
`kapi formats explain` prints the result for one file.

Resolution ranks engines before formats. An engine is a format provider: the
built-in formats (`native`) or one plugin. When several engines register the same
extension, the engine order selects the provider, from first to last: a per-format pin
(`DetectOptions.FormatEngines`, from a project manifest's
`defaults.formats.<name>.engine`), the host's override (`SetEngineOverride`,
from `--engine`), the detection's preference (`DetectOptions.Engine`, from
`defaults.engine`), the host's default (`SetDefaultEngine`, from the config's
`formats.engine`), the built-in formats, the ranked plugins
(`DetectOptions.EngineOrder`, from `plugins.<name>.format_priority`), then
every other source in name order. The first engine with a matching format wins.
A priority never moves a format to a different engine. Within the selected engine,
when several of its formats match the extension, the file head selects the
format (`.xliff` can be XLIFF 1.x or 2.x, and several formats match `.xml`).
Otherwise the formats' priorities select it. `DetectOptions` also has
`ExtensionOnly` for a deterministic choice without reading the file,
`AllowedSources` for the project's source restriction, `PriorityOverrides` for
per-call priorities, and `Writer` to resolve the format that writes a path.
Only the head of the file is read. On any read error, detection falls back to
the extension match. `WriterFormatFor` first looks for the writer for an output
path within the reader's engine. A format set with `--format` therefore fixes
the reader and the writer to one engine.

Each format registers a `FormatSignature` that declares the MIME types,
extensions, magic bytes, and optional sniff function it matches. The cascade is
therefore driven by data and not hardcoded. `FormatSignature.Binary` marks a
format whose reader consumes binary content. Detection then accepts binary
input for it. For a text format matched only by extension, detection rejects
binary input.

kapi's own on-disk files use **compound suffixes** (`.kbf.json`,
`.memory.json`, `.terms.json`, `.overlays.json`, `.overlays.jsonl`). The marker
is kept, and the file is still valid JSON. `path/filepath.Ext` reports `.json`
for all of them, so code that depends on the extension uses `format.Ext` /
`TrimExt` / `Stem` instead. These return the most specific registered suffix.

### The skeleton store {#the-skeleton-store}

One mechanism preserves non-translatable content for write-back:
`format.SkeletonStore`. It is an append-only sequence of typed entries. The
reader emits the entries during extraction, and the writer replays them during
reconstruction. The pipeline never reads the store. Tools receive only blocks. A
reader that produces a store implements `SkeletonStoreEmitter`. A writer that
consumes one implements `SkeletonStoreConsumer`. Nearly every built-in format
does both. A skeleton is the typed scaffolding of one format, so
`format.WireSkeleton` connects a reader to a writer only when both are the same
format (see "Skeletons are typed per format" below).

The store has several backings behind one API: a temp file; memory; a store that
keeps nothing, for a pass that reads a document and writes none; a concurrent
channel for streaming pairs; and a persisted file that outlives the process. A
`.kpz` workspace uses the persisted file to keep a skeleton between `extract`
and `merge` ([the backings](/contribute/implementation/engine/skeleton-store#api)).
Every runner uses `format.NewWiredSkeleton(reader, writer)` to give a
same-format round trip its store. It returns no store for a pair with no
skeleton path. It returns an error when a store is needed and cannot be created.
That error is never ignored. Rebuilding from the content model instead would
silently drop structure the reader could not model, while the command still
reported success.

Two entry types let an untouched document round-trip byte for byte, even where
extraction normalized its text. A reader that collapses whitespace on input
writes the source bytes beside the reference (`SkeletonOriginal`). The writer
replays those bytes while the block is unedited, and renders the block only
after it has changed. `SkeletonTrimmed` does the same for the bytes a reader
trimmed after a block. Extraction still produces clean text, and a round trip
with no changes returns the original bytes.

A writer with no store falls back in a fixed order. First it re-parses the
original document (`OriginalContentSetter` / `SourcePathSetter`) and patches
translations into it. If that is not possible, it builds the document from the
blocks alone. The fallbacks give lower fidelity in exchange for working at all.
They exist for the cross-format and no-source cases. A same-format run always
has the store. See
[Skeleton store and streaming](/contribute/implementation/engine/skeleton-store)
for the entry format, the sub-skeleton and the streaming protocol.

### Streaming readers and bounded-memory I/O {#streaming-readers-and-bounded-memory-io}

The read → process → write path streams from end to end. Peak memory therefore
depends on a bounded window and not on the document size. Three parts of the
path work together:

1. **Source edge.** The file-run path (`core/flow.FileRunner`) gives the reader a
   *streaming*, byte-budgeted `io.ReadCloser` over the file. `core/safeio`
   enforces the budget everywhere. The file is not read into a buffer up front.
   A line or record reader pulls bytes on demand and never keeps the whole input
   in memory. A whole-document reader still reads the input once, in full.
2. **Reader → executor.** When the reader declares the **`format.StreamingReader`**
   capability, its `Read` channel goes straight into the executor. The Parts are
   not collected into a `[]*Part` slice between reader and tools, so the reader
   runs at the same time as the writer. Because this overlaps the read and the
   write, it requires the capability. Only in-process, pure-Go readers can
   declare it. A daemon-backed plugin never can, because its
   one-stream-at-a-time contract requires reading fully before writing.
3. **Skeleton.** A byte-exact round-trip needs the skeleton. A reader and
   writer that both declare streaming (**`StreamingReader`** +
   **`format.StreamingWriter`**) share a **concurrent, channel-backed skeleton
   store**. The writer consumes entries as the reader appends them. It does not
   wait for every block before it replays the skeleton. **The output is
   byte-identical to the buffered skeleton path**: the same entries in the same
   order, consumed interleaved instead of after a flush.

`core/safeio` also bounds how deep a document is nested. A reader rejects a
document, or an XML part of a package, whose elements, values, quotes or lists
are nested more than 512 levels deep. The error message includes the name of the
document or the part, and the limit. A reader or a writer may therefore recurse,
or repeat work for each open ancestor, and its time still grows with the size of
the document.

A format streams when both its reader and its writer declare the markers. The
record- and entry-oriented formats do, and keep only the unit in progress in
memory. The generated [Format Reference](/formats) lists which formats stream.
The file runner selects the store once per run. A streaming reader with no
pre-read source is fed concurrently, and a streaming writer then receives the
channel-backed store. Any other pair receives the temp-file store
([the streaming protocol](/contribute/implementation/engine/skeleton-store#streaming)).

A format that must load its whole input to parse it (a packaged zip-backed
format, a DOM-building markup reader) does not declare the capability. A uniform
fallback keeps its output byte-identical. The container path runs one archive
entry through `FileRunner.RunStream` (bytes in, bytes out, no temp file). An
inner format that can stream is not buffered whole at all
([Flows and I/O binding](flows-and-io-binding.md)).

### Writer output modes: generative vs skeleton-bound {#writer-output-modes-generative-vs-skeleton-bound}

A skeleton is **format-specific**. It is the non-translatable scaffolding of
*one* file, captured by that format's reader. Whether a writer can produce
output therefore depends on one question. Can it build a whole document from
the content model alone, or only by inserting translated text back into a
skeleton it was given? Two **independent** capabilities describe this:

- **Generative**: the writer can serialize a complete, valid document from the
  content model (roles, runs, structure) with no skeleton.
- **Skeleton-consuming**: the writer uses a skeleton *when it receives one*, for
  byte-exact fidelity, through the `SkeletonStoreConsumer` interface. This
  declares that the writer will use a skeleton. It does not declare whether the
  writer needs one.

Together they give three writer classes:

- **Generative document and data writers** (`generative`, not interchange). HTML
  is the typical example. With the source file's skeleton it round-trips without
  loss. **Without** one it still writes a clean document, so it can also be the
  target for content from a different format. Markdown, DocLang, AsciiDoc,
  plain text, and the data and catalog formats work the same way. **These are the
  `convert` targets.**
- **Bilingual interchange writers** (`generative` **and** `interchange`). XLIFF,
  PO, TMX, MO, and KBF are generative *files*. They belong to the
  extract → translate → merge loop and not to document conversion. `kapi extract`
  captures the source skeleton so that `kapi merge` can round-trip translations
  back into the *original* format. An interchange file produced by `convert` has
  no skeleton and cannot be merged back. Interchange formats are therefore
  **excluded as `convert` targets**. You reach them through `extract`/`merge`
  ([Bilingual format interop](../multilingual/bilingual-interop.md)).
- **Skeleton-bound writers** (not generative). Packaged formats (OpenXML, ODF,
  EPUB, image) wrap content in a fixed package that cannot be regenerated from
  the model. They only write back into their *own* skeleton. They are
  same-format and merge writers, and never a cross-format target.

**Cross-format conversion** ([Toolbox utilities](../surfaces/toolbox.md)) rebuilds
the target from the content model and never passes a skeleton from another
format to the writer. A writer is a valid conversion *target* if and only if it
is **generative and not interchange**. Both are **declared writer
capabilities**. The writer declares them through `GenerativeWriter.Generative()`
(the inverse of `BaseFormatWriter.RequiresSkeleton`) and
`InterchangeWriter.IsInterchange()`. The registry records them on
`FormatInfo.Generative` / `FormatInfo.Interchange`. For built-in writers it
probes them once at registration. For plugin formats it takes them from the
cached manifest's `generative` / `interchange` capabilities. Conversion, the
[Conversion lab](/framework/explorers/conversion), and `kapi formats` therefore read one
authoritative source **without loading any plugin**. Neither value is derived
from `SkeletonStoreConsumer`, because nearly every writer consumes a skeleton if
it gets one, so that bit does not identify a target. Neither is probed by trial.

A third declared capability describes where translations go. In a
**multilingual** format, one file contains each text in every language. TMX and an
Xcode string catalog are multilingual. The writer declares it through
`MultilingualWriter.IsMultilingual()`, or a plugin in its manifest, and the
registry records it on `FormatInfo.Multilingual`. It is separate from
`interchange`: TMX has both, and a string catalog is a source file of an app, so
it has only this one. Three rules apply to every surface that writes a
translation to the file set in the project, whether that file is the document
itself or a file of its own:

- Several languages can go to one file, and each write adds its language to those
  the file has.
- A write into one language leaves the wording of every other language as it is,
  including languages that are not in the project.
- Writing the same translations again gives the same bytes.

`FormatInfo.HoldsTranslations()` is true for a format that is `interchange` or
`multilingual`: its file contains translations beside the text.

There are also two derived flags. `FormatInfo.RoundTrip` is probed from
`SkeletonStoreConsumer`. It means the writer rebuilds from a skeleton, so an edit
changes only the edited text. `FormatInfo.Editable` (a reader and a writer, and
not interchange) marks the formats that a caller-supplied content edit can
target.

### Inline annotation marks {#marks-a-writer-can-draw}

A block's runs contain the structure of the source document. The results of a
governance pass are stored stand-off on a `model.Anchor`: a located term, a
voice finding, a style violation
([the content model](../foundations/content-model.md)). Some formats have a place
to put such a result, and most do not. XLIFF has `<mrk>` and HTML has `<span>`.
Plain text has no such place.

Writing these marks is therefore a **declared writer capability**, of the same
kind as `Generative` and `Interchange`. `InlineAnnotationWriter` lists the
annotation types the writer can write. The registry records them on
`FormatInfo.InlineAnnotations`, probed once from the built-in writer at
registration. A plugin format declares none. `kapi formats` and the writer
selection therefore read one authoritative source without loading any plugin. A
writer that implements no annotation types writes no marks.

The declaration is an **upper limit**. `defaults.annotations.write` in `kapi.yaml`
can narrow it:

```yaml
defaults:
  annotations:
    write: [term]      # voice findings stay stand-off
```

`kapi.yaml` can only narrow the list, never widen it. This has two effects. When
a format gains the capability, it starts writing the marks without any change to
a `kapi.yaml`. A project therefore does not have to keep a list in its `kapi.yaml` in step
with the format catalog. Listing a type that a format cannot write has no effect
and does not fail. One project manifest describes many outputs. A project that needs terms
marked wherever possible does not have to list which of its formats support it.

By default a document is written as a plain document. An annotation is stored
beside the content in an [overlay
sidecar](/reference/serialization/overlays), unless the writer can write it and
`kapi.yaml` does not exclude it.

XLIFF 2 is the first writer to declare the capability. It writes a term as an
`<sm>`/`<em>` pair instead of an `<mrk>`. Both forms are in the spec, and `<mrk>`
reads better when a span nests cleanly inside one element. Only the pair can
mark a span that does not nest cleanly. A term that runs from before a `<pc>` to
after it is exactly the kind of span an `Anchor` is built to express. The two
markers are independent nodes, so each is placed where its own boundary falls,
even inside an element whose partner is outside it.

A segmentation cannot contain a span that crosses two `<segment>` elements. The
writer records such a span (`UnplacedTermMarks`) and does not write half of it.

### Writer edit capabilities {#edits-a-writer-can-write}

A same-format writer replays its skeleton and writes the text of the blocks that
an edit changed. Some edits change more than text, such as the target of a link,
or a new bold span over words that had none. The [change
contract](/contribute/implementation/engine/change-applier) expresses them as
`set_attribute`, `mark` and a new code in a `runs` payload. A format accepts each
one only where its writer declares it. Four declared writer capabilities list
what a writer can write beyond its skeleton. They are in
`core/format/editcaps.go` and `core/format/structural.go`:

| Interface | Declares | Used by |
| --- | --- | --- |
| `AttrWriter` | `WritableAttrs()`: per code type, the attributes whose value the writer writes | `set_attribute` |
| `CodeSynthesizer` | `Synthesizes()`: the vocabulary types the writer writes as a new paired code | `mark`, a new code in `runs` |
| `StructureEditor` | `Structural()`: `insert_block`, `delete_block`, with `EditStructure`, which writes them | the structural operations |
| `NativeEditor` | `NativeOps()`: format-specific operations and their argument schemas | `native` |

The registry records them on `FormatInfo.EditCapabilities`, which describes the
format's registered writer. A built-in writer's declaration is probed once at
registration, in the same way as `Generative` and `InlineAnnotations`. A plugin
format declares `writable_attrs` and `synthesizes` in its manifest entry. The
host reads these during discovery without launching the plugin, and records them
when it registers the plugin's writer. If a plugin replaces a built-in format's
writer, the plugin's declaration replaces the built-in one, even when the
plugin's declaration is empty.

The change applier calls these declarations when it applies an operation. The
block therefore contains the exact bytes that will be written, and every write
path, including skeleton replay, writes them. A plugin's writer runs outside the
process and formats the change itself when it writes. Each declaration rejects
what it cannot write and gives the reason in the rejection. The operations
matrix tests every declaration. If a built-in writer declares an attribute, a
type, a structural operation or a native operation that no passing cell tests,
the build fails.
[Edit capabilities of the built-in writers](../../implementation/engine/writer-edit-capabilities.md)
lists what the HTML, Markdown and XML writers write and reject, and how the
matrix tests it.

`change.FormatOps` builds the change service's description of a format from the
operations its round trip supports and from these declarations. An operation
that no declaration covers is `null`, and the service rejects it as
`unsupported`.

A writer also declares which parts of a block's content its format drops. A
Markdown paragraph has no white space at its ends. A paragraph written with a
space after its last word therefore reads back without the space. Such a writer
implements `format.ContentKeeper` (`core/format/kept.go`). `KeptRuns` returns
the part of a block's runs that the format keeps, and returns content from the
reader unchanged. The file home uses it for each edition stored in a file of the
format (`change.Place.Keeps`). If the content of a `set_content` or
`replace_text`, as the format keeps it, equals the content in the file, the
result is `unchanged` and nothing is written. A writer that does not implement
`format.ContentKeeper` declares that its format keeps content whole. A write that
leaves its file's bytes unchanged is then rejected as a dropped change
([the kept-content cells](../../implementation/engine/writer-edit-capabilities.md#kept-content)).

Some documents contain something the format's writer cannot write back. The
OpenXML writer accepts every tracked change of a Word file it writes. Such a
writer implements `format.EditChecker` (`core/format/refusal.go`). `CheckEdit`
reads the original document and returns a `*format.EditRefusedError` with the
missing capability (`tracked_changes`) and a reason for the person. Every write
of a document over itself calls it: a change set in the file home, in a preview
as in a commit, and a tool or flow run with no target language. The document
then keeps its bytes. A run that writes a translation or a different file does
not call it.

An edit changes the text it refers to and nothing beside it. When a writer
cannot write the edit of one block that way, it returns a
`*format.BlockRefusedError` with a reason for the person, and the file home
rejects the operation on that block. The writer never writes the edit with less
formatting than the document has.

**Skeletons are typed per format.** A `SkeletonStore` has an `OriginFormat`
stamp. `format.WireSkeleton(store, reader, writer)` connects a reader's skeleton
output to a writer **only when they are the same format**. A skeleton from
format A is never valid for format B's writer, and this rule is enforced in one
central place instead of at each call site. A cross-format conversion therefore
never passes a skeleton from another format to the target writer. That writer
uses the generative content-model path that every writer shares.

### Adding and removing blocks {#blocks-a-writer-can-add-and-remove}

A skeleton has a slot for every block the reader read, and no slot for any other
block. Replaying a skeleton can therefore change a block's content and nothing
else. Adding a block to a document, or removing a block together with the markup
around it, changes the document's structure. Only the format defines what that
markup is. In a key-value catalog it is small: a block's shell is its key and the
value beside it.

A writer that can write such an edit declares it. `StructureEditor.Structural`
lists the operations it writes, `insert_block` and `delete_block`.
`StructureEditor.EditStructure` performs them. It takes a whole document and the
edits in order. It returns the document with a new key and value next to a
given block (or at the end), or with a block's key and value removed together
with the separator between it and its neighbours. Every other byte stays the
same. It identifies a block by the key its reader assigns, and finds a block it
read by the data the reader recorded on it. An edit it cannot make returns a
`StructureError` that identifies the edit and gives the reason: the key already
exists, the block is missing, or the format cannot write it at that position.
`format.StructuralOps` reports what a writer declares and writes.
`ProbeEditCapabilities` records it among the writer's edit capabilities
(`EditCapabilities.Structural`). The change service
([the change contract](the-change-contract.md)) uses these to describe a format
and a document, so the description of a format always matches how a change set
is applied. A plugin format declares none. A writer computes `Structural` for its
own configuration. If a document's configuration makes more than the key and its
value part of a block's shell, the description of that document lists neither
operation, and the service rejects both.

A new block goes where a reader would look for its key path. The JSON, YAML and
ARB writers declare both operations.
[The note](../../implementation/engine/writer-edit-capabilities.md#adding-and-removing-blocks)
describes where each writer places a new key, what it removes with a block, and
what it rejects.

### Reader output policy: three destinations {#reader-output-policy-three-destinations}

The skeleton is not the only place for non-translatable content. A reader sorts
each fragment into one of three kinds:

| Fragment | Destination |
| --- | --- |
| Translatable prose | `Block{Translatable: true}`; the pipeline processes it |
| Pure structure (delimiters, quoting, whitespace) | skeleton bytes |
| Non-translatable but meaningful context | **surfaced**; see the two channels below |

The third kind (code, verbatim and literal text, captions, alt-text, formulas,
do-not-translate strings, config-excluded values, comments) is surfaced, instead
of being merged into the second. It becomes content that an ingestion consumer
can read, and it stays outside the translation payload.

This adds no new content-model type. The `Translatable` flag, the `SemanticRole`
taxonomy, `Data`, and notes all belong to the content model
([the content model](../foundations/content-model.md)). The skeleton and
sub-skeleton mechanisms are defined in this AD.

#### Two surfacing channels {#two-surfacing-channels}

The kind of fragment determines its channel. Renderable content, meaning text
that has a place in the rendered document, becomes a content block. Out-of-band
annotation, meaning text *about* the document, becomes data or a note.

| Channel | Carrier | Used for | Round-trip |
| --- | --- | --- | --- |
| Renderable contextual content | `Block{Translatable:false}` + `SemanticRole` + skeleton ref | code blocks, literal text, captions, alt-text, formulas, do-not-translate strings, config-excluded values | verbatim bytes stay in the skeleton; the surfaced body uses a skeleton ref, so the writer replays the original exactly |
| Comment / metadata context | `Data` part or a note annotation | developer and translator comments, review annotations, editorial notes | the comment bytes round-trip verbatim through the skeleton; the surfaced copy is informational only |

A block from the first channel has a role for its kind (alt-text as
`RoleCaption`, a code listing as `RoleCode`, an equation as `RoleFormula`, a
non-translatable cell as `RoleTableCell`). It is flagged so that translation
skips it ([Model and translation providers](model-providers.md)). The second
channel keeps comment context as *data*. A comment is not part of the rendered
text. Making it a content block would misrepresent the document's structure. It
stays a `Data` part or a note, which ingestion can read and the editor can
show.

#### The comment layer {#the-comment-layer}

A check reads comments as prose through a third path, which leaves both
channels unchanged. The comment layer (`core/comment`) locates each comment with
a half-open byte span and an inclusive line range. It builds a block from each
comment for checking. Those blocks never enter a reader's part stream, so
round-trip and parity are unaffected.

A **comment provider** locates the comments of one language or format. Some
providers are built in: the Go provider, and the providers for the formats whose
readers parse a file (YAML, the XML family, HTML, Markdown, MDX, PO and
properties). A plugin supplies providers for the languages it reads. The
sourcecode plugin does this for its grammars. A provider is not a format and is
not registered in the format registry. A `kapi.yaml` declares a file's comments on a
content item. `comments: true` adds the comment blocks to the reader's blocks for
checking. `comments: {only: true}` makes them the file's whole content. One
predicate, `ResolvedFile.CommentsOnly`, is true for such a file and for a file
that no reader covers. Every path that reads values uses it to skip the file. A
provider places a comment exactly or rejects the document. Every provider passes
one conformance suite, `core/comment/commenttest`.

A provider excludes the directives that its language's toolchain reads. A `kapi.yaml`
declares the markers that a project's own tools read under
`defaults.comments.directives`. A `kapi.yaml` can also place a file's comments at a
separate governance point with `comments: {channel: ...}`
([Coordinates and governance](/contribute/architecture/context/coordinates-and-governance)).

A comment can be rewritten. Before anything is written, `comment.Rewrite`
checks the result with `comment.Contain`. Every byte outside the comment's span
must be unchanged. The provider must locate the same comments with the same
subjects and placeholders. If the language has a formatter that the file's
project uses, the formatter must accept the result. If any check fails, the
rewrite is rejected with a reason and nothing is written. The formatter runs code
that the project controls, so it is an exec site under
[Execution trust](execution-trust.md). Trust for it is checked when an edit would
run it. `kapi apply` runs a rewrite as a `set_content` on the comment's block,
guarded by the comment's revision and fingerprint. MCP `apply_edits` rejects a
comment as `unsupported`.

[The comment layer](../../implementation/engine/comment-layer.md) describes each provider, the directive split,
the per-language rewrite rules, the formatter's trust digest and the write
canary.

#### Default and opt-out {#default-on-via-an-inverted-opt-out}

Surfacing is the **default**. A single boolean per format controls it:
`extract_non_translatable_content`. It appears as a schema property in the
generated format reference, and `ApplyMap` accepts it under that key. The
implementation is an **inverted private field**, `disableNonTranslatableContent`,
behind an `ExtractNonTranslatableContent` getter and setter
([the toggle](/contribute/implementation/engine/content-fidelity#the-surfacing-toggle-an-inverted-private-field)).

Because of the inversion, a zero-valued config surfaces content automatically.
Examples are a new format that does not handle the flag yet, or a caller that
builds a config without calling `Reset`. The *disable* bit must be set
explicitly to turn surfacing off. The behaviour that is safe for ingestion needs
no configuration, and opting out is explicit. Two callers use the off switch:
the parity harness, which fixes the configuration that matches the bridge, and
validation-only or pure-passthrough flows that need only the skeleton.

A format can also **limit** what counts as meaningful context. The design-tokens
reader builds on the generic JSON reader, but calls
`SetExtractNonTranslatableContent(false)` on that inner config. A token's
`$value`, `$type`, and `$extensions` are structured machine data (colours,
dimensions, font names) and not contextual prose. Design tokens therefore
surface only `$description` as translatable prose, and everything else passes
through as non-translatable structure. The same convention applies to every
format: each reader determines which of its fragments are *context* and which
are inert data.

The [Format Reference](/formats) is generated with the list of formats that
expose the flag and what each one surfaces.
[content-fidelity](/contribute/implementation/engine/content-fidelity) describes
how to add surfacing to a format.

#### Round-trip, translation-skip, and parity {#round-trip-translation-skip-and-parity-all-still-hold}

Surfacing adds to the existing guarantees and keeps all of them.

- **Byte-exact round-trip.** The verbatim source bytes always stay in the
  skeleton. A surfaced renderable block takes the place of the rendered body through a
  skeleton ref, or through a **sub-skeleton**: verbatim segments interleaved with
  refs to translatable spans inside an otherwise opaque payload. A surfaced
  comment's bytes are copied verbatim. An untranslated round-trip is
  byte-identical with the flag on and with it off. Translation of a surfaced
  *translatable* span is spliced in place, and the surrounding structure is not
  changed.
- **Translation-skip.** A surfaced block has `Translatable: false`, so the
  translation tools skip it by the same rule as before
  ([Model and translation providers](model-providers.md)). The payload sent to a
  model is unchanged.
- **Parity.** The bridge does not surface context. A head-to-head comparison with
  surfacing on would therefore always differ. The native stream would contain
  extra `Block`/`Data` parts that the bridge never emits, and the canonical
  projection compares the `PartType` sequence and the per-block `Translatable`
  flag. The parity contract is "same semantic config → same results", and not
  "same defaults". The parity runner checks the reader's config for
  `interface{ SetExtractNonTranslatableContent(bool) }` and sets it to **false**
  before reading, so the native stream matches the bridge. The roles and
  properties on a surfaced block are also **parity-safe carriers**: the canonical
  projection excludes `SemanticRole`, `Properties`, `Annotations`, and the
  placeholder `Equiv`/`Disp`. However, it is the flag, and not the projection,
  that keeps the surfaced *parts themselves* out of the comparison
  ([Parity with the Okapi Framework](../assurance/parity.md)).

The `SkeletonStore` also supports the **sub-skeleton** on its own: verbatim
segments of an otherwise opaque payload, interleaved with refs to translatable
spans inside it. This lets kapi translate prose embedded in an opaque structure,
such as the natural-language text inside a Word equation, while it replays the
surrounding math byte for byte
([Math and equations](../multilingual/math-and-equations.md); see
[Skeleton Store](/contribute/implementation/engine/skeleton-store)).

### Reader-assigned identity {#reader-assigned-identity}

A reader creates each block's `ID` from what the format provides (an XLIFF unit
id, a key path, a positional name). It keeps the id unique within the document
through `model.IDBuilder`. The first block with an id keeps it. A repeat gets an
ordinal suffix (`id#2`). The document's own spelling is recorded under
`PropDocumentID`, so the writer can restore it. A container that passes a member
to another reader (an archive entry, an embedded HTML string, an ODF part)
prefixes the member's ids with the child layer's id through
`model.QualifyMemberID`, joined by `MemberIDSeparator` (`_`). Two members'
`tu1` therefore become two different ids, and the qualified id is still a valid
XLIFF `xs:NMTOKEN`. These ids are local to the file.
[Identity](../foundations/identity.md) describes how they become durable identity
across reads.

### Editions in readers and writers {#editions-a-reader-reads-and-a-writer-writes}

A block stores its content as peer editions
([the content model](../foundations/content-model.md)). A reader stores the
edition it read under the zero edition key. This is the document's own edition,
in whatever language `SourceLocale` sets. A bilingual reader (XLIFF 1.2 and 2,
PO, Qt TS, TMX, xcstrings, CSV, KBF) also stores each translation it reads under
that translation's key, and marks it with `Block.MarkNative`. `NativeEditions()`
then lists the editions stored in the file, with the document's own edition
first.

A file in XLIFF, PO or Qt TS contains translations into one language and has a code
for it. The languages of a project have codes too, and the two can spell one
language differently, such as `de` and `de-DE`. A reader that receives the
project's language uses that spelling for the translations, and the file keeps
its own. Two codes are one language when they imply the same script and region.
A file in another language than the requested one is never overwritten: the
write is rejected, and the message includes both languages. A file whose
language can't be read, such as one over the size limit of a read, can contain any
language, so the write is rejected too.

A file can also have the code of its source language there, as a copied template
does when nobody corrected the code. A reader stores its translations under the
requested language (`format.TranslationLocale`), with two exceptions. A target
that repeats its source is no translation yet. A source document whose
translations have a file of their own contains none
(`RawDocument.TargetElsewhere`): the text beside each source is in the source
language.

Each of these readers implements `format.TranslationLanguages`, and each writer
`format.LanguageNamer`.

A writer writes the document's own edition, and the translation stored under the
locale set by its `SetLocale`. It reads the translation through `TargetRuns` or
`TargetEdition`. Readers and writers access editions only through the accessors
in `core/model` (`SetSourceRuns`, `SetTargetRuns`, `SetTargetEdition`,
`SourceRuns`, `TargetRuns`). No format package indexes `Block.Editions`
directly. The file home (`core/change/filehome`,
[the change contract](the-change-contract.md)) selects which edition a pass
writes by setting the writer's locale. It sets an empty locale for the
document's own edition, and the edition's language for a translation in a
bilingual file.

KBF, the content bundle, stores the editions themselves, each with its runs,
status, origin, score and derivation
([the bundle's editions](../../implementation/engine/format-registry.md#editions-in-kbf)); the
[content bundle reference](/reference/serialization/content-bundle) is the
normative schema.

### Translatability rules {#deciding-translatability}

The rules for which text gets translated are set once per format family, not
once per reader. The markup readers (`markdown`, `mdx`) classify elements with
the W3C HTML5 translatability table in `core/translatability`. The table is
generated from the same source that the React i18n transform uses. An element
that has no classification is treated as a container whose direct text is
kept. Prose inside an unfamiliar component is therefore translated and reported,
and never silently lost. XML readers apply ITS 2.0 rules and local attributes
through `core/its`. Text that a reader classifies as code (a code span, `<kbd>`,
`<samp>`) stays a run marked `NoTranslate`
([the content model](../foundations/content-model.md)). Every translation path
leaves such runs untouched. A span that the model cannot represent is skipped
and reported, so the rest of the page is still translated.

### Subfilters and nested layers {#subfilters-and-nested-layers}

Format readers can emit child Layers when they find embedded content in a
different format (HTML inside JSON, Markdown inside CSV). A `SubfilterResolver`,
injected by the `FormatRegistry`, resolves the child reader. The mechanism is
defined in [the content model](../foundations/content-model.md). Format readers
implement `SubfilterAware` and declare patterns in their config.

### Implementing a new format {#implementing-a-new-format}

A new format is a package under `core/formats/<name>/`. Its reader and writer
embed `BaseFormatReader` and `BaseFormatWriter`, fill every field of each
inline-code run, emit and consume the skeleton store, and register in
`formats.RegisterAll`. Each optional capability the format declares (subfilters,
streaming, attribute and code writes, structural edits) needs matrix cells that
test it
([the steps](/contribute/implementation/engine/implementing-formats#steps-at-a-glance)).

See [Implementing Formats](/contribute/implementation/engine/implementing-formats) for a
walkthrough, and
[Skeleton store and streaming](/contribute/implementation/engine/skeleton-store)
for the store's details.

## Consequences {#consequences}

- Format readers emit the same streaming Part protocol for every source format,
  so tools never need format-specific code.
- Format writers replay `Run.Data` verbatim
  ([the content model](../foundations/content-model.md)), so write-back fidelity
  comes from the content model.
- Built-in and plugin formats share one registry, and the pipeline treats them
  the same way.
- The extension/priority/content cascade resolves most files without user
  configuration. For ambiguous cases, you set the format with an explicit flag.
- One skeleton store covers every kind of file format, from streaming text to
  zip-packaged markup. The streaming markers give record-oriented formats bounded
  memory without changing any output bytes.
- You add a new format by adding a directory and registering it in
  `RegisterAll`. The engine needs no changes.
- The three-way reader output policy serves ingestion and translation from one
  parse. Because of the inverted opt-out, a format that does not handle the flag
  still surfaces context.

## Related {#related}

- [The content model](../foundations/content-model.md): the Parts readers produce and writers consume; the Run model that drives write-back fidelity; the `SemanticRole` taxonomy
- [The processing engine](processing-engine.md): how readers and writers plug into the pipeline
- [The tool system](tool-system.md): the tools between reader and writer
- [Flows and I/O binding](flows-and-io-binding.md): readers and writers as the `file` binding; other bindings feed the same stream
- [The plugin system](plugin-system.md): how plugin and bridge formats register
- [Math and equations](../multilingual/math-and-equations.md): the sub-skeleton inside an opaque payload
- [Parity](../assurance/parity.md): the "same semantic config → same results" contract and the parity-safe carriers
- [Identity](../foundations/identity.md): how reader-assigned ids become durable identity

## Implementation notes {#implementation-notes}

- [Implementing Formats](../../implementation/engine/implementing-formats.md): writing a reader and a writer, step by step
- [Skeleton store and streaming](../../implementation/engine/skeleton-store.md): the skeleton entry format, the wiring function and the streaming protocol
- [The format registry, output chain and KBF editions](../../implementation/engine/format-registry.md): the registry API, package layout, output chain and KBF editions
- [Edit capabilities of the built-in writers](../../implementation/engine/writer-edit-capabilities.md): what each built-in writer writes and rejects, and the operations matrix
- [The comment layer (core/comment)](../../implementation/engine/comment-layer.md): the comment providers, directives and comment rewrites
- [Content-Fidelity Surfacing](../../implementation/engine/content-fidelity.md): surfacing non-translatable context in a format
- [Docx paragraph replay](../../implementation/engine/docx-paragraph-replay.md): replaying an unchanged WordprocessingML paragraph byte for byte

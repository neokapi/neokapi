---
id: format-system
sidebar_position: 2
title: "The format system"
description: "Formats are pluggable reader/writer pairs that convert between on-disk files and the Part stream, with one skeleton store for byte-exact write-back and a three-way reader output policy that surfaces non-translatable context as content."
keywords: [neokapi, architecture decision, format system, DataFormatReader, DataFormatWriter, skeleton, streaming, detection, content fidelity, non-translatable content]
---

# The format system

## Summary {#summary}

Formats are pluggable readers and writers that convert between on-disk
representations and the Part stream. The framework ships a broad set of built-in
formats under `core/formats/`, each implementing `DataFormatReader` and
`DataFormatWriter` on top of shared `BaseFormatReader` / `BaseFormatWriter`
embeds. A single `FormatRegistry` exposes a factory-based lookup that serves
built-in and plugin formats uniformly. Detection cascades through extension,
priority, and content sniffing. Byte-exact write-back rides one skeleton store
that every reader and writer pair wires the same way, and a reader classifies
its input **three** ways: translatable content, pure structure, and
non-translatable-but-meaningful context that the reader *surfaces* to tools.

## Context {#context}

The framework must read a large variety of file formats and write them back with
byte-exact fidelity: every newline, every entity reference, every attribute
quote style. Formats vary widely in structure: linear text (plain text,
Markdown), tree-structured markup (HTML, XML, OpenXML), line-oriented key-value
(Java properties, Apple strings), grid-based (CSV, spreadsheets), and
exchange-specific (XLIFF, TMX, Gettext).

Formats also frequently contain embedded content in another format (HTML inside
JSON, Markdown inside CSV), and the reader/writer contract must accommodate that
recursion without special cases.

A second consumer complicates the picture. The translation path needs only the
prose a human would translate. Model ingestion needs *all* textual context:
code listings, captions, alt-text, formulas, do-not-translate strings,
config-excluded values, and comments. A two-way classification, where a fragment
becomes either a translatable Block or opaque skeleton bytes, makes everything
the first consumer skips invisible to the second.

## Decision {#decision}

### Reader and writer interfaces {#reader-and-writer-interfaces}

These interfaces implement the `file` *source* and *sink* binding in
[Flows and I/O binding](flows-and-io-binding.md). Other bindings (the project store, a
`.kpz` workspace, interchange import/export) feed and drain the same `Part`
stream without a reader or writer, so a flow is agnostic to where its content
enters and leaves.

Each interface is a composition of narrow facets, so a consumer that only needs
to identify a format, or only to apply configuration, can depend on that facet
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
`model.PartResult{Part, Error}`: the reader produces Parts until the document is
exhausted or an error occurs, then closes the channel. `Close` releases held
resources.

The writer lifecycle is `SetOutput → Write → Close`. `Write` consumes a channel
of `*model.Part` until the channel closes, producing output on the writer's
destination.

Every read and write runs inside a span on the framework's observation seam
(`format.read`, `format.write`;
[the processing engine](processing-engine.md#observation-seam)), which is a no-op unless a
host registers a tracer.

### BaseFormatReader and BaseFormatWriter {#baseformatreader-and-baseformatwriter}

`BaseFormatReader` and `BaseFormatWriter` provide shared behaviour that concrete
formats embed:

- Document-level Layer bracketing (`PartLayerStart`/`PartLayerEnd` for the root
  document layer)
- Locale metadata propagation and source/target locale accessors
- Consistent error handling and channel lifecycle

A concrete format implements the format-specific parsing and serialization and
delegates lifecycle to the base embed.

A document's **charset** is settled once, at the ingestion seam. Every caller
that reads a document opens it through `format.OpenDocument`, which decodes
the bytes to UTF-8 before the reader receives them: a byte-order mark wins, then
the declared encoding (`--encoding`, the recipe's `defaults.encoding`), and
with neither the bytes pass through as UTF-8. The reader records the settled
encoding on the root `Layer`, and a reader with a charset heuristic of its own
(the XML prolog, the PO header) applies it only to a document the seam left
unsettled. On the way out `BaseFormatWriter.SetEncoding` installs the matching
encoder, so a writer serialises UTF-8 and the base encodes the whole stream in
the run's charset. A format whose bytes are not text declares `Binary` on its
signature and its writer, and the seam hands it the bytes as they are. The
contributor guide's [document encoding](../../formats.md#document-encoding)
section states the rule for a format author.

`BaseFormatWriter` also owns the shared **byte-level output options**
(`format.OutputOptions`): `output.bom` (`add|remove|keep`), `output.newline`
(`lf|crlf|keep`), and `output.encoding` (any charset in `core/encoding`; an
explicit value wins over the run's encoding). Readers already normalize BOM and
newlines at parse time, so these exist only to control *output* style; they
are writer configuration rather than a pipeline stage. They are set under the
reserved `output` key of the ordinary per-format config
(`defaults.formats[<id>].config` in a `kapi.yaml` recipe), and every writer that
embeds the base inherits the behaviour with no per-format code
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
  and source code arrive as plugin formats (`kapi-pdfium`, `kapi-sourcecode`;
  [the plugin system](plugin-system.md), [Document structure tiers](document-structure-tiers.md)),
  with their config definitions under `core/formats/` so each format has one
  schema wherever its reader runs.

The full, authoritative list of registered formats (with extensions, MIME types,
and per-format options) is the generated [Format Reference](/formats). It is
derived from the live registry, so it never drifts from the code.

Each built-in format is a package under `core/formats/<name>/`, and the host
registers every built-in factory when it builds its registry
([package layout](../../implementation/engine/format-registry.md#package-layout)).

### FormatRegistry {#formatregistry}

A single `*registry.FormatRegistry` exposes factory lookup. Names are the
`FormatID` string type; registration takes a factory plus static metadata, so no
reader instance is built at startup ([the registry API](../../implementation/engine/format-registry.md#the-registry-api)).

Two tiers of registration make built-in and plugin formats indistinguishable to
callers:

1. **Built-ins**: registered by `formats.RegisterAll` when the host starts.
2. **Plugin formats**: registered by `pluginhost.RegisterModeCFormats` from the
   `formats` capability each plugin's `manifest.json` declares, read from disk
   during discovery without launching a subprocess. The manifest seeds the
   format's metadata (name, extensions, MIME types, the `generative` and
   `interchange` capabilities, and the attributes and code types its writer
   writes); the reader and writer factories dial the
   plugin's Mode-C daemon on demand ([the plugin system](plugin-system.md)). A plugin
   format with the same name as a built-in overrides it, because installing a
   plugin for a format is an explicit signal to prefer it; two plugins claiming
   one name keep the first registered.

A format reference in user-facing configuration uses the syntax
`name[@engine][@version][:preset]`, e.g. `okf_html@1.46.0:wellFormed` or
`html@okapi-bridge`. A token after `@` that starts with a digit is a version;
any other names the engine whose format for the same extensions the reference
means (`FormatRegistry.EngineFormat`). The registry resolves the reference to
the appropriate factory.

### Format detection {#format-detection}

`Detect(path, DetectOptions)` resolves the format for a path, and
`Resolve(path, DetectOptions)` is the same call with the decision reported
(the format, its engine, the rule that chose the engine, and every claimant).
Every surface that detects a format for a named file goes through it: the tool
and flow runners, the toolbox, project content resolution, merge and the
desktop. A file resolves to the same format from each, and `kapi formats
explain` prints the decision for one.

Resolution ranks engines before formats. An engine is a format provider: the
built-in formats (`native`) or one plugin. For an extension several engines
claim, the engine order selects the provider, first to last: a per-format pin
(`DetectOptions.FormatEngines`, from a recipe's
`defaults.formats.<name>.engine`), the host's override (`SetEngineOverride`,
from `--engine`), the detection's preference (`DetectOptions.Engine`, from
`defaults.engine`), the host's default (`SetDefaultEngine`, from the config's
`formats.engine`), the built-in formats, the ranked plugins
(`DetectOptions.EngineOrder`, from `plugins.<name>.format_priority`), then
every other source in name order. The first engine with a claimant wins. A
priority never moves a format across engines. Within the chosen engine, the
file head selects the format when several of its formats claim the extension (`.xliff`
can be XLIFF 1.x or 2.x; `.xml` is claimed by several formats). Otherwise the
formats' priorities select it. `DetectOptions` also carries
`ExtensionOnly` for the deterministic pick without reading the file,
`AllowedSources` for the project's source restriction, `PriorityOverrides` for
per-call priorities and `Writer` to resolve the format that writes a path.
Only the head of the file is read; any read error falls back to the extension
pick. `WriterFormatFor` resolves the writer for an output path within the
reader's engine first, so a format named with `--format` pins the reader and
the writer to one engine.

Each format registers a `FormatSignature` declaring the MIME types, extensions,
magic bytes, and optional sniff function it claims, so the cascade is data-driven
rather than hardcoded. `FormatSignature.Binary` marks a format whose reader
consumes binary content, so detection does not decline it for binary input the
way it declines a text format matched only by extension.

kapi's own on-disk conventions use **compound suffixes** (`.kbf.json`,
`.memory.json`, `.terms.json`, `.overlays.json`, `.overlays.jsonl`) so the
marker survives while the file still reads as the JSON it is. `path/filepath.Ext`
reports `.json` for all of them, so extension-driven code goes through
`format.Ext` / `TrimExt` / `Stem` instead, which return the most specific
registered suffix.

### The skeleton store {#the-skeleton-store}

Non-translatable content is preserved for write-back by one mechanism:
`format.SkeletonStore`, an append-only sequence of typed entries the reader
emits during extraction and the writer replays during reconstruction. The
pipeline never reads it; tools receive only blocks. A reader that produces one
implements `SkeletonStoreEmitter`, a writer that consumes one
`SkeletonStoreConsumer`, and nearly every built-in format does both. A skeleton
is the typed scaffolding of one format, so `format.WireSkeleton` connects a
reader to a writer only when they are the same format (see "Skeletons are typed
per format" below).

The store has several backings behind one API: a temp file, memory, a store
that keeps nothing for a pass that reads a document and writes none, a
concurrent channel for streaming pairs, and a persisted file that outlives the
process, which is how a `.kpz` workspace carries a skeleton between `extract`
and `merge` ([the backings](/contribute/implementation/engine/skeleton-store#api)).
`format.NewWiredSkeleton(reader, writer)` is the one seam every runner uses to
give a same-format round trip its store. It returns no store for a pair with no
skeleton path, and it returns an error when a store is needed and cannot be
created; that error is never swallowed, because silently reconstructing from the
content model would drop structure the reader could not model while the command
still reported success.

Two entry types make an untouched document round-trip byte for byte even where
extraction normalized its text. A reader that collapses whitespace on the way in
writes the source bytes beside the reference (`SkeletonOriginal`); the writer
replays those bytes while the block is unedited and renders the block only once
it has changed. `SkeletonTrimmed` does the same for the bytes a reader trimmed
after a block. Extraction still yields clean text, and a no-op round trip is the
identity.

A writer given no store falls back in a fixed order: re-parse the original
document (`OriginalContentSetter` / `SourcePathSetter`) and patch translations
into it, or, failing that, build the document from the blocks alone. The
fallbacks trade fidelity for availability and exist for the cross-format and
no-source cases; a same-format run always has the store. See
[Skeleton store and streaming](/contribute/implementation/engine/skeleton-store)
for the entry format, the sub-skeleton and the streaming protocol.

### Streaming readers and bounded-memory I/O {#streaming-readers-and-bounded-memory-io}

The read → process → write path streams end-to-end so peak memory tracks a
bounded window, not the document size. Three edges cooperate:

1. **Source edge.** The file-run path (`core/flow.FileRunner`) hands the reader a
   *streaming*, byte-budgeted `io.ReadCloser` over the file (`core/safeio`
   enforced uniformly) instead of reading the whole file into a buffer up front.
   A line or record reader pulls bytes on demand and never holds the whole input;
   a whole-document reader still reads it once, in full.
2. **Reader → executor.** When the reader declares the **`format.StreamingReader`**
   capability, its `Read` channel is fed straight into the executor rather than
   being collected into a `[]*Part` slice between reader and tools, so the reader
   runs concurrently with the writer. This is gated on the capability because it
   overlaps the read and the write: only in-process, pure-Go readers may opt in,
   never a daemon-backed plugin, which keeps the read-fully-then-write order its
   one-stream-at-a-time contract requires.
3. **Skeleton.** A byte-exact round-trip needs the skeleton. A reader and
   writer that both declare streaming (**`StreamingReader`** +
   **`format.StreamingWriter`**) share a **concurrent, channel-backed skeleton
   store**: the writer consumes entries as the reader appends them, instead of
   collecting every block before it replays the skeleton. **Output is
   byte-identical to the buffered skeleton path**: the same entries in the same
   order, consumed interleaved instead of after a flush.

A format streams when both its reader and its writer declare the markers. The
record- and entry-oriented formats do, holding only the in-progress unit, and
the generated [Format Reference](/formats) lists which. The file runner chooses
once per run: a streaming reader with no pre-read source is fed concurrently,
and a streaming writer then receives the channel-backed store; any other pair
receives the temp-file store
([the streaming protocol](/contribute/implementation/engine/skeleton-store#streaming)).

A format that must materialise its whole input to parse it (a packaged
zip-backed format, a DOM-building markup reader) does not declare the
capability, and a uniform fallback keeps its output byte-identical. The container
path drives one archive entry through `FileRunner.RunStream` (bytes in, bytes
out, no temp file); a streaming-capable inner format is not even buffered whole
([Flows and I/O binding](flows-and-io-binding.md)).

### Writer output modes: generative vs skeleton-bound {#writer-output-modes-generative-vs-skeleton-bound}

A skeleton is **format-specific**: it is the non-translatable scaffolding of
*one* file, captured by that format's reader. So a writer's ability to produce
output depends on whether it can build a whole document from the content model
alone, or only by injecting translated text back into a skeleton it was given.
Two **orthogonal** capabilities capture this:

- **Generative**: the writer can serialize a complete, valid document from the
  content model (roles, runs, structure) with no skeleton.
- **Skeleton-consuming**: the writer uses a skeleton *when given one*, for
  byte-exact fidelity, via the `SkeletonStoreConsumer` interface. It declares that the
  writer will use a skeleton. It does not declare whether the writer needs one.

These compose into three writer classes:

- **Generative document and data writers** (`generative`, not interchange). HTML
  is the archetype: with the source file's skeleton it round-trips losslessly,
  and **without** one it still writes a clean document, so it is also a target
  for content that arrived from a different format. Markdown, DocLang, AsciiDoc,
  plain text, and the data and catalog formats behave the same. **These are the
  `convert` targets.**
- **Bilingual interchange writers** (`generative` **and** `interchange`). XLIFF,
  PO, TMX, MO, and KBF are generative *files*, but they belong to the
  extract → translate → merge loop, not to document conversion: `kapi extract`
  captures the source skeleton so `kapi merge` can round-trip translations back
  into the *original* format. A `convert`-produced interchange file carries no
  skeleton and cannot be merged back (a dead end), so interchange formats are
  **excluded as `convert` targets** and reached via `extract`/`merge`
  ([Bilingual format interop](../multilingual/bilingual-interop.md)).
- **Skeleton-bound writers** (not generative). Packaged formats (OpenXML, ODF,
  EPUB, image) wrap content in a fixed package that cannot be regenerated from
  the model; they only ever write back into their *own* skeleton. Same-format and
  merge writers, never a cross-format target.

**Cross-format conversion** ([Toolbox utilities](../surfaces/toolbox.md)) reconstructs the
target from the content model and never carries a foreign skeleton into the
writer. A writer is a valid conversion *target* iff it is **generative and not
interchange**. Both are **declared writer capabilities**: the writer states what
it can write via `GenerativeWriter.Generative()` (the inverse of
`BaseFormatWriter.RequiresSkeleton`) and `InterchangeWriter.IsInterchange()`. The
registry records them on `FormatInfo.Generative` / `FormatInfo.Interchange`:
probed once from the built-in writer at registration, and for plugin formats taken
from the cached manifest's `generative` / `interchange` capabilities, so
conversion, the [Conversion lab](/learn/conversion), and `kapi formats` read one
authoritative source **without loading any plugin**. Neither is derived from
`SkeletonStoreConsumer` (nearly every writer consumes a skeleton if offered, so
that bit does not distinguish a target) nor probed empirically.

Two derived flags sit beside them. `FormatInfo.RoundTrip`, probed from
`SkeletonStoreConsumer`, means the writer reconstructs from a skeleton, so an edit
changes only the edited text. `FormatInfo.Editable` (a reader and a writer, and
not interchange) is the set a caller-supplied content edit can target.

### Marks a writer can draw {#marks-a-writer-can-draw}

A block's runs carry what the source document structurally contained. What a
governance pass concluded about that content rides stand-off on a
`model.Anchor`: a located term, a voice finding, a style violation
([the content model](../foundations/content-model.md)). Some formats have somewhere to
put such a conclusion, and most do not: XLIFF has `<mrk>`, HTML has `<span>`,
plain text has nothing at all.

So drawing them is a **declared writer capability**, the fourth of the kind
`Generative` and `Interchange` already are. `InlineAnnotationWriter` lists the
annotation types the writer can draw, and the registry records them on
`FormatInfo.InlineAnnotations`, probed once from the built-in writer at
registration; a plugin format declares none. `kapi formats` and the writer
selection therefore read one authoritative source without loading any plugin. A
writer that implements nothing carries no marks.

The declaration is a **ceiling**, and `defaults.annotations.write` in the recipe
narrows it:

```yaml
defaults:
  annotations:
    write: [term]      # voice findings stay stand-off
```

Narrowing only, never widening, and two things follow from that direction. A
format that gains the capability starts projecting without anyone editing a
recipe, which is what keeps the recipe from being a list a project has to
maintain against the format catalog. Naming a type a format cannot write
has no effect and does not fail. One recipe describes many outputs, and a project
that needs terms marked wherever possible should not have to
list which of its formats support it.

By default a document is written as a document. An annotation is stored
beside the content in an [overlay
sidecar](/reference/serialization/overlays) unless a writer both can draw it and
was not told otherwise.

XLIFF 2 is the first writer to declare the capability, and it draws a term as an
`<sm>`/`<em>` pair rather than an `<mrk>`. Both are spec shapes and `<mrk>` reads
better when a span nests cleanly inside one element, but only the pair can carry
a span that does not, and a term running from before a `<pc>` to after it is
exactly what an `Anchor` is built to express. Because the two markers are
independent nodes, each is placed wherever its own boundary lands, including
inside an element whose partner sits outside.

A span a segmentation cannot carry, one straddling two `<segment>` elements,
is recorded on the writer (`UnplacedTermMarks`) rather than half-drawn.

### Edits a writer can write {#edits-a-writer-can-write}

A same-format writer replays its skeleton and writes the text of the blocks an
edit changed. Some edits change more than text: the target of a link, or a new
bold span over words that had none. The [change
contract](/contribute/implementation/engine/change-applier) carries them as
`set_attribute`, `mark` and a new code in a `runs` payload, and a format accepts
each one only where its writer declares it. Four declared writer capabilities
say what a writer can write beyond its skeleton, in `core/format/editcaps.go`
and `core/format/structural.go`:

| Interface | Declares | Used by |
| --- | --- | --- |
| `AttrWriter` | `WritableAttrs()`: per code type, the attributes whose value the writer writes | `set_attribute` |
| `CodeSynthesizer` | `Synthesizes()`: the vocabulary types the writer writes as a new paired code | `mark`, a new code in `runs` |
| `StructureEditor` | `Structural()`: `insert_block`, `delete_block`, with `EditStructure`, which writes them | the structural operations |
| `NativeEditor` | `NativeOps()`: format-specific operations and their argument schemas | `native` |

The registry records them on `FormatInfo.EditCapabilities`, which describes the
format's registered writer. A built-in writer's declaration is probed once when
it is registered, the way `Generative` and `InlineAnnotations` are. A plugin
format declares `writable_attrs` and `synthesizes` in its manifest entry, read
during discovery without launching the plugin, and the plugin host records them
when it registers the plugin's writer. A plugin that replaces a built-in
format's writer replaces its declaration with them, an empty one included.

The change applier calls these declarations when it applies an operation, so
the block holds the bytes it is written with and every write path, skeleton
replay included, writes them; a plugin's writer, which runs outside the process,
spells the change when it writes. Each declaration rejects what it cannot write,
with the reason in the rejection. The operations matrix proves every
declaration, and a built-in writer that declares an attribute, a type, a
structural or a native operation that no passing cell proves fails the build.
[Edit capabilities of the built-in writers](../../implementation/engine/writer-edit-capabilities.md) lists what the HTML,
Markdown and XML writers write and refuse, and how the matrix proves it.

`change.FormatOps` builds the change service's description of a format from
the operations its round trip carries and these declarations; an operation
nothing declares is `null`, and refused as `unsupported`.

A writer also declares what its format does not keep of a block's content. A
Markdown paragraph holds no white space at its ends, so a paragraph written
with a space after its last word reads back without one. Such a writer
implements `format.ContentKeeper` (`core/format/kept.go`): `KeptRuns` returns
the part of a block's runs the format keeps, and returns content the reader
gave as it is. The file home answers with it for each edition a file of the
format holds (`change.Place.Keeps`). A `set_content` or `replace_text` whose
content, as the format keeps it, is the content the file holds is `unchanged`,
and nothing is written. A writer that does not implement it declares that its
format keeps content whole, and a write that leaves its file's bytes as they
were is refused as a dropped change
([the kept-content cells](../../implementation/engine/writer-edit-capabilities.md#kept-content)).

**Skeletons are typed per format.** A `SkeletonStore` carries an `OriginFormat`
stamp, and `format.WireSkeleton(store, reader, writer)` connects a reader's
skeleton emission to a writer **only when they are the same format**, so the
rule that a skeleton from format A is foreign to format B's writer is enforced
centrally, not left to each call site. A cross-format conversion therefore never
feeds a foreign skeleton into the target writer; that writer takes the generative
content-model route every writer shares.

### Blocks a writer can add and remove {#blocks-a-writer-can-add-and-remove}

A skeleton has a slot for every block the reader read and none for a block
nobody read, so replaying it can change a block's content and nothing more.
Adding a block to a document, or removing one together with the markup around
it, changes the document's structure, and only the format defines what that
markup is. In a key-value catalog it is small: a block's shell is its key and
the value beside it.

A writer that can write such an edit declares it. `StructureEditor.Structural`
lists the operations it writes, `insert_block` and `delete_block`, and
`StructureEditor.EditStructure` makes them: given a whole document and the
edits in order, it returns the document with a new key and value beside a
named block (or last), or a block's key and value removed with the separator
that kept it from its neighbours, and every other byte as it was. It names a
block by the key its reader gives it and finds a block it read by what the
reader recorded on it. An edit it cannot make is a `StructureError` naming the
edit and why: the key is held already, the block is not there, or the format
has no way to write it there. `format.StructuralOps` reports what a writer
declares and writes, and `ProbeEditCapabilities` records it among the writer's
edit capabilities (`EditCapabilities.Structural`), which the change service
([the change contract](the-change-contract.md)) describes a format and a document by, so
describing a format and applying a change set agree; a plugin format declares
none. A writer answers `Structural` for
its own configuration: where a document's configuration makes more than the key
and its value part of a block's shell, describing that document reports neither
operation and applying one is refused.

A new block goes where a reader would look for its key path, and the JSON,
YAML and ARB writers declare both operations.
[The note](../../implementation/engine/writer-edit-capabilities.md#adding-and-removing-blocks) describes where each places
a new key, what it removes with a block, and what it refuses.

### Reader output policy: three destinations {#reader-output-policy-three-destinations}

The skeleton is not the only home for non-translatable content. A reader
classifies each fragment three ways:

| Fragment | Destination |
| --- | --- |
| Translatable prose | `Block{Translatable: true}`; the pipeline processes it |
| Pure structure (delimiters, quoting, whitespace) | skeleton bytes |
| Non-translatable but meaningful context | **surfaced**; see the two channels below |

The third category (code, verbatim and literal text, captions, alt-text,
formulas, do-not-translate strings, config-excluded values, comments) is
surfaced rather than collapsed into the second. It becomes content an ingestion
consumer can read, while staying outside the translation payload.

This introduces no new content-model type. The `Translatable` flag, the
`SemanticRole` taxonomy, `Data`, and notes are all the content model's
([the content model](../foundations/content-model.md)); the skeleton and sub-skeleton
mechanisms are this AD's.

#### Two surfacing channels {#two-surfacing-channels}

What a fragment *is* determines which channel carries it. Renderable content,
text that has a place in the rendered document, becomes a content block;
out-of-band annotation, text *about* the document, becomes data or a note.

| Channel | Carrier | Used for | Round-trip |
| --- | --- | --- | --- |
| Renderable contextual content | `Block{Translatable:false}` + `SemanticRole` + skeleton ref | code blocks, literal text, captions, alt-text, formulas, do-not-translate strings, config-excluded values | verbatim bytes stay in the skeleton; the surfaced body rides a skeleton ref, so the writer replays the original exactly |
| Comment / metadata context | `Data` part or a note annotation | developer and translator comments, review annotations, editorial notes | the comment bytes round-trip verbatim through the skeleton; the surfaced copy is informational only |

A block from the first channel carries the role that names its kind (alt-text as
`RoleCaption`, a code listing as `RoleCode`, an equation as `RoleFormula`, a
non-translatable cell as `RoleTableCell`), and is flagged so translation skips it
([Model and translation providers](model-providers.md)). The second channel keeps comment context as
*data*: a comment is not part of the rendered text, so promoting it
to a content block would misrepresent the document's structure; it stays a `Data`
part or a note that ingestion can read and the editor can show.

#### The comment layer {#the-comment-layer}

A check reads comments as prose through a third path that leaves both channels
as they are. The comment layer (`core/comment`) locates each comment with a
half-open byte span and an inclusive line range, and builds a block from it for
checking. Those blocks never enter a reader's part stream, so round-trip and
parity are unaffected.

A **comment provider** locates the comments of one language or format. The Go
provider and the providers of the formats whose readers parse a file (YAML, the
XML family, HTML, Markdown, MDX, PO and properties) are built in, and a plugin
supplies providers for the languages it reads, as the sourcecode plugin does
over its grammars. A provider is not a format: nothing registers one in the
format registry. A recipe declares a file's comments on a content item:
`comments: true` adds the comment blocks to the reader's blocks for checking,
and `comments: {only: true}` makes them the file's whole content. One
predicate, `ResolvedFile.CommentsOnly`, holds for such a file and for a file no
reader covers, and every path that reads values passes over the file by it. A
provider places a comment exactly or rejects the document, and every provider
passes one conformance suite, `core/comment/commenttest`.

A provider sets aside the directives its language's toolchain reads, and a
recipe declares the markers a project's own tools read under
`defaults.comments.directives`. A recipe can also place a file's comments at a
governance point of their own with `comments: {channel: ...}`
([Coordinates and governance](/contribute/architecture/context/coordinates-and-governance)).

A comment can be rewritten. `comment.Rewrite` holds the result to
`comment.Contain` before anything is written: every byte outside the comment's
span is unchanged, the provider locates the same comments with the same
subjects and placeholders, and the formatter the file's project uses, where the
language has one, agrees with the result. A rewrite that fails any of these is
refused with a reason, and nothing is written. That formatter runs code the
project controls, so it is an exec site under [Execution trust](execution-trust.md),
decided when an edit would run it. `kapi apply` runs a rewrite as a
`set_content` on the comment's block, guarded by the comment's revision and
fingerprint; MCP `apply_edits` rejects a comment as `unsupported`.

[The comment layer](../../implementation/engine/comment-layer.md) describes each provider, the directive split,
the per-language rewrite rules, the formatter's trust digest and the write
canary.

#### Default on, via an inverted opt-out {#default-on-via-an-inverted-opt-out}

Surfacing is the **default**, controlled per format by a single boolean,
`extract_non_translatable_content`, exposed as a schema property in the generated
format reference and accepted in `ApplyMap` under that key. The implementation is
an **inverted private field**, `disableNonTranslatableContent`, behind an
`ExtractNonTranslatableContent` getter and setter
([the toggle](/contribute/implementation/engine/content-fidelity#the-surfacing-toggle-an-inverted-private-field)).

The inversion means a freshly zero-valued config (a new format that has not yet
learned about the flag, a caller that constructs a config without calling
`Reset`) surfaces content automatically, because the *disable* bit must be set
explicitly to turn it off. The safe-for-ingestion behaviour needs no
configuration; opting out is explicit. The off switch exists for two callers:
the parity harness, which pins the bridge-matching configuration, and
validation-only or pure-passthrough flows that want nothing but skeleton.

A format may also **scope** what counts as meaningful context. The design-tokens
reader composes the generic JSON reader but calls
`SetExtractNonTranslatableContent(false)` on that inner config: a token's
`$value`, `$type`, and `$extensions` are structured machine data (colours,
dimensions, font names) rather than contextual prose, so design tokens surface only
`$description` as translatable prose and let everything else pass through as
non-translatable structure. The convention is uniform. Each reader determines which
of its fragments are *context* and which are inert data.

Which formats expose the flag, and exactly what each surfaces, is generated into
the [Format Reference](/formats);
[content-fidelity](/contribute/implementation/engine/content-fidelity) is the
recipe for adding surfacing to a format.

#### Round-trip, translation-skip, and parity all still hold {#round-trip-translation-skip-and-parity-all-still-hold}

Surfacing is additive over the existing guarantees.

- **Byte-exact round-trip.** The verbatim source bytes never leave the skeleton.
  A surfaced renderable block stands in for the rendered body via a skeleton ref,
  or a **sub-skeleton**: verbatim segments interleaved with refs to translatable
  spans inside an otherwise-opaque payload. A surfaced comment's bytes are copied
  verbatim. An untranslated round-trip is byte-identical with the flag on and with it
  off. Translation of a surfaced *translatable* span splices in place; the
  surrounding structure is untouched.
- **Translation-skip.** A surfaced block carries `Translatable: false`, so the
  translation tools skip it by the same rule they always have
  ([Model and translation providers](model-providers.md)); the payload sent to a model is unchanged.
- **Parity.** The bridge has no notion of surfaced context, so a head-to-head with
  surfacing on would diverge by construction: the native stream would carry extra
  `Block`/`Data` parts the bridge never emits, and the canonical projection
  compares the `PartType` sequence and per-block `Translatable` flag. The parity
  contract is "same semantic config → same results" rather than "same
  defaults": the parity runner duck-types `interface{ SetExtractNonTranslatableContent(bool) }`
  on the reader's config and forces it **false** before reading, so the native
  stream matches the bridge. The roles and properties a surfaced block carries are
  additionally **parity-safe carriers** (the canonical projection excludes
  `SemanticRole`, `Properties`, `Annotations`, and the placeholder `Equiv`/`Disp`),
  but the flag rather than the projection is what keeps the surfaced *parts
  themselves* out of the head-to-head
  ([Parity with the Okapi Framework](../assurance/parity.md)).

The `SkeletonStore` also supports the **sub-skeleton** in its own right: verbatim
segments of an otherwise-opaque payload interleaved with refs to translatable
spans inside it. This is how translatable prose embedded in an opaque structure,
the natural-language text inside a Word equation, is translated while the
surrounding math is replayed byte-for-byte
([Math and equations](../multilingual/math-and-equations.md); see
[Skeleton Store](/contribute/implementation/engine/skeleton-store)).

### Reader-assigned identity {#reader-assigned-identity}

A reader mints each block's `ID` from what the format offers (an XLIFF unit id,
a key path, a positional name) and keeps it unique within the document through
`model.IDBuilder`: the first block to claim an id keeps it, a repeat is
separated with an ordinal (`id#2`), and the document's own spelling is recorded
under `PropDocumentID` so the writer can put it back. A container that delegates
a member to another reader (an archive entry, an embedded HTML string, an ODF
part) qualifies the member's ids with the child layer's id through
`model.QualifyMemberID`, joined by `MemberIDSeparator` (`_`), so two members'
`tu1` are two ids and the qualified id still satisfies an XLIFF `xs:NMTOKEN`.
These ids are file-local; how they become durable identity across reads is
[Identity](../foundations/identity.md).

### Editions a reader reads and a writer writes {#editions-a-reader-reads-and-a-writer-writes}

A block holds its content as peer editions
([the content model](../foundations/content-model.md)). A reader files the edition it
read under the zero edition key, the document's own edition, whatever language
`SourceLocale` names. A bilingual reader (XLIFF 1.2 and 2, PO, Qt TS, TMX,
xcstrings, CSV, KBF) also files each translation it reads under that
translation's key and marks it with `Block.MarkNative`, so `NativeEditions()`
lists the editions the file holds, the document's own first.

A writer writes the document's own edition, and the translation filed under the
locale its `SetLocale` names, which it reads through `TargetRuns` or
`TargetEdition`. Readers and writers reach editions only through the accessors
in `core/model` (`SetSourceRuns`, `SetTargetRuns`, `SetTargetEdition`,
`SourceRuns`, `TargetRuns`), and no format package indexes `Block.Editions`
directly. The file home (`core/change/filehome`,
[the change contract](the-change-contract.md)) chooses which edition a pass writes by
setting the writer's locale: empty for the document's own edition, the
edition's language for a translation in a bilingual file.

KBF, the content bundle, carries the editions themselves, each with its runs,
status, origin, score and derivation
([the bundle's editions](../../implementation/engine/format-registry.md#editions-in-kbf)); the
[content bundle reference](/reference/serialization/content-bundle) is the
normative schema.

### Deciding translatability {#deciding-translatability}

Which text belongs to the translator is decided once per family rather than per
reader. The markup readers (`markdown`, `mdx`) classify elements with the W3C
HTML5 translatability table in `core/translatability`, generated from the same
source the React i18n transform uses, so an element nobody has classified is a
container whose direct text is promoted rather than dropped: prose inside an
unfamiliar component is translated and reported, never lost in silence. XML
readers apply ITS 2.0 rules and local attributes through `core/its`. Text a
reader classifies as code (a code span, `<kbd>`, `<samp>`) stays a run marked
`NoTranslate` ([the content model](../foundations/content-model.md)), which every
translation path leaves untouched, and a span the model cannot take is skipped
and reported rather than costing the page its translation.

### Subfilters and nested layers {#subfilters-and-nested-layers}

Format readers can emit child Layers when they encounter embedded content in a
different format (HTML inside JSON, Markdown inside CSV). The child reader is
resolved via a `SubfilterResolver` injected by the `FormatRegistry`. The
mechanism is defined in [the content model](../foundations/content-model.md); format
readers implement `SubfilterAware` and declare patterns in their config.

### Implementing a new format {#implementing-a-new-format}

A new format is a package under `core/formats/<name>/` whose reader and writer
embed `BaseFormatReader` and `BaseFormatWriter`, populate every field of each
inline-code run, emit and consume the skeleton store, and register in
`formats.RegisterAll`. Each optional capability it declares (subfilters,
streaming, attribute and code writes, structural edits) comes with the matrix
cells that prove it
([the steps](/contribute/implementation/engine/implementing-formats#steps-at-a-glance)).

See [Implementing Formats](/contribute/implementation/engine/implementing-formats) for a
walkthrough, and
[Skeleton store and streaming](/contribute/implementation/engine/skeleton-store)
for the store's details.

## Consequences {#consequences}

- Format readers emit the same streaming Part protocol regardless of source
  format, so tools never need format-specific code.
- Format writers replay `Run.Data` verbatim
  ([the content model](../foundations/content-model.md)), so write-back fidelity is
  inherited from the content model.
- Built-in and plugin formats coexist in one registry; the pipeline treats them
  identically.
- The extension/priority/content cascade resolves most files without user
  configuration; ambiguous cases fall back to an explicit format flag.
- One skeleton store covers the full span of file formats from streaming text
  to zip-packaged markup, and the streaming markers give record-oriented formats
  bounded memory without changing anyone's output bytes.
- New formats plug in by adding a directory and registering in `RegisterAll`;
  no changes to the engine are needed.
- The three-way reader output policy serves ingestion and translation from one
  parse, and the inverted opt-out means a format that has not thought about the
  question still surfaces context.

## Related {#related}

- [The content model](../foundations/content-model.md): the Parts readers produce and writers consume; the Run model that drives write-back fidelity; the `SemanticRole` taxonomy
- [The processing engine](processing-engine.md): how readers and writers plug into the pipeline
- [The tool system](tool-system.md): the tools that sit between reader and writer
- [Flows and I/O binding](flows-and-io-binding.md): readers and writers as the `file` binding; other bindings feed the same stream
- [The plugin system](plugin-system.md): how plugin and bridge formats register
- [Math and equations](../multilingual/math-and-equations.md): the sub-skeleton inside an opaque payload
- [Parity](../assurance/parity.md): the "same semantic config → same results" contract and the parity-safe carriers
- [Identity](../foundations/identity.md): how reader-assigned ids become durable identity

## Implementation notes {#implementation-notes}

- [Implementing Formats](../../implementation/engine/implementing-formats.md): writing a reader and a writer, step by step
- [Skeleton store and streaming](../../implementation/engine/skeleton-store.md): the skeleton entry format, the wiring seam and the streaming protocol
- [The format registry, output chain and KBF editions](../../implementation/engine/format-registry.md): the registry API, package layout, output chain and KBF editions
- [Edit capabilities of the built-in writers](../../implementation/engine/writer-edit-capabilities.md): what each built-in writer writes and refuses, and the operations matrix
- [The comment layer (core/comment)](../../implementation/engine/comment-layer.md): the comment providers, directives and comment rewrites
- [Content-Fidelity Surfacing](../../implementation/engine/content-fidelity.md): surfacing non-translatable context in a format
- [Docx paragraph replay](../../implementation/engine/docx-paragraph-replay.md): replaying an unchanged WordprocessingML paragraph byte for byte

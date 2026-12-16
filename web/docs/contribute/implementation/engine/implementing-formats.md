---
sidebar_position: 1
title: Implementing Formats
description: "Step-by-step instructions for writing new neokapi format readers and writers, or migrating Okapi Java filters, including terminology mapping from Okapi to neokapi concepts."
keywords: [implementing formats, format reader, format writer, Okapi migration, DataFormatReader, neokapi]
architecture: ../../architecture/engine/format-system.md
---

# Implementing Formats

Implements [the format system](../../architecture/engine/format-system.md).

The steps for implementing a neokapi format reader and writer, or for porting an
Okapi filter.

:::note Canonical tutorial
For the end-to-end "add a format" walkthrough, follow
[Implementing a Format](/contribute/formats). This note focuses on the
skeleton-store, writer-fallback, and Okapi-porting internals that sit beneath
that tutorial. Maintainers: the maturity bar a format must clear is in
`docs/internals/format-maturity.md`, and the consolidated engine reference in
`docs/internals/format-engineering.md`.
:::

## Terminology Mapping from Okapi {#terminology-mapping-from-okapi}

| Okapi (Java)                      | neokapi (Go)               |
| --------------------------------- | -------------------------- |
| Filter                            | DataFormat (Reader/Writer) |
| Step                              | Tool                       |
| Pipeline                          | Flow                       |
| PipelineDriver                    | Executor                   |
| Event                             | Part                       |
| TextUnit                          | Block                      |
| TextFragment                      | Run sequence (`[]Run`)     |
| Code                              | Run                        |
| StartDocument / EndDocument       | Layer (root)               |
| StartSubDocument / StartSubFilter | Child Layer                |

## File Structure {#file-structure}

Create a package under `core/formats/<name>/` with three files:

```
core/formats/<name>/
├── config.go       # Config struct with Reset(), Validate(), ApplyMap()
├── reader.go       # DataFormatReader implementation
├── writer.go       # DataFormatWriter implementation
├── reader_test.go  # Reader tests
├── writer_test.go  # Writer or roundtrip tests
└── testdata/       # Test input files
```

## Config {#config}

Every format has a `Config` struct implementing `format.DataFormatConfig`:

```go
type Config struct {
    // Format-specific options...
    // Use compiled regex caches for regex-based config (see json/config.go).
}

func (c *Config) FormatName() string { return "<name>" }

func (c *Config) Reset() {
    *c = Config{
        // Set defaults here. Use zero values intentionally:
        // bool defaults to false, so use "nonFoo" naming when
        // you want the default behavior to be "foo".
    }
}

func (c *Config) Validate() error {
    // Return non-nil error for invalid combinations.
    return nil
}

// ApplyMap applies config values from a generic map (used by CLI/presets).
func (c *Config) ApplyMap(values map[string]any) error {
    for key, val := range values {
        switch key {
        case "someOption":
            // type-assert and assign
        default:
            return fmt.Errorf("<name>: unknown parameter: %s", key)
        }
    }
    return nil
}
```

**Reference**: `core/formats/json/config.go` (complex config with regex caches),
`core/formats/plaintext/config.go` (minimal config).

## Reader {#reader}

Embed `format.BaseFormatReader` and implement `format.DataFormatReader`:

```go
type Reader struct {
    format.BaseFormatReader
    cfg           *Config
    skeletonStore *format.SkeletonStore
    skelBuf       bytes.Buffer // coalescing buffer for skeleton text
}

var _ format.SkeletonStoreEmitter = (*Reader)(nil)

func NewReader() *Reader {
    cfg := &Config{}
    cfg.Reset()
    return &Reader{
        BaseFormatReader: format.BaseFormatReader{
            FormatName:        "<name>",
            FormatDisplayName: "<Display Name>",
            FormatMimeType:    "application/<name>",
            FormatExtensions:  []string{".<ext>"},
            Cfg:               cfg,
        },
        cfg: cfg,
    }
}

func (r *Reader) SetSkeletonStore(store *format.SkeletonStore) {
    r.skeletonStore = store
}
```

`BaseFormatReader` supplies `Name`/`DisplayName`/`Config`/`SetConfig`. You must
still implement the three methods it does **not** provide: `Signature`, `Open`,
and `Close`:

```go
func (r *Reader) Signature() format.FormatSignature {
    return format.FormatSignature{
        MIMETypes:  []string{"application/<name>"},
        Extensions: []string{".<ext>"},
    }
}

// Open validates and stashes the document; it does NOT parse. Parse errors are
// surfaced on the channel in Read (as PartResult.Error), never returned here.
func (r *Reader) Open(ctx context.Context, doc *model.RawDocument) error {
    if doc == nil || doc.Reader == nil {
        return errors.New("<name>: nil document or reader")
    }
    r.Doc = doc
    return nil
}

func (r *Reader) Close() error {
    if r.Doc != nil && r.Doc.Reader != nil {
        return r.Doc.Reader.Close()
    }
    return nil
}
```

### Read Method Pattern {#read-method-pattern}

The `Read` method opens a goroutine that sends `model.PartResult` values on a
channel. It must emit `PartLayerStart` first, then blocks/data, then
`PartLayerEnd`:

```go
func (r *Reader) Read(ctx context.Context) <-chan model.PartResult {
    ch := make(chan model.PartResult, 64)
    go func() {
        defer close(ch)
        r.readContent(ctx, ch)
    }()
    return ch
}

func (r *Reader) readContent(ctx context.Context, ch chan<- model.PartResult) {
    // 1. Emit PartLayerStart
    layer := &model.Layer{
        ID:     "doc",
        Name:   filepath.Base(r.Doc.URI),
        Format: "<name>",
        Locale: r.Doc.SourceLocale,
    }
    ch <- model.PartResult{Part: &model.Part{
        Type:     model.PartLayerStart,
        Resource: layer,
    }}

    // 2. Parse input, emit blocks and data
    //    (see Skeleton Store Integration below)

    // 3. Flush skeleton store
    r.skelFlush()
    if r.skeletonStore != nil {
        if err := r.skeletonStore.Flush(); err != nil {
            ch <- model.PartResult{Error: fmt.Errorf("<name>: flush skeleton: %w", err)}
            return
        }
    }

    // 4. Emit PartLayerEnd
    ch <- model.PartResult{Part: &model.Part{
        Type:     model.PartLayerEnd,
        Resource: layer,
    }}
}
```

### Block Creation {#block-creation}

```go
block := model.NewBlock(blockID, sourceText)
block.Name = blockName
block.Properties["<format>.keypath"] = keyPath // format-specific metadata

ch <- model.PartResult{Part: &model.Part{
    Type:     model.PartBlock,
    Resource: block,
}}
```

### Editions {#editions}

`model.NewBlock` files the text as the edition the block was read in, under the
zero edition key, whatever language the document turns out to be in. A
bilingual format (XLIFF, PO, TMX, a CSV with a target column) files each
translation it reads under that translation's key and marks it as held by the
document, so the block's `NativeEditions()` say what the file holds:

```go
block.SetTargetText(targetLocale, target)       // or SetTargetRuns / SetTargetEdition
block.MarkNative(model.Variant(targetLocale))
```

The writer writes the edition the block was read in, and, for the locale its
`SetLocale` names, the translation it reads with `block.TargetRuns(locale)` or
`block.TargetEdition(locale)`. Reach editions only through these accessors in
`core/model`; a format never indexes `Block.Editions` itself. The file home
picks which edition a pass writes by the locale it sets on the writer
([the format system](/contribute/architecture/engine/format-system)).

### Subfilter Support {#subfilter-support}

If the format can contain embedded content (e.g., HTML strings inside JSON),
implement `format.SubfilterAware`:

```go
var _ format.SubfilterAware = (*Reader)(nil)

func (r *Reader) SetSubfilterResolver(resolver format.SubfilterResolver) {
    r.resolver = resolver
}
```

When encountering embedded content, create a child layer:

```go
subReader, err := r.resolver.ResolveReader(subFormatName)
// Open subReader with the embedded content as a RawDocument
// Emit PartLayerStart for child, forward sub-parts, emit PartLayerEnd
```

Three obligations come with a child layer, and each is a way the translated
child silently fails to reach the file when it is skipped.

**Write a skeleton ref for it.** A delegated span is a range like any other
block's: emit `layer:<id>` where the member's bytes were. A reader that emits
the child layer and no ref produces a translated sub-document that the writer
then drops: the exit code is 0, the file is written, and the work is only in
the store, so a later merge reports it done.

**Delegate what the format actually is.** Sub-filtering is for content in
*another* format (HTML inside a JSON string, XHTML in an EPUB spine). Handing a
format its own markup to a generic reader of the same family discards the
format's extraction rules and its config along with them, and there is nothing
the writer side can do to repair that. Upstream Okapi draws the same line:
`OpenOfficeFilter` dispatches each stream of an ODF package to its own
`ODFFilter`, never to `okf_xml`.

**Put the child back in the carrier it came out of.** The sub-reader is handed
*decoded* content, so how the parent spelled it is not recoverable from the
child's output. Record the carrier on the child layer as the reader reads it and
have the writer honour it: for XML, a CDATA section returns as a CDATA section
with its delimiters left in the skeleton and the child written between them
verbatim, and escaped character data returns escaped. XML 1.0 §2.7 makes the
two the same content, so converting either into the other would rewrite every
such element for nothing; §2.4 makes the escaping obligatory for the second, or
the markup the sub-reader handed back closes the element it sits in. Okapi
encodes exactly this distinction in the parent encoder it hands the sub-filter:
`null` for a CDATA subfilter ("we don't encode cdata") and an `XMLEncoder` for
a PCDATA one (`AbstractMarkupFilter.handleCdataSection` /
`handleAttributeSubfiltering`).

A member nothing translated should go back as the member. The sub-writer
serializes from the content model, so putting an untouched member through it
rewrites markup no run had reason to change, which is why the EPUB writer
splices into the entry's original bytes and the XML writer returns the member's
own content when no block in the child layer holds a target.

## Writer {#writer}

Embed `format.BaseFormatWriter` and implement `format.DataFormatWriter`:

```go
type Writer struct {
    format.BaseFormatWriter
    cfg           *Config
    skeletonStore *format.SkeletonStore
}

var _ format.SkeletonStoreConsumer = (*Writer)(nil)

func NewWriter() *Writer {
    cfg := &Config{}
    cfg.Reset()
    return &Writer{
        BaseFormatWriter: format.BaseFormatWriter{FormatName: "<name>"},
        cfg:              cfg,
    }
}

func (w *Writer) SetSkeletonStore(store *format.SkeletonStore) {
    w.skeletonStore = store
}
```

### Write Method Pattern {#write-method-pattern}

The writer collects all blocks from the channel, then reconstructs the
document. It should support a fallback chain:

```go
func (w *Writer) Write(ctx context.Context, parts <-chan *model.Part) error {
    blocksByID := make(map[string]*model.Block)

    // 1. Drain channel, collect blocks
    for {
        select {
        case <-ctx.Done():
            return ctx.Err()
        case part, ok := <-parts:
            if !ok {
                goto done
            }
            if part.Type == model.PartBlock {
                if block, ok := part.Resource.(*model.Block); ok {
                    blocksByID[block.ID] = block
                }
            }
        }
    }

done:
    // 2. Reconstruct using fallback chain
    if w.skeletonStore != nil {
        return w.writeFromSkeleton(w.skeletonStore, blocksByID)
    }
    return w.writeFromBlocks(blocksByID) // fallback
}
```

### Skeleton Store Reconstruction {#skeleton-store-reconstruction}

```go
func (w *Writer) writeFromSkeleton(
    store *format.SkeletonStore,
    blocks map[string]*model.Block,
) error {
    for {
        entry, err := store.Next()
        if err == io.EOF {
            break
        }
        if err != nil {
            return fmt.Errorf("<name> writer: read skeleton: %w", err)
        }
        switch entry.Type {
        case format.SkeletonText:
            if _, err := w.Output.Write(entry.Data); err != nil {
                return err
            }
        case format.SkeletonRef:
            refID := string(entry.Data)
            if block, ok := blocks[refID]; ok {
                text := w.encodeValue(block) // format-specific encoding
                if _, err := io.WriteString(w.Output, text); err != nil {
                    return err
                }
            }
        }
    }
    return nil
}
```

### Write-side post-processing: the no-regex convention {#write-side-post-processing-the-no-regex-convention}

A format writer MUST NOT regex- or byte-rewrite its already-serialized
output to compensate for a modeling gap. That post-processing is brittle
(it pattern-matches serialized markup), couples to emission ordering, and
hides the fact that the model is missing a primitive. The unified pattern
that every writer follows instead:

1. **Skeleton-store emission.** The reader stores non-translatable bytes
   verbatim; the writer replays them and splices only translated slots, so
   the writer introduces no structural divergence to "fix up" afterward.
2. **Symmetric compare-time canonicalization.** Cosmetic differences between
   two writers (attribute order, namespace decls, self-closing vs
   open/close, insignificant whitespace) are cancelled by the shared
   `XMLCanonical` normalizer (okapi-bridge `parity/roundtrip/normalizers.go`), applied
   to **both** `got` and `ref`. Reaching the `canon` tier rather than `byte` is
   the norm and is sufficient.
3. **Structural merges as canonicalization, not write-side rewriting.**
   "Merge adjacent equivalent elements" belongs in the normalizer (applied
   symmetrically to both sides), not in the writer (applied to one side via
   regex). idml's `MergeAdjacentCSRs` is the template.

Per-value **escaping of text content before its first emission** (backslash
/ quote / newline / delimiter encoding) is not post-processing and is fine.

**The one sanctioned exception** is faithfully reproducing a transform that
Okapi *itself* performs on bytes the reader captured opaquely, where no
symmetric normalizer can reach. openxml's DrawingML default-run hoist
(`optimiseDMLBlockProperties` in `dml_style_optimization.go`) is the current
template: the WML reader captures the entire `<w:drawing>` payload as opaque
XML and replays it verbatim, so the only place to mirror Okapi's
`StyleOptimisation.Default` hoist of common `<a:rPr>` into `<a:pPr><a:defRPr>`
is an always-on post-skeleton flush. This is reproduction, not compensation:
the reference output already contains the hoist, and because the payload is
opaque to the comparator it cannot be cancelled on both sides. A writer that
keeps such a transform MUST document the Okapi class/method it mirrors, so a
reader can tell reproduction from compensation.

> The WordprocessingML side does not qualify: native is faithful and emits
> source `<w:rPr>` inline with no synthesised paragraph styles. Equivalence
> with Okapi's compact `pStyle` output is proved by an effective-rPr normalizer
> in the parity comparator, never by a write-side post-pass.

Formats that follow this convention: html (the `lang` attribute retargeted
through the typed `SkeletonLang` entry in skeleton mode and structurally on the
DOM in re-parse mode) and openxml (structural `<w:r>` envelope emission and
byte-splice run merges). When a structural
fix is genuinely impractical, prefer a documented `div`-tier divergence or a
tracked follow-up issue over a new write-side regex.

## Skeleton Store Integration {#skeleton-store-integration}

The SkeletonStore (`core/format/skeleton.go`) enables byte-exact roundtrip of
documents. The reader writes skeleton entries as it parses; the writer reads
them to reconstruct the output. Tools in between only see blocks; they never
touch the skeleton.

See [Skeleton Store](/contribute/implementation/engine/skeleton-store) for binary format and API
details.

### Reader Side: Coalescing Buffer Pattern {#reader-side-coalescing-buffer-pattern}

Do NOT write one skeleton entry per token. Use a `bytes.Buffer` to accumulate
the skeleton text between block references, then flush before each ref:

```go
// skelText appends text to the coalescing buffer.
func (r *Reader) skelText(s string) {
    if r.skeletonStore != nil {
        r.skelBuf.WriteString(s)
    }
}

// skelRef flushes accumulated text, then writes a block reference.
func (r *Reader) skelRef(id string) {
    if r.skeletonStore != nil {
        if r.skelBuf.Len() > 0 {
            r.skeletonStore.WriteText(r.skelBuf.Bytes())
            r.skelBuf.Reset()
        }
        r.skeletonStore.WriteRef(id)
    }
}

// skelFlush writes any remaining buffered text.
func (r *Reader) skelFlush() {
    if r.skeletonStore != nil && r.skelBuf.Len() > 0 {
        r.skeletonStore.WriteText(r.skelBuf.Bytes())
        r.skelBuf.Reset()
    }
}
```

This reduces skeleton entries from ~N (one per token) to ~2B+1 (where B is the
number of translatable blocks). For example, a JSON file with 50 strings
produces ~101 entries instead of ~10,000.

### What Goes Where {#what-goes-where}

| Content                                           | Skeleton             | Block / Data                                  |
| ------------------------------------------------- | -------------------- | --------------------------------------------- |
| Structural tokens (`\{`, `}`, `[`, `]`, `,`, `:`) | Text                 | --                                            |
| Whitespace, formatting                            | Text                 | --                                            |
| Object keys                                       | Text                 | --                                            |
| Translatable string values                        | Ref (block ID)       | Source text                                   |
| Non-translatable contextual values (code, captions, formulas, do-not-translate, config-excluded) | Ref (block ID) | `Block{Translatable:false}` + `SemanticRole` |
| Comments / non-content metadata                   | Text or Ref          | `Data` (`PartData`) or a `NoteAnnotation`     |
| Embedded/subfiltered content                      | Ref (`layer:<path>`) | Child layer                                   |

The last two rows are the **content-fidelity surfacing** convention
([the format system](/contribute/architecture/engine/format-system), default-ON
per-format opt-out `extractNonTranslatableContent`): contextual non-translatable
content is surfaced for LLM/RAG ingestion instead of being buried in skeleton.
The body still rides a skeleton **Ref** so the round-trip stays byte-exact and
the writer re-emits it from the (non-translatable) block; MT skips it because
`Translatable` is false. With the flag off, these rows collapse back to plain
skeleton `Text`, which the configuration parity pins
([Parity with the Okapi Framework](/contribute/architecture/assurance/parity)). See
[Content-Fidelity Surfacing](/contribute/implementation/engine/content-fidelity) for the
implementation recipe. Translatable prose embedded *inside* an opaque payload
(e.g. `<m:nor/>` text in a Word equation) uses the **sub-skeleton** pattern
([Skeleton Store](/contribute/implementation/engine/skeleton-store)).

The skeleton ref replaces the **entire encoded value** (e.g., including JSON
quotes), and the writer is responsible for re-encoding the block text in the
format's encoding (e.g., JSON string escaping).

### Writer Fallback Chain {#writer-fallback-chain}

Always implement a fallback for when no skeleton store is wired (e.g., when
the format is used outside the flow executor):

1. **Skeleton store**: byte-exact reconstruction (preferred)
2. **Re-parse original**: re-tokenize from saved original content, substitute
   blocks by path (good fidelity, requires holding original in memory)
3. **Build from blocks**: reconstruct from blocks alone (lowest fidelity,
   always works)

The JSON and HTML writers implement all three. Simpler formats may only need
skeleton + build-from-blocks.

### Edit Capabilities {#edit-capabilities}

A writer that can write a changed attribute of an inline code implements
`format.AttrWriter`; one that can write a new paired code of a vocabulary type
implements `format.CodeSynthesizer` (`core/format/editcaps.go`). One that can
add or remove a whole block implements `format.StructureEditor`
(`core/format/structural.go`), and format-specific operations are a
`format.NativeEditor`. The registry probes all four at registration into
`FormatInfo.EditCapabilities`, and the change
service passes the writer to `change.ApplyBlock` through
`change.WriterCapabilities`, so `set_attribute`, `mark` and a new code in a
`runs` payload apply exactly where the writer declares them.

- `WriteAttr(seq, at, name, value)` returns a copy of `seq` with the code at
  `at` respelled: the value inside its native data, escaped for its context
  (an HTML or XML attribute's quotes, a Markdown link destination), and the
  code's `Attrs` as the reader reads them from the new data. It keeps the
  number and order of runs, which the applier checks, and every other byte;
  the Markdown writer edits the closing `](dest)` run, or the title's opening
  run when the link has a title. `format.ParseStartTag` locates an attribute in
  an HTML or XML start tag. An attribute whose value the reader reads as an
  instruction (XML's `xml:lang` or `its:translate`) is one the reader leaves
  out of `Attrs`, and `WriteAttr` refuses it.
- `SynthesizeCode(site)` returns both halves of a new code as the reader would
  read them back: type, subtype, native data, attributes, the vocabulary's
  display and constraints. Take the spelling from the format's projection of
  the vocabulary (`htmlInlineTag`, `mdInlineTag`), so a new code and a
  cross-format export spell a type alike. `site` names the block, the codes the
  new one sits inside, and the runs before, inside and after it, so the writer
  can refuse a place its syntax cannot carry (a link inside a link, emphasis
  CommonMark would not open). Markup outside the block's runs that affects the
  result has to be passed to the writer through the block: the HTML reader records an
  `a` or `button` around the block as a property. Where the syntax is
  context-sensitive, parse the markup in place with the reader's parser and
  refuse unless it reads back as the code over the range, as the Markdown
  writer does.
- Return an error whose message gives the reason for anything else. The
  applier refuses the operation as `unsupported` with that message.

Add the cells that prove each declaration to `capabilityMatrix()` in
`core/formats/opsmatrix_capabilities_test.go`: a fixture, the block, the
operation, and the one change it makes to the bytes. A cell writes the document
and reads it back; `TestCapabilityMatrixCoversEveryDeclaration` fails when a
declaration has no cell, and a wildcard attribute declaration needs passing
cells on two attributes and a refusal cell. Declare refusals as cells too, with
the reason, and give the fixtures the contexts that change how markup reads
(text wrapped over lines, a backslash, a character the syntax treats as
markup), so a cell shows the bytes around the edit stay as written.

A `StructureEditor` declaration is proved the same way in the structural
operations matrix (`core/formats/opsmatrix_structural_test.go`), which fails
while a declared operation has no passing cell.

### Content the Format Does Not Keep {#content-the-format-does-not-keep}

Some formats keep less of a block's content than its runs hold. A Markdown
paragraph holds no white space at its ends: written with a space after its last
word, it reads back without one. A writer for such a format implements
`format.ContentKeeper` (`core/format/kept.go`):

- `KeptRuns(block, runs)` returns the part of `runs` the format keeps when they
  are the content of `block`. Decide by the block the reader read, as the
  Markdown writer trims a paragraph and returns a code block whole.
- Content the reader gave is content the format keeps, so `KeptRuns` returns it
  as it is.
- `format.TrimRunEdges` trims characters from the ends of the content and stops
  at an inline code.

The change service uses the declaration for an edit to content a file of the
format holds. When the edit, as the format keeps it, is the content the file
holds, the edit is unchanged and nothing is written. Without the declaration
the service takes a write that leaves the file's bytes as they were for a
dropped change and refuses it, on every attempt.

The kept-content cells of the operations matrix
(`core/formats/opsmatrix_kept_test.go`) add a space or a line break at an end of
each block of the format's fixture in turn, write the document and read it back.
A block holds when it reads back whole or as `KeptRuns` gives it. Give the
fixture a block of every kind the format reads. A kind that does not hold is
named in the fixture's `unkept` map with the way it fails, the reason and the
issue that tracks it. The ways are: the writer refuses the document, the
written document does not read, the block reads back without the edge, and the
block reads back as other content. An entry covers only the way it names, so a
block that starts to fail another way fails the matrix. The matrix also fails
once no block fails the way an entry names, so the map only gets shorter.

### Refusing one block {#refusing-one-block}

Some content a format cannot hold and a writer cannot leave out: a line break
inside a value that is one line, a character XML has no way to write. The
writer returns `format.RefuseBlock(format, locale, block, reason)` from
`Write` (`core/format/refusal.go`). The error names the block and the
edition, the locale being empty for the source. A writer that can, writes
nothing before it has checked that every block can be written. What a streaming writer
had written by then is no document, and the caller discards it.

The file home reads that error with `format.AsBlockRefusal`. It refuses the
operation that changed that edition of the block as `unsupported`, with the
writer's reason, and the other operations of the change set are not applied.
The caller can send them again without the refused one, as a pull does. Any
other error from `Write` is a file that could not be written, and so is the
refusal of a block the change set did not change. Return a plain error only
for what concerns the whole document.

## Registration {#registration}

Register the format in `core/formats/register.go`:

```go
import <name>fmt "github.com/neokapi/neokapi/core/formats/<name>"

// In RegisterAll(reg *registry.FormatRegistry, opts ...RegisterOptions):
// RegisterReader takes (name, factory, FormatSignature, displayName).
reg.RegisterReader("<name>",
    func() format.DataFormatReader { return <name>fmt.NewReader() },
    format.FormatSignature{
        MIMETypes:  []string{"application/<name>"},
        Extensions: []string{".<ext>"},
    }, "<Display Name>")
reg.RegisterWriter("<name>", func() format.DataFormatWriter { return <name>fmt.NewWriter() })
```

Use an import alias if the package name conflicts with a Go builtin (e.g.,
`xmlfmt`, `csvfmt`).

## Testing {#testing}

### Test Patterns {#test-patterns}

Use `github.com/stretchr/testify` (assert/require). Table-driven tests are
the standard pattern. Place test data in a `testdata/` subdirectory.

#### Roundtrip Test (byte-exact) {#roundtrip-test-byte-exact}

Read a file, pass blocks through unchanged, write output, compare:

```go
func roundtrip(t *testing.T, input string) string {
    t.Helper()
    reader := NewReader()
    writer := NewWriter()
    // Open reader with input, drain parts, feed to writer
    // Assert output == input (byte-exact)
}
```

#### Skeleton Roundtrip Test {#skeleton-roundtrip-test}

Same as roundtrip but with a SkeletonStore wired between reader and writer:

```go
func roundtripWithSkeleton(t *testing.T, input string) string {
    t.Helper()
    reader := NewReader()
    writer := NewWriter()
    store, err := format.NewSkeletonStore()
    require.NoError(t, err)
    defer store.Close()
    reader.SetSkeletonStore(store)
    writer.SetSkeletonStore(store)
    // Open reader, drain parts, flush store, feed blocks to writer
    // Assert output == input (byte-exact)
}
```

#### Translation Roundtrip Test {#translation-roundtrip-test}

Read, modify block targets, write, verify translated values appear:

```go
func TestTranslation(t *testing.T) {
    // Read input
    // Set a target edition on each block (SetTargetRuns)
    // Write with skeleton store
    // Verify output has translated values in correct positions
}
```

### What to Test {#what-to-test}

- **Byte-exact roundtrip**: Input == output when no translation is applied
- **Skeleton byte-exact roundtrip**: Same, but with SkeletonStore wired
- **Translation roundtrip**: Translated text appears at correct positions
- **Whitespace/formatting preservation**: Indentation, trailing newlines,
  comments (if the format supports them)
- **Config variations**: Each config option with representative inputs
- **Edge cases**: Empty files, Unicode, escape sequences, nested structures
- **Subfilter roundtrip**: Embedded content survives extraction and
  reconstruction

### Porting Okapi Tests {#porting-okapi-tests}

When migrating an Okapi filter, port its test inventory:

1. Find the Okapi filter's test class (e.g., `JSONFilterTest.java`)
2. Copy test input files to `testdata/`
3. Create table-driven tests mapping to each Okapi test case
4. Convert Java assertions to Go assert/require calls
5. The Okapi gold files (`.gold` suffix) become expected outputs

Okapi test patterns map to neokapi as:

| Okapi Pattern                   | neokapi Equivalent                                        |
| ------------------------------- | --------------------------------------------------------- |
| `testRoundTrip(input)`          | `roundtrip(t, input)` / `roundtripWithSkeleton(t, input)` |
| `testExtraction(input, events)` | Read + assert block count, text, properties               |
| `testOutput(input, gold)`       | Read + write + compare against expected output            |
| `testDoubleExtraction(input)`   | Read, write, read again, compare blocks                   |

## Reference Implementations {#reference-implementations}

| Format                                      | Best for learning                                        | Key patterns                                                                 |
| ------------------------------------------- | -------------------------------------------------------- | ---------------------------------------------------------------------------- |
| **JSON** (`core/formats/json/`)             | Key-value formats, regex-based config, subfilter support | Token walking, coalescing skeleton, 3-mode writer fallback, extensive config |
| **HTML** (`core/formats/html/`)             | Markup/streaming formats, tokenizer-based parsing        | Tokenizer dispatch, inline spans, per-block skeletons (`model.Block.Skeleton`) |
| **Plaintext** (`core/formats/plaintext/`)   | Minimal format, starting point                           | Simplest possible reader/writer                                              |
| **XLIFF** (`core/formats/xliff/`)           | Bilingual exchange formats                               | SkeletonStore (coalescing buffer in reader, `writeFromSkeleton` in writer), segment/target handling |
| **Properties** (`core/formats/properties/`) | Line-oriented key-value formats                          | Line parsing, escape handling                                                |

## Checklist {#checklist}

Before submitting a new format:

- [ ] `config.go`, Config with `Reset()`, `Validate()`, `ApplyMap()`
- [ ] `reader.go`, Embeds `BaseFormatReader`, implements `SkeletonStoreEmitter`
- [ ] `writer.go`, Embeds `BaseFormatWriter`, implements `SkeletonStoreConsumer`
- [ ] Reader emits `PartLayerStart` → blocks/data → `PartLayerEnd`
- [ ] Skeleton store: coalescing buffer in reader, `writeFromSkeleton` in writer
- [ ] Writer fallback chain (skeleton → re-parse or build-from-blocks)
- [ ] A bilingual reader marks each translation it files with `MarkNative`
- [ ] Any `AttrWriter` or `CodeSynthesizer` declaration has capability-matrix cells
- [ ] Any `StructureEditor` declaration has structural-matrix cells
- [ ] The kept-content cells hold, with a `ContentKeeper` for content the format does not keep
- [ ] No write-side regex/byte post-processing of serialized output (see [the no-regex convention](#write-side-post-processing-the-no-regex-convention)); any Okapi-reproduction exception documents the mirrored class/method
- [ ] Registered in `core/formats/register.go`
- [ ] Byte-exact roundtrip tests (with and without skeleton store)
- [ ] Translation roundtrip tests
- [ ] Config option tests
- [ ] `go test ./core/formats/<name>/...` passes
- [ ] `make lint` passes

## Steps at a glance {#steps-at-a-glance}

1. Create `core/formats/<name>/` with `reader.go`, `writer.go`, and `config.go`.
2. Implement `DataFormatReader` by embedding `BaseFormatReader` and providing the
   format-specific parse logic.
3. Implement `DataFormatWriter` by embedding `BaseFormatWriter` and providing the
   format-specific serialize logic.
4. Populate every field on each inline-code run for any inline markup: `ID`,
   `Type`/`SubType`, `Data`, `Disp`, `Equiv`, `Constraints`
   ([the content model](../../architecture/foundations/content-model.md)).
5. Emit and consume the skeleton store (`SkeletonStoreEmitter` /
   `SkeletonStoreConsumer`), assign ids through `model.IDBuilder`, and declare
   the streaming markers if the reader and writer can both honour them.
6. Register the reader and writer factories in `formats.RegisterAll`
   (`core/formats/register.go`).
7. If the format can host embedded content, implement `SubfilterAware` and accept
   `Subfilters []SubfilterMapping` in the config.
8. If the writer can write a changed attribute or a new inline code, implement
   `AttrWriter` or `CodeSynthesizer` and add the cells that prove each
   declaration to the operations matrix.
9. If a block's shell is small enough to write on its own, as a catalog's key
   and value are, implement `StructureEditor` and add the format's cells to the
   structural operations matrix (`core/formats/opsmatrix_structural_test.go`),
   which fails while a declaration has no passing cell.

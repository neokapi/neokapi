---
id: document-structure-tiers
sidebar_position: 8
title: "Document structure tiers"
description: "When a format has no reliable logical structure, a tiered model recovers it: the document's own tags where they exist, geometric inference otherwise, and an ML layout tier above both. PDFium reads PDF out-of-core, through a native plugin and a browser WASM bridge."
keywords: [neokapi, architecture decision, document structure, PDF, PDFium, geometry, glyphs, tagged structure, table detection, WebAssembly, plugin]
---

# Document structure tiers

## Summary {#summary}

Some formats mark up their logical structure, and some only imply it. When a
format marks up headings, paragraphs and tables, the reader reads that markup.
When it does not, as with PDF, a **tiered model** recovers the structure. The
tiers, from most to least authoritative, are:

1. The document's own tagged structure tree, where it exists.
2. Geometric inference from positions, otherwise.
3. An ML layout model above both, for what geometry cannot reach.

Each tier falls back cleanly to the one below, so a document always parses.

[PDFium](https://pdfium.googlesource.com/pdfium/) reads PDF **out-of-core**,
through two backends that share the logic that produces content:

- **Native**: `kapi-pdfium`, a first-party Mode-C plugin
  ([the plugin system](plugin-system.md)). It links PDFium via cgo and runs as
  an isolated daemon. If a malformed PDF crashes it, only the subprocess dies
  and `kapi` keeps running.
- **Browser**: a `WasmReader` (build-tagged `js`) that bridges Go-WASM to a
  PDFium **WebAssembly** module loaded by the web app. The in-browser Lab gets
  the same extraction without a server.

Both emit the same `Part` stream. It contains positioned text Blocks, each with
a `GeometryAnnotation` (bounding box, and optionally per-glyph boxes). A shared
algorithm groups them into lines, and the tiers recover the structure. PDFium
is the only PDF path on every platform.

## Context {#context}

A faithful PDF reader needs more than byte extraction. PDFs encode text with
font-program glyph indices (CID/Type0, common for CJK), and a naive scanner
garbles them. Correct extraction requires a real font and encoding engine.
PDFium is that engine. But it is a large C++ codebase, and the framework must
contain two consequences:

- **Native weight.** Linking PDFium via cgo prevents pure-Go cross-compilation.
  It also makes every `kapi` install larger, for a capability that many
  invocations never use. The Okapi bridge and the ML segmenter are isolated for
  the same reason ([Segmentation](../multilingual/segmentation.md)). PDF
  support is therefore in a plugin and not in the framework.
- **Crash surface.** Malformed PDFs are a common cause of parser crashes.
  Running the reader in a subprocess daemon keeps a crash inside that process.

Beyond text, the visual editor
([the visual editor data model](../surfaces/visual-editor.md)) and the browser
Lab need the **position on the page** of each text fragment. Downstream
processing needs **document structure**: which lines are headings, and which
blocks form a table. With this, a translated document can be reflowed, and
table cells are translated as cells. PDF does not provide this information
consistently. Some PDFs are *tagged* with an explicit logical structure tree.
Most are not, and their structure must be inferred from geometry.

## Decision {#decision}

### Two backends with one content contract {#two-backends-one-content-contract}

A build split registers PDF reading, so each target gets the right backend and
the framework core contains no PDFium code. The browser build registers a
read-only `WasmReader` with no writer. Editing tools therefore fail cleanly
and do not overwrite the document with extracted text. Native builds have
**no** in-core PDF reader. At runtime, only the installed `kapi-pdfium` plugin
provides the `pdf` format. Without the plugin, kapi returns an actionable
"install the plugin" error. The native plugin is its own Go module, outside the
workspace, so its cgo and PDFium dependencies never enter another module's
build graph
([the build split and the plugin's layout](../../implementation/engine/pdf-reader.md#the-build-split)).

Both backends produce the same `Part` stream: a document `Layer`, per-page
`Layer`s, and Blocks. They share two pieces of framework logic, so native and
browser results match:

- **`core/formats/pdf.GroupRuns`** merges PDFium's per-rect fragments into
  line-level runs. PDFium emits a new rect at every font or style change in
  the middle of a line. `GroupRuns` splits only at large horizontal gaps,
  which mark a column or cell boundary. Without it, a styled or isolated glyph
  becomes a one-character Block.
- **`core/structure.Analyze` / `core/structure.ToParts`** infer tier-2
  structure.

### Two extraction modes {#two-extraction-modes}

The reader has two levels of detail. The `geometry` config flag selects one
(`formats/pdf/schema.json`):

- **Fast path** (`geometry=false`, the default): one plain-text Block per
  page. It makes the fewest allocations and does no positional work. Use it
  for batch text operations such as word counts, memory leverage and the
  toolbox utilities ([Toolbox utilities](../surfaces/toolbox.md)).
- **Geometry path** (`geometry=true`): one Block per positioned text run, each
  with a `GeometryAnnotation`. With `glyphs=true` (which implies geometry),
  each Block also has per-character boxes for character-precise highlighting.

In both modes, the reader maps the PDF **Info dictionary** onto the content
model through the shared `core/docmeta` helper. `Title`, `Subject` and
`Keywords` become translatable Blocks on the metadata plane. `Author`,
`Creator`, `Producer`, `CreationDate` and `ModDate` are recorded as
`pdf:`-namespaced properties on the document layer. They are never translated
and are kept for inspection. The image reader uses the same metadata
mechanism
([Metadata in other languages](../multilingual/metadata-i18n.md)).

### Geometry model and coordinate flip {#geometry-model-and-coordinate-flip}

PDFium reports boxes in PDF user space. There the origin is at the
**bottom-left** and Y increases upward. neokapi's content and editor model use
a **top-left** origin, where Y increases downward, as screens and most
document coordinate systems do. The reader flips every box once, at
extraction, when the page height is known:
`Y_top-left = pageHeight − Y_upper`. The flip is the same at all three places
it runs: the native fast and geometry reader, the native tagged-tree reader,
and the browser bridge. Each one sets `Origin: "top-left"`, or
`"bottom-left"` when the page height is unavailable. `GeometryAnnotation`
contains the page number, the union bounding box, the origin, and the optional
per-glyph boxes (text plus box per character).

### Structure tiers {#structure-tiers}

Three tiers recover document structure. They are listed from most to least
authoritative:

| Tier | Source | Where it runs | Authority |
|---|---|---|---|
| **1: Tagged struct tree** | The document's own logical structure tree (Document › H1 › P › Table › TR › TH/TD …) | Native plugin only | Authoritative: the author's own tags |
| **2: Geometric inference** | Block positions: row clustering, column alignment, relative line height | Native **and** browser | Heuristic |
| **3: ML layout** | A vision model over the rendered page | Native plugin + host | Heuristic, highest recall |

**Tier 1** reads a tagged PDF's structure tree directly and maps its elements
onto the content model. `Table` becomes a table group of rows and cells (TH →
header, TD → cell). `H1`–`H6` become headings. `P` and related elements
become paragraphs. If the PDFium accessors it needs are unavailable, tier 1
reports no tagged structure. The reader then falls back to tier 2, as it does
for an untagged document
([how tier 1 reads the tree](../../implementation/engine/pdf-reader.md#tier-1)).

**Tier 2** (`core/structure.Analyze`) works with any format. It takes Blocks
with geometry and clusters them into rows. It detects a table where cells
align into stable columns across consecutive rows. It tags the remaining prose
as heading or paragraph by relative line height. `ToParts` emits the result as
the same table, heading and paragraph `Part` stream that a structure-aware
reader produces ([the content model](../foundations/content-model.md)). The
existing Markdown and HTML writers therefore render real tables with no
PDF-specific code. Both backends use tier 2 as their fallback. Tier 2 works on
geometry and not on PDF, so any format that can produce positioned blocks can
use it.

**Tier 3** runs a layout model over the rendered page for cases that geometry
cannot handle: borderless tables, multi-column reading order, scanned pages,
and figure and caption association. Tier 3 is not part of the PDF format. It
works on a page raster plus blocks, so it applies to any format that can
produce them ([Multimodal content](../multilingual/multimodal-content.md)).
The `tier3` option enables it. The plugin then emits each page's raster
beside the page's raw positioned blocks, and adds *no* structure of its own. A
host-side reader decorator runs the vision layout model over the raster. The
model's regions and reading order are authoritative. The blocks' own text
fills the regions, and the decorator rebuilds `table` regions into row and
column cells. When the vision plugin is not installed, the decorator removes
the request. Tier 3 then falls back cleanly to tier 2 and never gives a worse
result. Browser builds have no native vision engine, so tier 3 runs only in
native builds
([how the raster and the decorator work](../../implementation/engine/pdf-reader.md#tier-3)).

This design creates a **native/browser asymmetry**. The browser extraction
contract exposes only rects and not the struct tree. So the in-browser Lab
always uses tier 2, even for a tagged PDF, while a native `kapi` run uses tier
1. The structure of a tagged PDF can therefore differ between the Lab and the
CLI. A comment at the call site documents this.

### Tables {#tables}

A reader gives a table as a group with a group for each row and a block for each
text in its cells. An empty cell has no block, because there is no text to
translate or to check. The size of the table and the place of each cell are stored
on the blocks around it, in their `structure` annotation, so a consumer that keeps
only blocks can still draw the whole table
([the content model](../foundations/content-model.md#anchoring-and-provenance)).

A workbook contains a text once, however many cells show it. The text is one block, at
the first of these cells that is not hidden, in the order of the sheets, and its
position includes the number of other cells that show it. Each of the other
cells is a block that is not translated and that refers to the text it repeats
([passages](../surfaces/passages.md#the-answer) shows them with its words). The name
and the identity of the text come from the workbook and not from the cell, so a text
that moves to another cell stays the same text.

### Structure from an external converter {#structure-from-an-external-converter}

A document converter that has already recovered the layout can pass its
result to the framework in place of the raw file. Two readers support this.
`docling` reads DoclingDocument JSON, the lossless serialization that Docling
emits. `doclang` reads DocLang XML. Each reader walks the converter's reading
order and maps its items onto the same content model that the tiers above
produce:

- a normalized role on the `structure` annotation
- the provenance box on a `GeometryAnnotation`
- page headers and footers on the furniture layout layer
- tables as a group of row groups of cell blocks. The table group states its
  number of columns, and each cell block records its row and column
- captions as caption-role blocks

Both readers are read-only. The converter owns its file. The framework writes
structure out again through the DocLang writer, or projects it to Markdown or
HTML. To use a converter this way, run it, save its output, and read the
output.

### Distribution {#distribution}

`kapi-pdfium` bundles the PDFium **shared** library beside its binary in the
release tarball and does not link it statically. The ML segmenter plugin
ships its ONNX runtime in the same way
([Segmentation](../multilingual/segmentation.md)). Tarballs are built per
platform, signed with cosign and indexed in the registry. So
`kapi plugin install pdfium` verifies the download like any other plugin
([the plugin system](plugin-system.md);
[the build](../../implementation/engine/pdf-reader.md#distribution)). The
plugin reaches each install path as follows:

- The CLI's Homebrew formula depends on the plugin's formula, so
  `brew install` installs it too.
- Any other install adds it with `kapi plugin install pdfium`.
- The desktop app installs it on demand the first time you open a PDF.
- The browser self-hosts PDFium's WASM next to the kapi WASM.

## Consequences {#consequences}

- The portable `kapi` binary stays pure Go, small and cross-compilable. The
  PDFium native stack stays inside a plugin that is built and installed
  separately. A malformed PDF can crash only the daemon.
- Native and browser produce the same positioned-text `Part` stream, because
  they share `GroupRuns` and `structure.Analyze`/`ToParts`. The only intended
  difference is tier-1 structure, which is not available in the browser.
- The visual editor and the Lab get geometry without a change to the content
  model. Geometry is stored on the stand-off `GeometryAnnotation`. It is off
  by default, so batch text work has no extra cost.
- Tagged documents get the author's own structure at no extra cost. Untagged
  documents get a best-effort geometric reconstruction. The ML tier is above
  both without changes to either backend, and falls back to tier 2 when its
  plugin is absent.
- Tier 2 and tier 3 use geometry and rasters, not PDF. So any format that can
  produce them gets the same structure recovery.

## Related {#related}

- [The content model](../foundations/content-model.md): Blocks, stand-off annotations, table groups, and the structure stream `ToParts` emits
- [The format system](format-system.md): how the `pdf` format registers and detects
- [The plugin system](plugin-system.md): Mode-C daemon discovery, native-stack isolation, signed registry distribution
- [Segmentation](../multilingual/segmentation.md): the earlier case of isolating a native stack in a plugin with a bundled shared library
- [Multimodal content](../multilingual/multimodal-content.md): the vision layout model tier 3 calls, and the raster contract it runs on
- [The visual editor](../surfaces/visual-editor.md): how the editor uses geometry and structure
- [`plugins/pdfium/`](https://github.com/neokapi/neokapi/tree/main/plugins/pdfium): plugin module, readers, and README

## Implementation notes {#implementation-notes}

- [The PDF reader (kapi-pdfium and the browser bridge)](../../implementation/engine/pdf-reader.md): the build split, the plugin's layout, tiers 1 and 3, and how PDFium is bundled

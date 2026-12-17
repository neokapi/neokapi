---
sidebar_position: 21
id: pdf-reader
title: "Note: The PDF reader (kapi-pdfium and the browser bridge)"
description: The build split that registers the PDF reader per target, the kapi-pdfium module layout, how tier 1 reads a tagged structure tree, how tier 3 renders a page raster and runs the host decorator, and how the plugin bundles PDFium.
keywords: [PDF, PDFium, kapi-pdfium, build tags, struct tree, page raster, tier 3, rpath, implementation note]
architecture: ../../architecture/engine/document-structure-tiers.md
---

# The PDF reader

Implements [Document structure tiers](../../architecture/engine/document-structure-tiers.md).

## The build split {#the-build-split}

The PDF reader is registered through a build split. Each target gets the right
backend, and the framework core has no PDFium dependency:

- `core/formats/register_pdf_js.go` (`//go:build js`) registers the browser
  `WasmReader`. It is read-only and has no writer, so editing tools fail
  cleanly instead of overwriting the document with extracted text.
- `core/formats/register_pdf_other.go` (`//go:build !js`) is a no-op. Native
  builds have **no** in-core PDF reader. At runtime the installed `kapi-pdfium`
  plugin supplies the `pdf` format. Without the plugin, kapi reports an
  "install the plugin" error.

The native plugin is its own Go module,
`github.com/neokapi/neokapi/plugins/pdfium`. It sits outside the workspace, so
its cgo and PDFium dependencies never enter another module's build graph:

```
plugins/pdfium/
├── go.mod                         module …/plugins/pdfium
├── manifest.json                  Mode-C daemon manifest (declares the pdf format + schema)
├── formats/pdf/schema.json        config schema: geometry, glyphs, tier3
├── cmd/kapi-pdfium/main.go        daemon entry point (gRPC, Mode C)
└── internal/pdfreader/
    ├── reader.go                  ReadParts: fast path + geometry path
    └── structtree.go              tier-1 tagged struct tree (build-tag-free; runtime-gated)
```

## Tier 1 {#tier-1}

**Tier 1** (`internal/pdfreader/structtree.go`) reads a tagged PDF's structure
tree directly. It builds a map from marked-content ID to text and bounds, using
the page's text objects. It then walks the struct tree and maps elements onto
the content model:

- `Table` becomes a table group of rows and cells (TH → header, TD → cell).
- `H1`–`H6` become headings.
- `P` and its relatives become paragraphs.

The marked-content accessors are PDFium *experimental* APIs. The Go binding
exposes them only under the `pdfium_experimental` build tag. The bundled
library exports the symbols, so the shipped plugin is built with that tag. The
code itself has **no** build tag and compiles either way. When the experimental
API is unavailable, it returns "no tagged structure", and the reader falls
through to tier 2. Untagged documents fall through the same way.

## Tier 3 {#tier-3}

**Tier 3** runs a layout model over the rendered page. It handles cases that
geometry cannot: borderless tables, multi-column reading order, scanned pages,
and figure and caption association. Tier 3 is separate from the PDF format. It
works on a page raster plus blocks, so it applies to any format that can
produce them ([Multimodal content](../../architecture/multilingual/multimodal-content.md)).

The `tier3` option enables it. The plugin then renders each page to a PNG at
72 DPI, so that PDF points map 1:1 to raster pixels and the text geometry lines
up. It emits the PNG as a Media part marked `vision.PageRasterProperty`,
together with the page's raw positioned blocks. The plugin applies *no*
structure of its own.

A host-side reader decorator (`host/pluginhost/tier3_reader.go`) wraps every
plugin reader and passes data through unchanged until `tier3` is requested.
When it is, the decorator runs the vision layout model over the raster through
`vision.StructureFromLayout`:

- The model's regions and reading order take precedence.
- The blocks' own text fills the regions (`vision.OCRResultFromBlocks`). This
  is more accurate than running OCR again over a vector PDF.
- `table` regions are rebuilt into row and column cells.

The decorator deletes the rendered raster afterwards. When the vision plugin is
not installed, the decorator removes the request, and the plugin falls back to
the geometric tier 2. Tier 3 therefore degrades to tier 2 and never to
anything worse. Browser builds have no native vision engine, so tier 3 runs
only in native builds.

## Distribution {#distribution}

`kapi-pdfium` bundles the PDFium **shared** library at `lib/<name>` beside the
binary in the release tarball. The binary finds it through a baked-in rpath:
`@loader_path/lib` on macOS, `$ORIGIN/lib` on Linux, and the same directory on
Windows. The ML segmenter plugin bundles its ONNX runtime the same way
([Segmentation](../../architecture/multilingual/segmentation.md)), instead of
linking it statically.

Tarballs are built per platform on native runners (cgo,
`-tags pdfium_experimental`, PDFium pinned to a release build). They are
cosign-signed and indexed in the registry, so `kapi plugin install pdfium`
verifies the download like any other plugin
([the plugin system](../../architecture/engine/plugin-system.md)).

Install paths:

- The CLI's Homebrew formula depends on the plugin's formula, so
  `brew install` installs the plugin too.
- Any other install adds it with `kapi plugin install pdfium`.
- The desktop app installs it on demand the first time you open a PDF.
- The browser self-hosts PDFium's WASM next to the kapi WASM.

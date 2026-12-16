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

PDF reading is registered through a build split, so the right backend is wired
per target and the framework core stays free of PDFium:

- `core/formats/register_pdf_js.go` (`//go:build js`) registers the browser
  `WasmReader`. It is read-only: there is no writer, so editing tools fail
  cleanly rather than overwriting the document with extracted text.
- `core/formats/register_pdf_other.go` (`//go:build !js`) is a no-op. Native
  builds have **no** in-core PDF reader, so the `pdf` format is supplied only by
  the installed `kapi-pdfium` plugin at runtime, or is absent with an actionable
  "install the plugin" error.

The native plugin is its own Go module,
`github.com/neokapi/neokapi/plugins/pdfium`, outside the workspace so its cgo and
PDFium dependencies never enter another module's build graph:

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
tree directly: it builds a marked-content-ID → text and bounds map from the
page's text objects, walks the struct tree, and maps elements onto the content
model: `Table` becomes a table group of rows and cells (TH → header, TD → cell),
`H1`–`H6` become headings, `P` and its relatives become paragraphs. The
marked-content accessors are PDFium *experimental* APIs that the Go binding wires
only under the `pdfium_experimental` build tag, and the bundled library exports
the symbols, so the shipped plugin is built with that tag. The code itself
carries **no** build tag: it compiles either way and, when the experimental API
is unavailable, returns "no tagged structure" so the reader falls through to tier
2. Untagged documents fall through the same way.

## Tier 3 {#tier-3}

**Tier 3** runs a layout model over the rendered page for the cases geometry
cannot reach: borderless tables, multi-column reading order, scanned pages,
figure and caption association. It is not part of the PDF format:
it operates on a page raster plus blocks, and so applies to any format that can
produce them ([Multimodal content](../../architecture/multilingual/multimodal-content.md)). Enabled with
the `tier3` option, the plugin renders each page to a PNG at 72 DPI (so PDF
points map 1:1 to raster pixels and the text geometry aligns) and emits it as a
Media part marked `vision.PageRasterProperty` alongside the page's raw positioned
blocks, applying *no* structure of its own. A host-side reader decorator
(`host/pluginhost/tier3_reader.go`, wrapping every plugin reader as a pass-through
until `tier3` is requested) runs the vision layout model over the raster via
`vision.StructureFromLayout`: the model's regions and reading order are
authoritative, the blocks' own text fills them
(`vision.OCRResultFromBlocks`, more accurate than re-running OCR over a vector
PDF), and `table` regions are reconstructed into row and column cells. The
decorator deletes the rendered raster afterwards and, when the vision plugin is
not installed, strips the request so the plugin falls back to the geometric tier
2, so tier 3 degrades cleanly to tier 2, never worse. Browser builds have no
native vision engine, so tier 3 is native-only.

## Distribution {#distribution}

`kapi-pdfium` bundles the PDFium **shared** library at `lib/<name>` beside the
binary in the release tarball, found via an rpath baked into the binary
(`@loader_path/lib` on macOS, `$ORIGIN/lib` on Linux, same directory on Windows):
the same bundling shape as the ML segmenter plugin's ONNX runtime
([Segmentation](../../architecture/multilingual/segmentation.md)) rather than a static link. Tarballs are
built per platform on native runners (cgo, `-tags pdfium_experimental`, PDFium
pinned to a release build), cosign-signed, and indexed in the registry, so
`kapi plugin install pdfium` verifies the download like any other plugin
([the plugin system](../../architecture/engine/plugin-system.md)). The CLI's Homebrew formula depends on the
plugin's, so a `brew install` brings it along; any other install adds it with
`kapi plugin install pdfium`; the desktop app installs it on demand the first
time a PDF is opened; and the browser self-hosts PDFium's WASM next to the kapi
WASM.

---
sidebar_position: 6
title: Formats
description: neokapi formats are paired readers and writers that convert documents to and from the Part stream. Built-in formats span message catalogs, documents, data, subtitles, office files, and bilingual interchange; more are available through plugins.
keywords: [formats, format reader, format writer, XLIFF, JSON, DOCX, Markdown, message catalogs, format plugins]
---

import { BlockPreview } from "@site/src/components/curated";
import { ContentLab } from "@site/src/components/Lab";
import { RoundTripDiagram } from "@neokapi/docs-shared";

# Formats

To inspect a file, you need a reader for its **format**. To write changes back,
you also need a writer. Check the [format reference](/formats) for the
operations a format supports.

The reader extracts [blocks](/framework/content-model) and the surrounding
structure as a stream of parts. A [tool](/framework/tools) can process a
message in a JSON catalog and a paragraph in an HTML page through the same
interface. The writer converts the resulting parts to the output format.

The diagram shows a round trip for a format that uses a **skeleton**. The
reader records the original structure and where each block belongs. The
writer uses this information to put the edited content back in place.

<RoundTripDiagram
  ariaLabel="A format round trip: the reader captures the skeleton, the writer replays it"
  forward={[
    { label: "source file", role: "io" },
    { label: "reader", sub: "DataFormat" },
    { label: "Part stream", sub: "blocks · data" },
    { label: "tools" },
  ]}
  back={[
    { label: "output file", role: "io" },
    { label: "writer", sub: "DataFormat" },
    { label: "edited Parts" },
  ]}
  hub={{ label: "skeleton", sub: "structure + block refs" }}
  forwardIndex={1}
  backIndex={1}
  forwardLabel="captures"
  backLabel="replays"
/>

:::tip Check what the writer preserves
Run the HTML sample below. Compare the changed text with its surrounding
tags and attributes. This comparison shows the effect of a particular edit.
Check the [format evidence](/format-maturity) separately for preservation
when you make no edits and for changes outside edited text.
:::

<ContentLab lessonIds={["roundtrip"]} defaultSampleId="page-html" />

The framework and its plugins support several families of formats.

- **Software i18n catalogs**: JSON (including i18next, ARB, and design
  tokens), YAML, Java properties, Android `strings.xml`, Apple
  `.strings`/`.xcstrings`, RESX, Qt TS, gettext PO/MO, ICU MessageFormat.
- **Documents & markup**: Markdown and MDX, HTML, AsciiDoc, XML (with
  configurable translatable elements), plain text.
- **Office & publishing**: Office Open XML (`.docx`, `.xlsx`, `.pptx`),
  OpenDocument, EPUB, PDF.
- **Data**: CSV/TSV, with column-role configuration.
- **Subtitles & media**: SubRip (SRT), WebVTT; images, audio, and video as
  per-locale assets.
- **Source code**: the prose inside source files, read with a grammar (a
  package cask's description, a string literal in Go or TypeScript), provided by
  the `kapi-sourcecode` plugin. It is read-only: a collection in this format is
  declared `source_only: true`, and kapi checks it without translating it. See
  [Source code](/reference/formats/sourcecode) and
  [Verify content in source files](/kapi/recipes/verify-content).
- **Bilingual interchange**: XLIFF 1.2 and 2.x, PO, TMX, and the native
  [Kapi format family](/reference/serialization/overview), the translator-handoff layer.
- **Containers & archives**: ZIP, TAR, and gzip-compressed TAR, treated as a
  folder of sub-documents (see below).

An **image** is read as an asset in its own right: the picture itself is the unit
a workflow can replace with a per-locale variant. With the `kapi-vision` plugin
installed (and the `ocr`/`layout` options on), the reader also extracts in-image
text and document layout (regions, reading order, tables), turning a screenshot
or scanned page into structured content. The design, and the full
set of image-adaptation modes, are described in
[Multimodal content](/contribute/architecture/multilingual/multimodal-content).

PDF is read by Google's PDFium: on the desktop and
CLI through the `kapi-pdfium` plugin, and in the browser through PDFium compiled
to WebAssembly. Beyond text, it recovers each fragment's position on the page
(geometry) and the document's structure (headings, paragraphs, and tables) from
the PDF's own tags where present and by geometric inference otherwise. You can try
it on your own files in the [Structure and layout](/framework/explorers/structure) lab; the design is described in
[Document structure tiers](/contribute/architecture/engine/document-structure-tiers).

An **archive** (a ZIP, TAR, or gzip-compressed TAR) is a *namespace* of inner
documents, so kapi handles it as a **container binding**
([Flows and I/O binding](/contribute/architecture/engine/flows-and-io-binding)), not as a format
with a writer. Pointed at an output-producing command, each entry is processed
as its **own file run** (through that entry's normal reader and writer with full
skeleton round-trip) and the results are repacked over the original container,
copying every other member byte-for-byte. Because each entry is a real,
standalone file run, a **packaged format such as a DOCX or EPUB *inside* the
archive round-trips faithfully**, and each entry resolves its own format
configuration. Binary assets, nested containers, and bilingual interchange files
pass through unchanged. A file kapi cannot read passes through unchanged too, with
a warning; add `--fail-on-unknown` to stop instead. So `kapi pseudo-translate bundle.zip -o out.zip`
pseudo-translates every recognised file inside it, nested Office
documents included, in one pass. For inspection, a read-only `archive` reader surfaces each entry's
content so `kapi inspect bundle.zip` shows what is inside.

Each format exposes its own configuration (extraction rules, segmentation,
inline-code handling). The [Format Reference](/formats) is generated from the
format registry, so it lists the formats and parameters in the current build.

## How kapi reads a file {#how-kapi-reads-a-file}

Below, kapi reads an Android `strings.xml` resource and produces the content
model: the blocks, their identifiers and their source text. This is the reader
stage of the pipeline, with no transformation applied:

<BlockPreview
  sample="strings.xml"
  caption="kapi parsing an Android strings.xml resource into blocks."
/>

The same parser, pointed at a different format, produces blocks of the same
shape. Here an XLIFF bilingual file resolves to the same kind of block stream:

<BlockPreview
  sample="app.xliff"
  caption="The same content model from an XLIFF file: identifiers and source text."
/>

The block shape is the same, but bilingual formats contain more. A monolingual
format (JSON, YAML, properties) produces whole-block source content with no
internal segment structure. A bilingual format (XLIFF, TMX) additionally
populates stand-off [segmentation and alignment overlays](/framework/content-model):
the file's segment boundaries and source↔target pairings are recorded as
overlays over the runs, and they survive a round trip. Tools and writers read
those overlays, and work at whole-block granularity when a format emits none.

## Content fidelity: context for ingestion {#content-fidelity-context-for-ingestion}

Documents also contain useful text outside the content selected for translation:
code listings, image captions and alt-text, formulas, strings marked
do-not-translate, and values excluded by configuration. An LLM or retrieval index
may need this material to interpret the document.

By default, neokapi readers **surface** this contextual content as
non-translatable blocks, outside the skeleton. Anything that reads the Part
stream receives such a block: the editor, an export to Markdown, an ingestion
pipeline. Each has a role (code, formula, caption, …) that identifies for consumers
what it is. Machine translation skips it, and the writer replays its original
bytes verbatim, so the round trip is unaffected.
Comments and similar metadata surface as data or notes alongside the content.

Each reader that supports this exposes an `extract_non_translatable_content` option
(on by default) in the [Format Reference](/formats); set it to false to keep that
content in the skeleton only. The design, and why it leaves translation output
and the round-trip guarantee unchanged, is described in
[The format system](/contribute/architecture/engine/format-system). Equations get
their own handling: Word/OMML formulas are converted to LaTeX/MathML and rendered on
cross-format export, and the natural-language prose inside an equation is
translatable; see [kconv](/toolbox/kconv) and
[Math and equations](/contribute/architecture/multilingual/math-and-equations).

## Plugin formats {#plugin-formats}

[Plugins](/kapi/plugins#read-more-files) can register additional readers and writers
alongside the built-in set: the `kapi-pdfium` plugin adds the PDF reader, for
example. Once installed, a plugin's formats participate in detection, `kapi
formats`, and flows exactly like the built-in ones.

## Format Detection {#format-detection}

neokapi detects a file's format from these signals, in order:

1. Explicit MIME type (if provided)
2. File extension mapping
3. Magic bytes / content sniffing

You can override detection with the `--format` flag on any command.

## Listing Formats {#listing-formats}

```bash
kapi formats
```

Use `--mime` or `--ext` to filter:

```bash
kapi formats --mime text/html
kapi formats --ext .docx
```

## Interactive Format Reference {#interactive-format-reference}

See the [Format Reference](/formats) page for interactive documentation of all formats with configurable parameters.

## Related {#related}

- [Content Model](/framework/content-model): the Parts a reader produces.
- [Inline Formatting](/framework/inline-formatting): how markup inside a block becomes runs.
- [Format maturity](/format-maturity): the evidence for each reader and writer.

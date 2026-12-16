---
sidebar_position: 10
title: "Visual editor: render path and overlay marks"
description: "How the preview kit normalizes a ContentTree into a RenderDoc through the STRUCTURE_RULES detectors, how DocumentViewer assembles its tabs, and how overlay marks are styled, located in the text and flattened."
architecture: ../../architecture/surfaces/visual-editor.md
keywords: [visual editor, preview kit, treeToRenderDoc, RenderDoc, DocumentViewer, overlay marks, implementation note]
---

# Visual editor: render path and overlay marks

Implements [the visual editor data model](../../architecture/surfaces/visual-editor.md).

## Render-doc normalization and the viewer {#render-doc-and-viewer}

**`treeToRenderDoc`** normalizes a `ContentTree` into a `RenderDoc` through a
data-driven `STRUCTURE_RULES` table. It collects target locales across all
blocks, then tries layer-shape detectors in declaration order, first match
winning (presentation slides, spreadsheet worksheets, a word-processing document
body, a paged layer pattern), falling back to a format-family classification and
finally to a generic section extraction. The result carries a `kind` of `slides`,
`sheet`, `doc`, `pages`, `list`, or `sections`, and every block projects to a
render line carrying its id, text, inline codes, per-locale targets, role,
overlays, and annotations.

**`FormatPreview`** dispatches on that kind to a kind-specific renderer. Leaf
text goes through a shared component that applies the active transition, resolves
overlay marks, and, when a `before` document is supplied, word-level diff
highlighting.

**`DocumentViewer`** composes the full surface: a header carrying the filename, a
file-type badge, the byte size, and a download button; a source-to-target toggle
shown only when target locales exist; and a tab strip. **Preview**, **Blocks**,
and **Stats** are always present. **Structure** appears when the tree carries
structural roles, **Layout** when it carries page geometry
([Document structure tiers](../../architecture/engine/document-structure-tiers.md)), **Media** when it carries a
temporal or raster media layer ([Multimodal content](../../architecture/multilingual/multimodal-content.md)),
and **Raw** when the host actually holds the bytes. A host can append its own
tabs; the lab uses them for output-format pills. Downloading is the single
header button rather than a duplicate tab, because on the desktop the local file
is already the source of truth.

## Overlay marks {#overlay-marks}

**The accent key is the effective category.** A voice-vocabulary violation rides
on the generic `qa` overlay type, so an accent chosen on type alone would paint
it as an ordinary finding. The resolver therefore reads the span's own
category: a `qa` span categorised as voice vocabulary resolves to the voice
accent, and everything else resolves on its type. The style table gives
terminology a violet "Vocabulary" accent, voice a pink "Voice", other findings an
amber, entities a sky blue, segmentation and alignment their own muted accents,
and redaction an entry whose label and tooltip are used while the renderer paints
a censor bar instead of a background. Unknown keys fall back to a neutral
"Annotation" accent with a title-cased label, so a new overlay type renders
sensibly before anyone teaches the table about it.

**Spans are located by their text.** Overlays anchor to run-index ranges, but
the renderer works over the concatenated literal text, so matching by the
engine-extracted span text is robust across that projection. A per-overlay
search cursor advances past each match, so repeated identical span texts within
one overlay map to successive occurrences rather than all to the first. Spans
whose text cannot be located (a span covering only inline markup, for instance)
are dropped rather than mispositioned. One overlay type is excluded outright: a
content-memory leverage marker is a line-level fact, not a span highlight, and
the renderer styles the whole line from it.

**Overlaps flatten innermost-wins.** For each character position the narrowest
covering span owns it, and contiguous positions under the same owner emit one
non-overlapping segment, so a term inside an entity still shows as the term.

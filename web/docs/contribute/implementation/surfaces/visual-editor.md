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
blocks. It then tries layer-shape detectors in declaration order, and the first
match wins. The detectors look for presentation slides, spreadsheet worksheets,
a word-processing document body and a paged layer pattern. If none matches, it
falls back to a format-family classification, and then to a generic section
extraction. The result has a `kind` of `slides`, `sheet`, `doc`, `pages`,
`list`, or `sections`. Each block becomes a render line with its id, text,
inline codes, per-locale targets, role, overlays, and annotations.

**`FormatPreview`** dispatches on that kind to a kind-specific renderer. Leaf
text goes through a shared component. The component applies the active
transition and resolves overlay marks. When a `before` document is supplied, it
also adds word-level diff highlighting.

**`DocumentViewer`** composes the full surface. It has a header with the
filename, a file-type badge, the byte size, and a download button. It shows a
source-to-target toggle only when target locales exist. Below them is a tab
strip. **Preview**, **Blocks**, and **Stats** are always present. **Structure**
appears when the tree has structural roles, **Layout** when it has page geometry
([Document structure tiers](../../architecture/engine/document-structure-tiers.md)), **Media** when it has a
temporal or raster media layer ([Multimodal content](../../architecture/multilingual/multimodal-content.md)),
and **Raw** when the host has the bytes. A host can append its own tabs. The lab
uses them for output-format pills. Download is a single header button, with no
separate tab, because on the desktop the local file is already the source of
truth.

## Overlay marks {#overlay-marks}

**Accent key.** The resolver picks an accent from the effective category of a
span. A voice-vocabulary violation uses the generic `qa` overlay type. An accent
chosen by type alone would paint it as an ordinary finding. The resolver
therefore reads the span's own category. A `qa` span with the voice vocabulary
category gets the voice accent. Every other span gets the accent for its type. The style table gives
terminology a violet "Vocabulary" accent, voice a pink "Voice", other findings an
amber, entities a sky blue, and segmentation and alignment their own muted
accents. Redaction has an entry too. The renderer uses its label and tooltip,
but paints a censor bar instead of a background. Unknown keys fall back to a
neutral "Annotation" accent with a title-cased label. A new overlay type
therefore renders sensibly before anyone adds it to the table.

**Locating spans.** The renderer locates spans by their text. Overlays anchor
to run-index ranges, but the renderer works over the concatenated literal text.
Matching by the span text that the engine extracted works reliably across that
projection. A per-overlay search cursor moves past each match. When one overlay
has several identical span texts, they map to successive occurrences, one each.
The renderer drops a span whose text it cannot find, such as a span that covers
only inline markup, so it never draws a span in the wrong place. One overlay
type is excluded: the content-memory leverage marker. It applies to the whole
line, so the renderer styles the whole line from it.

**Overlapping spans.** The renderer flattens overlaps so that the innermost
span wins. Each character position belongs to the narrowest span that covers
it. Contiguous positions with the same owner produce one non-overlapping
segment. A term inside an entity therefore still shows as the term.

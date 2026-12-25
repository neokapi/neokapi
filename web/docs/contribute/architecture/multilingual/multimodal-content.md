---
id: multimodal-content
sidebar_position: 3
title: "Multimodal content"
description: "Images, audio tracks and videos are adaptable assets. A fast local extractor recovers their text and records an anchor and a confidence for each unit. A configurable multimodal model reads again only the slices where the extractor had low confidence."
keywords: [neokapi, architecture decision, multimodal, OCR, ASR, vision, video, subtitles, confidence, media-refine, image adaptation]
---

import { PhaseFlow, StreamDiagram } from "@neokapi/docs-shared";

# Multimodal content

## Summary {#summary}

kapi uses one pattern to recover translatable content from a **non-text
medium**: text rendered into an image, speech in an audio track, and captions
and on-screen text in video. A **fast local extractor** turns raw media into
blocks. Each block is anchored to a *slice* of the source and has a
**confidence** value. Units with low confidence then go to a **configurable
multimodal model** that reads only that slice again: a crop for an image, a
time span for audio, a frame or clip for video.

In addition, each image, audio file and video is a whole **adaptable asset**.
A per-locale variant can replace it completely. The two modes are independent,
and one file can use both.

The pattern adds nothing new to the content model. The anchors are the content
model's existing facets for each medium. The confidence is a field on the
source provenance record. The multimodal message comes from the provider
interface. This decision adds the escalation tier, one generic transform that
implements it, and a plugin design that lets audio and video reuse the image
path.

## Adaptable assets {#every-medium-is-an-adaptable-asset-first}

Adapting a document that contains an image involves several separate tasks.
Treating "image" as "OCR" mixes them up. The modes are:

| Mode | What it adapts | Mechanism |
| --- | --- | --- |
| Whole-asset replacement | the bytes | a per-locale file replaces the source |
| Alt text / caption | accessible text, not pixels | a translatable caption block linked to the asset |
| Metadata | embedded title, description, keywords | translatable fields become metadata-plane blocks |
| In-asset text | text rendered into pixels, speech in a waveform | extract, translate, deliver as a companion |
| Layout / structure | the document's regions | detect regions and reading order |

Whole-asset replacement is the most common mode and the simplest. A translator
or an automated pipeline supplies a picture for each locale. The other modes
add to it. The content model already has what these modes need: a media part
with its bytes, blob key or URI plus alt text, and the standoff structure and
role annotations ([the content model](../foundations/content-model.md)). The
architecture therefore keeps the format generic and treats vision as an
*optional* layer on top of it.

The image format reads PNG and JPEG. It **always** emits the picture as a media
part referenced by URI, never as inline bytes, so the binary never passes
through the part stream. A matching writer writes a media part's bytes. This is
the output for whole images. Two boolean toggles, both on by default, control
the extra processing. `ocr` runs text recognition in the image. `layout` runs
ML layout detection when OCR runs. With `ocr` off, or without the plugin, an
image is only a media asset.

### Alt text {#alt-text}

kapi translates an image's accessible text as content. It is not a media
field. When an `<image>.alt.txt` sidecar file is next to the source, the reader
attaches its text to the media for display **and** emits it as a translatable
caption block. A `caption-of` relation links the block to the image. That block
follows the ordinary path (content memory, translation, voice profile, checks,
batching) with no special tool support. It gets per-locale targets like any
other block. The writer puts the translated target (or the source, as a
fallback for the round trip) into a per-locale sidecar next to the written
image.

Alt text is a linked block. The writer does not change the single alt-text
field in place. This is why alt text can differ per locale and can use the
whole translation stack.

### Metadata {#metadata}

Embedded document metadata belongs to the whole document and is not anchored
to any run. It is therefore stored on the layer and not in a run-anchored
overlay. A shared helper splits it. Translatable fields (title, description,
keywords) become blocks on the metadata plane and follow the normal block path.
Non-translatable fields (author, copyright, software, dates) are recorded as
namespaced layer properties. They are never translated but stay available for
inspection. The image reader reads PNG text chunks and embedded XMP without
decoding the pixels. It stops scanning at the first image-data chunk.

Extraction makes metadata available for translation, memory and inspection.
The writer determines whether the *translated* metadata is embedded again. A
skeleton-based format writes the field back. A cross-format conversion copies
the metadata blocks into the output document. The image writer copies bytes and
keeps the source image's original embedded metadata unchanged.

### The pseudo variant {#the-pseudo-variant}

The first image transform is the **pseudo variant**. It is the visual
equivalent of pseudo-translated text. When the `pseudo-translate` tool finds an
image media part, it replaces it with a clearly visible watermarked variant (a
colour wash, a solid border, a diagonal band). It also pseudo-translates the
alt text. If you read an image, pseudo-translate it and write it, the output is
clearly marked. This proves, in a build artefact or a UI, that the asset was
really swapped and not passed through. The transform is deterministic and has
no dependencies. It uses only standard-library raster operations.

## The extraction plugins {#the-extraction-plugins}

The ML capabilities need heavy native stacks. They therefore live in plugins
and never in `kapi`, for the same reason as the ML segmenter
([Segmentation](segmentation.md), [the plugin system](../engine/plugin-system.md)). Three
plugins cover the media formats, and the framework has an extension point for
each:

- **`kapi-vision`** runs the document-vision models: PP-OCRv5 mobile detection
  and recognition, and PP-DocLayoutV3 region detection with reading order. It
  uses a **length-prefixed binary frame** protocol. The segmenter uses
  line-delimited JSON, but vision requests include raw image bytes. Those
  payloads are megabytes in size, which would overflow a line buffer, and
  base64 would add a third to their size.
- **`kapi-asr`** runs a Whisper-family model behind a line-delimited JSON
  protocol.
- **`kapi-av`** bundles the demux binaries for each platform. Unlike the other
  two, it runs no subprocess of its own. The demux engine runs in-process and
  only needs to find the bundled binaries, so the plugin only has to be
  discoverable. Its release archives include the LGPL-2.1 licence text next to
  the ffmpeg binaries they contain.

Every engine is **path-based**. The host passes a filesystem path, never bytes,
so a large image or audio track stays only in the engine's process. The
framework extension points (an OCR engine interface with an optional layout
interface checked by type assertion, and a transcription engine interface) are
registries keyed by name. They have the same shape as the segment registry. A
capability is therefore absent when its plugin is not installed, and a browser
build can register a WebAssembly-backed engine under the same name.

### Extractor output {#what-the-extractors-record}

Each extractor's block builder fills in two things on every block it emits. The
escalation tier needs nothing else:

- the **anchor** facet for its medium: a `geometry` annotation (page and
  bounding box) for a rendered region, a `timing` annotation (a millisecond
  span) for an audio or video segment, and both for on-screen text in video;
  and
- the source **origin**: the extracting engine (`ocr`, `asr`) and a
  **confidence** in `[0,1]`. This is the same provenance record a translation
  has on its target side.

A block therefore describes itself when it reaches the refinement tier. It has
a confidence to compare with the threshold, an anchor that identifies the slice
of the source to read again, and an engine for the audit trail.

### Layout detection {#layout-gives-structure-a-third-tier}

OCR alone produces lines with pixel geometry. A geometric analyser turns them
into inferred structure. With layout enabled, the detector returns decoded
regions in the original pixel coordinates. Its region classes map to content
roles (title, heading, table, picture, formula, footnote, header and footer).
A deterministic column-clustering heuristic assigns reading order. The reader
then assigns OCR lines to regions by containment and emits blocks tagged with
roles, in reading order. The structure comes from the detector and is not
inferred.

The reader rebuilds the lines of a table region into row and column **cell
structure**. It reuses the grid clustering from the geometric tier, so both
tiers emit tables through one path and a writer renders a real table. The full
tier model is described in [Document structure tiers](../engine/document-structure-tiers.md).
Vision is its top-tier engine. It works on any raster, so it serves any format
that can produce one.

## Confidence-gated escalation {#confidence-gated-escalation}

A larger multimodal model may read handwriting, damaged scans, noisy speech or
unclear on-screen text that a small specialised model cannot read. It also adds
latency and cost per call. It returns no calibrated confidence, and it may
invent plausible text for input it cannot read.

The local extractor stays the primary reader. Only units with low confidence go
to the larger model, together with the relevant media slice.

<PhaseFlow
  nodes={[
    { label: "Tier 1: local extractor", sub: "OCR · ASR · demux → both", role: "annotate" },
    { label: "Tier 2: specialised local model", sub: "optional; credential-free", role: "annotate", edge: "below the confidence gate" },
    { label: "Tier 3: multimodal model", sub: "explicitly configured provider", role: "translate", edge: "still below the gate" },
    { label: "rewritten source + provenance", sub: "origin kind: llm-refined", role: "io", edge: "behind the guards" },
  ]}
  caption="The tiers are the same for every modality. Only the anchor, the slicer and the content part differ."
/>

Everything that affects correctness is shared across modalities: the
confidence gate, a **context hint**, the provenance stamp, and the guards
below. The context hint is the neighbouring extracted units, sent as *text*. It
gives the model a hint about the language without sending the whole page or
track. Adapters for each modality contain all the differences:

| | Image | Audio | Video |
| --- | --- | --- | --- |
| Tier-1 extractor | OCR (`kapi-vision`) | Whisper-family (`kapi-asr`) | demux → ASR on the audio track, OCR on frames |
| Anchor | spatial: page and bounding box | temporal: a millisecond span | both: a time span plus an optional frame box |
| Slice | crop the pixels | cut the time range | extract a frame (and crop it) |
| Content part | image | audio | image |

The tier never runs as an implicit fallback. You select the provider
explicitly. kapi checks the provider's declared input modalities against the
slice's modality. A provider that is not configured or cannot handle the slice
causes a clear error, so quality never drops without notice.

## The media-refine transform {#the-media-refine-transform}

One tool implements the tier. It dispatches by modality to a slicer. The slicer
cuts the bounded slice that a block's anchor identifies: a crop of the raster,
a span of the track, or a frame of the video. The source stays a reference the
whole way, so a whole raster or track never enters the part stream or a
provider call. The slicer interface and its three implementations are
described in
[the multimodal content note](/contribute/implementation/multilingual/multimodal-content#media-slicers).

The control flow is:

1. **Gate**: skip any block whose source confidence is at or above the
   threshold.
2. **Slice**: find the slicer for the modality and produce the content part.
3. **Prompt**: the neighbouring extracted text as context, the media part, and
   an instruction to transcribe only the slice and to return the refusal token
   when unsure. Each modality has its own prompt id. The prompt reference lists
   all three, and `--explain-prompts` shows the one a call used
   ([Prompts and batching](prompts-and-batching.md)).
4. **Call**: the explicitly configured provider, after the capability check.
5. **Rewrite**: emit an edit plan that rewrites the block's source. Stamp the
   source origin with the **`llm-refined`** kind (engine `llm:<provider>`). The
   previous recognizer's engine stays in the reference, so you can query a
   refined unit and still see the original provenance. Mark the unit for review
   when the result differs sharply from the tier-1 guess or is a refusal.

`media-refine` is a **source transform** ([the tool system](../engine/tool-system.md)).
It rewrites source, so it runs in a flow's leading source-transform stage. This
is the same position redaction uses ([Redaction and clearance](../context/redaction.md)).
The source is therefore final before annotation and translation. The tool must
reach the source raster or track while it still exists. It therefore runs
inside the extraction boundary, with the slicer holding the source reference.
It cannot run as an arbitrary downstream tool.

### Guards {#guards}

The risk of invented text is the same for every modality, so the guards are
the same too:

- **A refusal token.** The prompt instructs the model to return this token
  instead of guessing. The token marks the unit for review. It never becomes
  invented source.
- **A divergence check.** If a tier-3 result differs sharply from the tier-1
  guess, kapi flags it for review and does not accept it automatically.
- **Visible provenance.** Source text from a model is the least verified tier.
  The editor therefore shows the source origin (engine and confidence) and any
  review finding ([the visual editor data model](../surfaces/visual-editor.md)). A reviewer
  can see exactly which units a model invented and which it read.
- **Slice, never page.** Only the low-confidence slice and a text context hint
  leave the process. This limits both cost and data exposure.

The tier that needs credentials runs in the same place as the other
model-backed tools. It gets its provider, model and key from the same
credential path
([Model and translation providers](../engine/model-providers.md),
[the kapi CLI](../surfaces/kapi-cli.md)).

## Two output modes {#two-output-modes}

Extraction supports two independent adaptation modes, and one asset can use
both.

**Round-trip the text.** kapi translates the anchored blocks and returns them
to where they came from. The path depends on how the text is stored in the
asset:

- **A text track or sidecar** supports a full round trip. WebVTT, SubRip and
  TTML are full formats with both a reader and a writer. Cues are extracted,
  translated and merged back into a per-locale track that the source platform
  can import. For raw audio or video, transcription produces the cues. The
  **timing anchor** connects them to the timed-text writer. Built-in flows
  combine these steps end to end: `audio-to-subtitles`, `video-to-subtitles`
  and `image-ocr-translate`.
- **An embedded text layer with a skeleton** gets its targets back through the
  format's own writer ([the format system](../engine/format-system.md)).
- **Text baked into pixels or a waveform** cannot go back into the same
  rendered asset without re-rendering or speech synthesis, and the engine does
  neither. kapi delivers the result as a **companion** instead: a generated
  subtitle track for each locale. Writing it is an ordinary write.

**Replace the asset.** Separately, the whole file is an adaptable media asset.
The target-asset variant model pairs a source file with its per-locale files.
A resolver builds each locale's target path from the project manifest's template and
reports which variants exist. This works for every medium. The binary-asset
check covers image, audio and video, each with a passthrough writer that writes
the supplied per-locale bytes.

kapi cannot generate a *genuinely* adapted asset. A per-locale variant that is
already on disk is therefore **authoritative**. A run keeps it and does not
overwrite it by reprocessing the source. If a variant is missing, the flow
produces a pseudo or copy fallback. The engine never creates per-locale media.
A person or a connector provides each replacement file.

## Video {#video-is-composition}

<StreamDiagram
  title="video reader"
  items={[
    { kind: "PartLayer", detail: "the video document", role: "layer" },
    { kind: "PartLayer", detail: "audio track", depth: 1, role: "layer", note: "→ transcription → timing-anchored blocks" },
    { kind: "PartBlock", detail: "speech cue", depth: 2, role: "block" },
    { kind: "PartLayer", detail: "sampled frames", depth: 1, role: "layer", note: "→ OCR → geometry + timing anchored blocks" },
    { kind: "PartBlock", detail: "on-screen text", depth: 2, role: "block" },
  ]}
  ariaLabel="The video reader emitting an audio child layer and a visual child layer"
  caption="The reader demuxes the file and combines existing engines. It contains no recognition code of its own."
/>

The video format reader demuxes a file into the two streams that a flow
extracts from. It emits each stream under its own **child layer**, using the
same layer nesting the content model uses for embedded content
([the content model](../foundations/content-model.md)). Frames are sampled and
deduplicated before OCR, so a static shot is read once. If an engine is not
installed, the reader skips it and continues with less output instead of
failing.

The browser labs work the same way. They use the same models with a different
runtime (WebAssembly instead of native). The vision lab runs the detection,
recognition and layout models in the page. The audio and video lab transcribes
a clip. For video, it first demuxes the clip in the browser into an audio track
and sampled frames, then runs the same two engines. Nothing is mocked. A lab
that showed a stub would show only the wiring and not the capability.

## Consequences {#consequences}

- "Image", "audio" and "video" stay generic, adaptable formats. Recognition and
  layout are optional layers. When the plugin is absent or the toggle is off,
  the file falls back to a whole-asset media part.
- The portable `kapi` binary stays small and pure Go. The native ML stacks stay
  in their plugins, and media bytes never enter the host process.
- One escalation tier serves every modality. To add a medium, you add an
  extractor, an anchor facet it already has, and a slicer. You do not need a
  second refinement design.
- Whole-asset replacement works end to end for every binary asset format. The
  asset is emitted as media, written per locale, and pseudo-varied for proof,
  and an existing variant is treated as authoritative.

## Related {#related}

- [The content model](../foundations/content-model.md): media parts, anchor facets, child layers, source provenance
- [The format system](../engine/format-system.md): the image, audio, video and timed-text formats and their writers
- [The tool system](../engine/tool-system.md): the source-transform stage `media-refine` runs in
- [The plugin system](../engine/plugin-system.md): native-stack isolation, discovery, signed distribution
- [Model and translation providers](../engine/model-providers.md): the multimodal content parts and declared input modalities
- [Document structure tiers](../engine/document-structure-tiers.md): the tier model, with layout detection at the top
- [Segmentation](segmentation.md): the earlier example of plugin isolation
- [Prompts and batching](prompts-and-batching.md): the refinement prompts for each modality
- [Redaction](../context/redaction.md): the other source transform in the same stage
- [The visual editor](../surfaces/visual-editor.md): where source provenance and review findings appear
- [Multimodal content](/contribute/implementation/multilingual/multimodal-content): the tactical note

## Implementation notes {#implementation-notes}

- [Multimodal content: implementation map](../../implementation/multilingual/multimodal-content.md): readers, writers, flows, slicers and desktop viewing

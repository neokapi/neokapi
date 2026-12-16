---
sidebar_position: 1
title: "Multimodal content: implementation map"
description: "Where the multimodal pieces are: the two axes of adaptation, the media readers and writers, the built-in media flows, the media-refine tool and its slicers, and how Kapi Desktop views media."
architecture: ../../architecture/multilingual/multimodal-content.md
---

# Multimodal content: implementation map

Implements [Multimodal content](../../architecture/multilingual/multimodal-content.md).

The notes cover extraction, refinement and vision. The content-model anchors are
[the content model](../../architecture/foundations/content-model.md): a block carries a
temporal `TimingAnnotation`, a spatial `GeometryAnnotation`, and a recognition
`Origin` (OCR/ASR, with confidence).

## Two axes of adaptation {#two-axes-of-adaptation}

Every image / audio / video asset can be adapted two ways, and both are
first-class:

- **Extracted content**: the text *inside* the asset (OCR text, speech,
  on-screen frame text, subtitle cues). Translate it, then round-trip into a
  text-carrying artifact (a subtitle file, an alt-text sidecar).
- **The whole asset** (`replace-asset`): the file *is* the deliverable. The
  project pairs the source with a per-locale file the user/connector supplies,
  and treats it as authoritative. `core/project.ResolveAssetVariants` and
  `IsBinaryAssetFormat` cover `image`, `audio`, and `video`; the audio/video
  writers are passthrough sinks that emit the (replacement) bytes. The engine
  does **not** synthesize translated media: no TTS or re-encode in core.

## Readers, writers, round-trip {#readers-writers-round-trip}

| Format | Reader emits | Writer | Round-trip |
|---|---|---|---|
| image | OCR blocks (geometry + glyphs) + alt-text caption, or Media | image bytes + `.alt.txt` | alt-text sidecar; whole-image replace-asset |
| audio | ASR blocks (timing + Origin), or opaque Media | passthrough | subtitle file (via a flow); whole-audio replace-asset |
| video | audio child-layer (ASR) + frames child-layer (OCR geometry+timing), or opaque Media when no ffmpeg | passthrough | subtitle file (speech only); whole-video replace-asset |
| vtt / srt / ttml | subtitle cues with `TimingAnnotation` | yes | byte-exact subtitle round-trip |

The `srt` reader populates the canonical `TimingAnnotation` as well as
`Properties["timecode"]`. The `video` reader degrades to opaque Media, without
an error, when no ffmpeg/av engine is resolvable.

## Flows {#flows}

Built-in flows (`host/flowdef.BuiltInFlows`) compose the existing tools; the
reader/writer are run-time bindings ([Flows and I/O binding](../../architecture/engine/flows-and-io-binding.md)), so a flow is just the tool chain:

- `audio-to-subtitles`: `translate` (the audio reader yields timed cues).
- `video-to-subtitles`: `translate` over the demuxed cues (both the speech
  track and the frame-OCR blocks carry timing anchors).
- `image-ocr-translate`: `translate` (round-trips translated alt-text).

```bash
kapi run video-to-subtitles -i talk.mp4 -o talk.fr.vtt --target-lang fr
```

## LLM refinement {#llm-refinement}

`media-refine` (`core/ai/tools/media_refine.go`) is a confidence-gated
source-transform: low-confidence recognized units are re-read by a configurable
multimodal LLM over a bounded media slice (`ImageSlicer`, `AudioCutter`,
`VideoClipper`). A refined unit gets the canonical `OriginLLMRefined` kind
(`Engine` names the producing LLM, `Reference` keeps the prior recognizer) and a
`kapi-needs-review` flag when the LLM diverges from the original guess.

### Media slicers {#media-slicers}

One tool implements the tier, dispatched by modality behind a slicer interface:

```go
type MediaSlicer interface {
    Slice(ctx context.Context, src MediaRef, b *model.Block) (aiprovider.ContentPart, error)
    Modality() aiprovider.Modality
}
```

`ImageSlicer` crops the block's geometry box out of the source raster;
`AudioCutter` cuts the block's timing span out of the track; `VideoClipper`
extracts the frame at the block's timing and crops its on-frame geometry. The
source stays a reference end to end (a path, a blob key or a URI), so only the
bounded slice is ever materialized: a whole raster or track never enters the part
stream or a provider call.

## Desktop viewing (kapi-desktop) {#desktop-viewing-kapi-desktop}

The `DocumentViewer` renders **Structure** (role/reading-order tree) and
**Layout** (page-scaled bounding boxes) for geometry-bearing sources. The
multimodal additions:

- **Media tab**: auto-shown when the tree has a media node or timing. Image →
  `MediaCanvas` (raster + role-colored OCR overlay, bidirectional box↔block
  selection); audio → `AudioPlayer`; video → `VideoPlayer` (player + subtitle
  timeline synced to the timing cues). Components are in
  `@neokapi/ui-primitives/preview`; the shared coordinate/timecode math is in
  `geometry.ts` / `timeline.ts`.
- **Media serving**: the backend `MediaDataURL` reads a media node's file and
  returns a `data:` URL; `FilePreview` resolves each media node and passes
  `resolveMediaUrl` to the viewer.
- **On-demand engine install**: opening an image/audio/video installs the
  enriching engine plugin (`vision` / `asr` / `av`) when it isn't already
  available (`ensureMediaEngine`), the engine analogue of `ensureFormatPlugin`.

The `ContentTree` (`core/editor`) carries `TimingView` and `MediaView` on each
node so the frontend gets the timing/media descriptor alongside structure and
geometry.

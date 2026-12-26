---
id: visual-editor
sidebar_position: 6
title: "The visual editor data model"
description: "The preview kit renders and inspects the content model. A Part stream becomes a ContentTree, which is normalized to a format-shaped RenderDoc and rendered with vocabulary-styled runs and overlay marks, through a projection declared per run kind. A host commits an edit as a change set with the revision it rendered, and the change service writes it back through reader, skeleton and writer."
keywords: [neokapi, architecture decision, visual editor, preview kit, ContentTree, RenderDoc, DocumentViewer, BlockInspector, vocabulary, overlays, RunSpec, round-trip, change set]
---

import { PipelineDiagram, RoundTripDiagram } from "@neokapi/docs-shared";

# The visual editor data model

## Summary {#summary}

The visual editor renders and inspects the content model
([the content model](../foundations/content-model.md)). It ships as a kit in
`@neokapi/ui-primitives` under the `./preview` subpath. Go code in
`core/editor` projects a document's `Part` stream to a hierarchical,
JSON-serializable **`ContentTree`**. TypeScript code then normalizes the tree
to a **`RenderDoc`**, whose `kind` selects a format-shaped renderer. The
**vocabulary** sets the style of inline runs. Stand-off **overlays** render as
inline marks. The accent of a mark depends on the overlay type *and* on the
span's own properties. Each projection of a run sequence to text is declared
per run kind, so a placeholder or a plural cannot vanish from a view. The kit
draws and inspects content. A host that edits content commits through the
change service ([the change contract](../engine/the-change-contract.md)). It
sends a change set that includes the revision it rendered. The service applies
the change set to the block and writes the document back through reader,
skeleton and writer, whoever made the edit.

<RoundTripDiagram
  animated
  hub={{ label: "Content model", sub: "Block · Run · Edition" }}
  forward={[
    { label: "Source", sub: "file / store", role: "io" },
    { label: "Reader", sub: "+ skeleton" },
    { label: "Editor", sub: "render + inspect", role: "tool" },
  ]}
  back={[
    { label: "Change set", sub: "set_content · if_match", role: "translate" },
    { label: "Writer", sub: "+ skeleton" },
    { label: "Output", sub: "faithful original", role: "io" },
  ]}
  forwardLabel="render"
  backLabel="edit → write"
  ariaLabel="The visual editor over the content model: render forward, edit and write back"
  caption="The top row projects the model to pixels. The bottom row commits an edit and rebuilds faithful output."
/>

## Context {#context}

The content model, the format system with its byte-faithful skeleton, the tool
system, and the interchange package family each have their own decision record.
The editor uses two of them and is part of neither, for two reasons.

**It spans Go and TypeScript.** `core/editor` projects the model to a
`ContentTree`, and `packages/ui` normalizes and renders it. The `ContentTree`
and its TypeScript mirror form the interface between the two halves. An
undocumented interface tends to drift, so this record documents it.

**The write path is the least obvious part.** Every surface that edits content
sends the same change set to the same service. The contract to document is
*read → change set → write*, and the kit handles the read.

## Decision {#decision}

### Content model rendering {#the-editor-renders-the-content-model}

The **`ContentTree`** (`core/editor/anatomy.go`) connects the engine to every
preview surface. It is a hierarchical, JSON-serializable view of a document's
`Part` stream. `BuildContentTree` walks the stream with a container stack. It
attaches each part to the innermost open container and produces nodes of kind
`layer`, `group`, `block`, `data`, or `media`. A `media` node is a media file, or
the place where a document shows a picture.

A block node keeps everything the model stores: the **run sequences** for the
source and each target, per-target metadata, the stand-off **overlay views**
with the text each span covers, and **segment spans**. The segment spans come
from the segmentation overlay, by run-index range
([Segmentation](../multilingual/segmentation.md)).

The editor has a second projection, **`BlockIndex`**, which is separate from
`ContentTree`. `BlockIndex` flattens a block's source to plain strings for
reconstruction. The preview kit uses the run-preserving `ContentTree`. So the
editor renders exactly what the model stores, including inline placeholders,
paired codes and plurals, and does not use a lossy string view.

### Render path {#render-path}

<PipelineDiagram
  animated
  stages={[
    { label: "Source", sub: "file / store", role: "io" },
    { label: "Reader", sub: "DataFormatReader" },
    { label: "ContentTree", sub: "core/editor", note: "Part stream → tree" },
    { label: "RenderDoc", sub: "renderDoc.ts", note: "STRUCTURE_RULES" },
    { label: "View", sub: "DocumentViewer", role: "tool" },
  ]}
  caption="A Part stream becomes a hierarchical tree. The tree is normalized to a format-shaped document, and its kind selects the renderer."
/>

**`treeToRenderDoc`** normalizes a `ContentTree` into a `RenderDoc`. Its `kind`
(`slides`, `sheet`, `doc`, `pages`, `list`, or `sections`) selects the
renderer. Each block projects to a render line with its id, text, inline codes,
per-locale targets, role, overlays and annotations. **`DocumentViewer`**
builds the full surface. It has a header, a source-to-target toggle when the
document has target locales, and tabs that appear when the tree contains data
for them ([Document structure tiers](../engine/document-structure-tiers.md),
[Multimodal content](../multilingual/multimodal-content.md)). The shape
detectors, the renderers and the tab rules are described in
[the visual editor note](/contribute/implementation/surfaces/visual-editor#render-doc-and-viewer).

### Run projection per kind {#projection-is-declared-per-run-kind}

Every surface turns run sequences into text, and this step is easy to get
wrong. The lossy form is a loop that keeps text runs and skips the rest. It
looks like "concatenate the text", but it deletes every placeholder, paired
code and plural. No error is raised, and the content is lost.

So each projection is **declared** and never written as a loop. A `RunSpec`
(`packages/kapi-format/src/run-projection.ts`) covers every kind in
`RUN_KINDS`. Its type is a mapped type over that list, so a spec that leaves
out a kind does not compile. For each kind, the spec renders it, expands it,
drops it with a stated reason, or marks it unsupported. An unsupported kind is
reported, and the spec's required `fallback` is drawn in its place. When the
model gains a new kind, every projection fails to compile until it handles that
kind. `scripts/check-run-projection.sh` stops hand-written loops from coming
back. It runs in `make lint` and in CI.

So the kit's render line includes a block's inline codes beside its text. A
placeholder is drawn as the same chip wherever it appears. A plural block shows
its `other` branch behind a chip that marks it as a plural, instead of an empty
line. The chip shows the variable that a placeholder stands for, because the
default registry loads the JSX vocabulary.

### Run styling through the vocabulary {#run-vocabulary-rendering}

The **vocabulary registry** sets the style of inline runs. The canonical
vocabulary packs are a Go embed in `core/model/vocabularies`.
`packages/ui/src/vocabularies` contains a byte-identical copy, and
`scripts/format-ops/check-vocab-packs.mjs` checks in `make lint` that the two
match. Resolving a run's type returns display information: a category, a
label, HTML and display templates, a chip label, a colour, an equivalence text,
and editing constraints. An **unknown** type does not cause an error. The
registry builds an entry from a default fallback. It inserts the type name into
the templates, derives a short chip label, and assigns a neutral accent and
permissive constraints. The editor uses those fields for styled chips,
tooltips, and the delete, clone and reorder controls.

This matches the model contract: the vocabulary is **descriptive**. It controls
display and editing controls. Writers never read it, because they replay each
run's own data verbatim ([the content model](../foundations/content-model.md)).

### Overlay marks by type and span {#overlays-become-marks-keyed-on-type-and-span}

Stand-off overlays become colour-coded marks with tooltips. Three functions do
this work, and each one follows a design decision.

**The accent key is the effective category.** A voice-vocabulary violation
uses the generic `qa` overlay type. So the resolver reads the span's own
category as well as the type. An unknown key falls back to a neutral accent, so
a new overlay type renders before anyone adds it to the table.

**Spans are located by their text.** The renderer works over the concatenated
literal text, so it matches the span text that the engine extracted. If it
cannot find a span's text, it drops the span so the mark is never placed in the
wrong position.

**What a document looks like is no mark.** The `appearance` overlay is drawn as
the colour and size of its words, under the marks, and it has no tooltip.

**For overlaps, the innermost span applies.** The narrowest covering span
controls each character, so a term inside an entity still shows as the term.

The style table, the search cursor and the flattening are described in
[the visual editor note](/contribute/implementation/surfaces/visual-editor#overlay-marks).

`BlockInspector` is the structural view beside the styled preview. It is a
collapsible per-block view. It shows the source run sequence, a row for each
variant (variant key, status, score, origin), the rows for each overlay (type,
side, layer, and per-span id, run range, text and properties), annotation
rows, the properties grid and flag badges.

### Kit and host responsibilities {#the-kit-renders-and-inspects-a-host-commits}

`@neokapi/ui-primitives` is the single source of truth for the kit, exported
under `./preview`. It contains the viewer and format preview, the file browser,
the block inspector, the structure, layout and content-tree views, run sequence
and code views, the multimodal viewers for timed media and raster overlays, and
the supporting utilities. The utilities are the render-doc normalizer, the
overlay style and span resolvers, run-range mapping, role styling, geometry
flattening, and the vocabulary registry.

| Consumer | How it uses the kit |
| --- | --- |
| Kapi Desktop | file inspection inside a project tab ([Kapi Desktop](kapi-desktop.md)) |
| Kapi Lab | wraps the viewer to inspect engine output; the explorers use the tree and browser views |
| The playground and docs site | the same viewer over output produced by WASM |

A preview requests nothing from an address in a document. The author of a
document sets the addresses in it, and loading one from the web shows the author
that somebody opened it. The kit draws a picture, and plays a media node, only
from an address that holds its own bytes (`data:` or `blob:`). Any other picture
shows its text. A host that has checked that an address is safe gives the kit a
function that resolves it.

The tree of a document contains no picture that an Office file holds. A host
that has the file provides where each one stands (`pictures`), in the form
[a passage](passages.md#pictures) gives them, and hands over the bytes of one when
a reader comes near it (`LoadPictureContext`). The kit draws the picture in its
text, in its table cell, or above or below its block. Without that information,
a picture in a text stays a small sign with its alternative text.

The kit has no commit path. This keeps it a light UI package with few
dependencies, which all of those consumers share. A host that edits builds the
commit next to the viewer, on top of the change service. Kapi Desktop's
document view works this way. When you click a block in the Preview, it gets
focus. Edit then opens the block's source, or the translation that the view
shows, in an editor below the document. The editor reads the block through the
service. It draws each inline code as a chip and shows a plural one form at a
time, using the translation's own plural, which the read lists beside the
block. It saves a `set_content` with the revision it read. Once the change is
applied, the document is inspected again. If the block changed after it was
read, the service rejects the change and returns the block's current text. The
editor shows that text and prompts before it applies the edit over it
([Kapi Desktop](kapi-desktop.md)).

The editing layer above the kit is a separate package, `@neokapi/editor`
(`packages/editor`). It contains the editor's model types and block views, and
the edit loop: the edition editor, and the sender that commits a change set and
handles a rejection for a stale revision or a gate. A host supplies the data
through a port with required reads and optional actions, the same pattern that
`@neokapi/project-screens` uses. So every surface that edits a document draws
the same editor over its own transport.

### Edit path and round-trip {#edit-path-and-round-trip}

The editor-side `BlockIndex` stores a flattened, string-valued view. Its
`UpdateTarget` method changes that in-memory projection. It is a **test
helper** and is not a commit path.

A surface commits an edit as a change set
([the change contract](../engine/the-change-contract.md)). The change set is an
operation on an edition of a block (`{doc, block, edition}`). Its `if_match`
field contains the revision of that edition that the surface rendered, and it
contains the new content in the placeholder form that a read returns. The
change service applies it with `change.ApplyBlock`, the one function that
changes a block's content. The service checks the result and commits it
through the document's home. For a project file, the home is the file itself.
If the revision changed after the read, the service rejects the change and
returns the edition as it is. So no surface overwrites a change it did not
read. After the change, the surface reads the document again. It keeps no index
of its own to update.

<PipelineDiagram
  animated
  channelLabel="edit"
  stages={[
    { label: "Change set", sub: "set_content", note: "if_match", role: "tool" },
    { label: "ApplyBlock", sub: "core/change", note: "in place" },
    { label: "Reader replay", sub: "the home", note: "inject the edit" },
    { label: "Writer", sub: "+ skeleton" },
    { label: "Output", sub: "faithful original", role: "io" },
  ]}
  caption="The change service replays the document through its reader, applies the change set to the listed blocks, and rebuilds byte-faithful output through the skeleton."
/>

The round-trip is a framework mechanism and works the same for every editor.
The document is replayed through its reader. The change is applied to the
block parts that the reader emits. The writer rebuilds the document by pairing
the reader's skeleton emitter with the writer's skeleton consumer. It
interleaves literal skeleton fragments with the edited runs and does not
re-serialize a parse tree ([the format system](../engine/format-system.md)).
For a hand-off to a translator, the equivalent bilingual round-trip is the
extract and merge workflow
([Bilingual format interop](../multilingual/bilingual-interop.md)). An agent
sends the same change set through `kapi apply` or its MCP tools
([Agent surfaces: MCP and skills](agent-surfaces.md)).

### Persisted and rebuilt data {#what-persists-what-is-reconstructed}

Within the content model and its interchange family
([Content packages](../multilingual/content-packages.md)):

- **Editions** are first-class records. Each has runs plus status, origin,
  score and the edition it was derived from. The source is stored under the
  empty edition key beside each translation (KBF schema 2.0).
- **Annotations** are the typed, block-scoped container. The block file
  contains blocks, their editions and properties. The JSON-Lines sidecar
  contains annotation overlays with their anchor kinds.
- **Display hints** hold what a format states about how a text is shown, such as
  its longest permitted length. A reader sets them only where the format states
  something.
- **The skeleton** is the binary skeleton store ([the format system](../engine/format-system.md)).

**Overlays** anchor to ranges of a block's runs. A server stores them beside the
runs, and a push and a pull carry them. A checkout does not store them: the
tools that produce them attach them again on each run. When an edition is
rewritten, each of its spans moves with the text it covers and keeps its id. A
span is dropped when its text is gone, and a finding as soon as its text
changes. The other editions and the annotations are not affected.

## Consequences {#consequences}

- The editor has one documented contract that every consumer shares. A new
  render kind, overlay accent or inspector row is a contained change against a
  known interface.
- Rendering is a **pure projection** of the content model. The editor reads the
  run-preserving tree and has no separate model, so it cannot diverge from what
  the engine stores.
- A projection that leaves out a run kind fails to compile, and a hand-written
  loop fails lint. So content cannot silently disappear from a view.
- The accent comes from the type *and* the span. So one overlay type can
  represent several kinds of finding, and the renderer still shows them in
  different colours.
- The renderer finds spans by text and not by range. This keeps the marks
  correct across the run-to-text projection. The cost is that a span whose text
  does not appear is silently dropped. That is better than a mark on the wrong
  words.
- Committing happens **outside** the kit, in the host, and every host commits
  through the one change service. This keeps the kit light, and every edit is
  governed and recorded the same way.
- Faithful round-trip depends on the reader, skeleton and writer, and on no
  particular editor. The document is rebuilt by applying the change set to the
  blocks that were read and replaying the document.
- A preview of a local file shows the overlays of the run that produced it. To
  keep an interpretation in a checkout, store it as an annotation, or run the
  tool that produced it again.
- `BlockIndex.UpdateTarget` is a test helper. A commit is a change set
  through the change service.

## Related {#related}

- [The content model](../foundations/content-model.md): parts, blocks, runs, overlays, annotations, targets, and the projections the editor renders
- [The format system](../engine/format-system.md): readers, writers, and the skeleton that makes the round-trip byte-faithful
- [The tool system](../engine/tool-system.md): capability-typed immutability, the target-edit primitives, and overlay rebasing
- [The change contract](../engine/the-change-contract.md): the change set, its revisions, and the service every edit goes through
- [Document structure tiers](../engine/document-structure-tiers.md): the roles and geometry the Structure and Layout tabs read
- [The project model](../context/project-model.md): the block store a host persists edits through
- [Bilingual interop](../multilingual/bilingual-interop.md): the extract and merge round-trip
- [Multimodal content](../multilingual/multimodal-content.md): the media layer the multimodal viewers render
- [Content packages](../multilingual/content-packages.md): the block files and the annotation sidecar
- [Kapi Desktop](kapi-desktop.md): the application that hosts the kit

## Implementation notes {#implementation-notes}

- [Visual editor: render path and overlay marks](../../implementation/surfaces/visual-editor.md): the render-doc detectors, the viewer's tabs and mark resolution

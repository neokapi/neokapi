---
id: c-13-surface-profiles
sidebar_position: 13
title: "C-13: Surface profiles"
description: "Architecture decision: a surface profile describes a rendering environment (a form factor, a modality, and per slot kind the typical length a slot holds). It lives in the project's context store with the allowance per language, written through the operation log. A channel names a surface and carries no numbers. Surface guidance reports unless a person marks a slot to fail; hard limits come from the slot."
keywords: [surface profile, surface, form factor, modality, slot kind, guidance, hard limit, allowance, context store, length check, architecture decision, neokapi]
---

import { TypeDiagram } from "@neokapi/docs-shared";

# C-13: Surface profiles

## Summary {#summary}

A **surface profile** describes one environment text is rendered in: a phone
screen, a watch face, a notification, a voice assistant. It states the
**form factor**, the **modality** (screen, notification or speech), and for
each **slot kind** (button, tab, label, heading, title, toast,
notification-title, body, or another slug) how much text such a slot
typically holds. On a screen that is characters and lines; on a speech
surface it is words or seconds.

Surface profiles and the **allowance per language** are context assets. They
live in the project's context store beside the voice profiles and terms, and
every change is a `surface.write` operation in the project's log, applied by
the projector (`core/projector`). `kapi context surface` creates, edits,
lists and shows them.

The recipe holds coordinates only. A channel names a surface with `surface:`
beside `modality:`, and neither carries a number
([C-02](c-02-coordinates-and-governance.md#what-governance-binds)). kapi
ships no surface profile, and no slot has a default number.

## Context {#context}

A character limit on a whole channel describes no real slot. A mobile app has
buttons, headings and body text, and each has its own room. The typical room
belongs to the pairing of a surface and a slot kind, which a design system
states once for every project that renders there. The exact room, where one
exists, belongs to the slot itself, and the format is where a slot says it.

<TypeDiagram
  caption="A channel names a surface. The context store holds its profile, with guidance per slot kind, and the allowance. The block's kind selects the guidance; hard limits come from the slot."
  boxes={[
    {
      name: "Channel (recipe)",
      col: 0,
      role: "io",
      fields: [
        { name: "surface", type: "surface id" },
        { name: "modality", type: "screen, notification, speech" },
      ],
    },
    {
      name: "Context store",
      col: 1,
      role: "qa",
      fields: [
        { name: "surface profile", type: "kind → guidance, measure" },
        { name: "allowance", type: "language → percent" },
      ],
    },
    {
      name: "Block",
      col: 2,
      role: "translate",
      fields: [
        { name: "kind", type: "format, item hint or key" },
        { name: "hard limit", type: "format, or item fallback" },
      ],
    },
  ]}
  edges={[
    { from: 0, to: 1, label: "names" },
    { from: 2, to: 1, label: "kind selects" },
  ]}
/>

## Decision {#decision}

### The asset {#the-asset}

`core/surface.Profile` holds `form_factor`, `modality`, `words_per_minute`,
`slots` and `measure`. A slot (`surface.Slot`) holds `max_chars`, `max_lines`,
`max_words` and `max_seconds`, with `fails` and `advisory`. `measure` records
a line width in pixels and a font family and size. A speech surface's
`words_per_minute` turns a word count into seconds.

### Rendered fit {#rendered-fit}

When a profile states a `measure` with a width and a font size, a slot's
`max_lines` is held to the lines the text wraps to at that width, not to its
line breaks. The measurement is an extension point (`surface.Measurer`), and
`core/surface/fit` registers the one the length check uses. It wraps text
the way a browser wraps `white-space: normal` text: at spaces, between two
East Asian wide characters, and inside a word only when the word alone is
wider than the line.

kapi does not have the surface's font, so the glyph widths come from a
reference face: Go Mono when the family name reads as monospace, and Go
Regular, a proportional sans, otherwise. A glyph neither face holds counts as
one em when it is East Asian wide and half an em otherwise. The count is an
estimate of the rendered fit, close for a sans or monospace interface font and
rougher for a condensed or display face. A finding measured this way names the
width and font (`3 lines at 320px in Inter 16px`) and carries
`rendered: true`. The hard `max_lines` a format records is still counted in
line breaks. The measure is part of the profile's digest, so changing it moves
the fingerprint of every point on the surface.

A design system that states its typography and component sizes in a W3C
Design Tokens (DTCG) file can seed a profile from it. `kapi context surface
tokens` reads the file and writes a proposed profile YAML: the measure from
the body text's font family, font size and line width, and slot guidance
from component tokens named as a character or line limit. Each number names
the token it came from. Nothing is stored until a person reviews the file
and imports it, as one `surface.write`. The reader sits in the host
(`host.ProposeSurfaceFromTokens`); resolution never reads a tokens file.

The store keeps the profiles and the allowance in their own tables of the
voice subsystem's database, written only by the projector, and a rebuild
replays them from the log. The host attaches them to a loaded recipe
(`KapiProject.UseContextAssets`) before it resolves a point. A surface id the
store holds no profile for is still a coordinate: the prompt and the answers
name it, and no guidance applies.

### Strength {#strength}

- **Guidance** from a surface profile reports. It fails only when a person
  marks the slot `fails: true`, and `advisory: true` beside it still wins: the
  strength rule of a tone rule ([C-07](c-07-voice-profiles.md)).
- **Hard limits** fail. They come from the slot: a format's facts (`maxwidth`
  in characters, `DisplayHint.MaxLength`), and, for a format that cannot carry
  a limit, an exact `max_chars` or `max_lines` on a content item. The
  strictest wins, and guidance never becomes a hard limit.
- The **allowance** widens every character limit for its language, hard and
  guidance alike.

### The slot kind {#the-slot-kind}

The block's kind selects the guidance. It comes from, in order: the content
item's hint (`constraints: {kind: button}`), the format's fact
(`DisplayHint.ContentType`), and the block's key when its first segment names
a kind the surface declares (`button.save`, `buttons/save`). A connector that
reports where a string renders is a later source.

### Where it is read {#where-it-is-read}

`constraint.Constraint` carries the resolved surface, its profile and the
allowance, so every consumer of the point's constraint reads them with no
second lookup: the length check, the translate prompt (the surface, the kind,
the hard limit as a rule and the guidance as a target), the review model, the
by-location answer and the rules files, and the governing fingerprint, which
folds in the whole guidance table and the language's allowance.

## Consequences {#consequences}

- A project states each number once, where it is true: the design's typical
  lengths in the context store, a slot's exact limit in the format.
- A guidance overrun is a report a person weighs; a slot overrun is a failure.
  Marking a slot `fails: true` is a recorded change to the context store.
- The server receives surface profiles with the context store, as it receives
  voice profiles.
- A rendered-fit count is an estimate from reference glyph widths. A slot
  whose fit must be exact belongs in a hard limit, measured in characters or
  line breaks.

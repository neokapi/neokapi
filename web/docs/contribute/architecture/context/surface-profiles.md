---
id: surface-profiles
sidebar_position: 13
title: "Surface profiles"
description: "Architecture decision: a surface profile describes a rendering environment: a form factor, a modality, and the typical text length for each slot kind. Profiles and the allowance per language are stored in the project's context store and written through the operation log. A channel refers to a surface and contains no numbers. Surface guidance only reports, unless a person marks a slot to fail. Hard limits come from the slot."
keywords: [surface profile, surface, form factor, modality, slot kind, guidance, hard limit, allowance, context store, length check, architecture decision, neokapi]
---

import { TypeDiagram } from "@neokapi/docs-shared";

# Surface profiles

## Summary {#summary}

A **surface profile** describes one environment where text is rendered: a
phone screen, a watch face, a notification, a voice assistant. It records the
**form factor** and the **modality** (screen, notification or speech). For
each **slot kind** (button, tab, label, heading, title, toast,
notification-title, body, or another slug) it records how much text such a
slot typically fits. On a screen the unit is characters and lines. On a speech
surface the unit is words or seconds.

Surface profiles and the **allowance per language** are context assets. They
are stored in the project's context store beside the voice profiles and terms.
Every change is a `surface.write` operation in the project's log, and the
projector (`core/projector`) applies it. `kapi context surface` creates, edits,
lists and shows them.

The recipe contains coordinates and slot kinds, and no number. A channel
refers to a surface with `surface:` beside `modality:`, and neither key
contains a number
([Coordinates and governance](coordinates-and-governance.md#what-governance-binds)).
kapi ships no surface profile, and no slot has a default number.

## Context {#context}

A character limit on a whole channel does not match any real slot. A mobile
app has buttons, headings and body text, and each has a different amount of
space. The typical space depends on the pair of a surface and a slot kind. A
design system defines it once for every project that renders on that surface.
The exact space, where one exists, belongs to the slot itself, and the slot's
own source is where it is recorded.

<TypeDiagram
  caption="A channel refers to a surface. The context store holds the surface profile, with guidance for each slot kind, and the allowance. The block's kind selects the guidance. Hard limits come from the slot."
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
        { name: "kind", type: "format, selector, item or key" },
        { name: "hard limit", type: "slot source, or a decision" },
      ],
    },
  ]}
  edges={[
    { from: 0, to: 1, label: "refers to" },
    { from: 2, to: 1, label: "kind selects" },
  ]}
/>

## Decision {#decision}

### The profile {#the-asset}

A surface profile records a form factor and a modality. For each slot kind it
gives the typical length of a slot in characters, lines, words or seconds,
each with its strength markings. It may also record a measure: the line width
and the font of the surface. A speech surface records a speaking rate, which
converts a word count into seconds. The fields are listed in
[Note: Surface profiles](../../implementation/context/surface-profiles.md#the-profile).

### Rendered fit {#rendered-fit}

When a profile has a `measure` with a width and a font size, a slot's
`max_lines` applies to the number of lines the text wraps to at that width.
Line breaks in the text are not what is counted. The measurement is an
extension point. kapi does not have the surface's font, so it measures with
reference glyph widths, and the result is an estimate of the rendered fit. A
finding measured this way states the width and font (`3 lines at 320px in
Inter 16px`) and has `rendered: true`. A hard `max_lines` from a format is
still counted in line breaks. The measure is part of the profile's digest, so
a change to it changes the fingerprint of every point on the surface. The
wrapping rules and the reference fonts are in
[Note: Surface profiles](../../implementation/context/surface-profiles.md#measuring-rendered-fit).

A design system can define its typography and component sizes in a W3C Design
Tokens (DTCG) file. Such a file can seed a profile. `kapi context surface
tokens` reads the file and writes a proposed profile YAML. Each number in it
records the token it came from. kapi stores nothing until a person reviews the
file and imports it as one `surface.write`. Resolution never reads a tokens
file. The mapping is in
[Note: Surface profiles](../../implementation/context/surface-profiles.md#seeding-from-design-tokens).

The store keeps the profiles and the allowance. They are written only through
the operation log, so a rebuild replays them from the log. The host attaches
them to a loaded recipe before it resolves a point. A surface id with no
stored profile is still a coordinate: the prompt and the query results include
it, and no guidance applies. Storage details are in
[Note: Surface profiles](../../implementation/context/surface-profiles.md#storage).

### Strength {#strength}

- **Guidance** from a surface profile only reports. It fails only when a
  person marks the slot `fails: true`, and `advisory: true` beside it takes
  precedence. This is the same strength rule as for a tone rule
  ([Voice profiles](voice-profiles.md)).
- **Hard limits** fail. They come from the slot: from a format's facts
  (`maxwidth` in characters, `DisplayHint.MaxLength`), a fixed-width text box
  in a design file, or a limit declared in the source code beside the text.
  A slot whose source cannot carry one gets it as a decision in the context
  store. The strictest limit applies. Guidance never becomes a hard limit.
- The **allowance** widens every character limit for its language, both hard
  limits and guidance.

### The slot kind {#the-slot-kind}

The block's kind selects the guidance. kapi takes the kind from these sources,
in order:

1. The format's fact (`DisplayHint.ContentType`). For source code, the
   extractor maps each component of a design system to a kind once: a
   `Button` is a button on every screen.
2. A recipe selector, for the blocks it matches by key, by appearance or by
   a reader's property.
3. The content item's hint (`constraints: {kind: button}`).
4. The block's key, when its first segment is a kind the surface declares
   (`button.save`, `buttons/save`).

The format's fact comes first because it describes the slot itself. When a
selector names a different kind for a block, `kapi check` reports it, since
one of the two is wrong.

### Consumers {#where-it-is-read}

`constraint.Constraint` contains the resolved surface, its profile and the
allowance. Every consumer of the point's constraint reads them from there,
with no second lookup. The consumers are:

- the length check;
- the translate prompt, which includes the surface, the kind, the hard limit
  as a rule and the guidance as a target;
- the review model;
- the by-location query and the rules files;
- the governing fingerprint, which includes the whole guidance table and the
  language's allowance.

## Consequences {#consequences}

- A project records each number once, in the place where it applies: the
  design's typical lengths in the context store, and a slot's exact limit in
  the slot's own source or as a decision on the block.
- A guidance overrun is a report for a person to assess. A slot overrun is a
  failure. Marking a slot `fails: true` is a recorded change to the context
  store.
- The server receives surface profiles with the context store, in the same way
  as voice profiles.
- A rendered-fit count is an estimate from reference glyph widths. If a slot's
  fit must be exact, give it a hard limit, measured in characters or line
  breaks.

## Implementation notes {#implementation-notes}

- [Surface profiles](../../implementation/context/surface-profiles.md): the profile's fields, the rendered-fit measurement,
  seeding from design tokens, and storage.

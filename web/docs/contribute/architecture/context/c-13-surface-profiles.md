---
id: c-13-surface-profiles
sidebar_position: 13
title: "C-13: Surface profiles"
description: "Architecture decision: a surface profile describes a rendering environment (a form factor, a modality, and per slot kind the typical length a slot holds). A channel names one by id and carries no numbers. Surface guidance reports unless a person marks a slot to fail; hard limits come only from the slot. kapi ships no surface profile and no default numbers."
keywords: [surface profile, surface, form factor, modality, slot kind, guidance, hard limit, allowance, length check, architecture decision, neokapi]
---

import { TypeDiagram } from "@neokapi/docs-shared";

# C-13: Surface profiles

## Summary

A **surface profile** describes one environment text is rendered in: a phone
screen, a watch face, a notification, a voice assistant. It states the
**form factor**, the **modality** (screen, notification or speech), and for
each **slot kind** (button, tab, label, heading, title, toast,
notification-title, body, or another slug) how much text such a slot
typically holds. On a screen that is characters and lines; on a speech
surface it is words or seconds.

A recipe declares surface profiles under the top-level `surfaces:` key, by id.
A channel names one with `surface:`, beside its `modality:`. Both are
coordinates and carry no numbers. A profile's `surface:` and
`defaults.surface` bind one for a channel that names none
([C-02](c-02-coordinates-and-governance.md#what-governance-binds)).

kapi ships no surface profile, and no slot has a default number. A project
writes the numbers its own design holds.

## Context

A character limit on a whole channel describes no real slot. A mobile app has
buttons, headings and body text, and each has its own room. The numbers belong
to the pairing of a surface and a slot kind, and the hard limit, where one
exists, belongs to the slot itself.

<TypeDiagram
  caption="A channel names a surface profile, which gives guidance per slot kind. The block's kind selects the guidance. Hard limits come from the slot: the content item and the format."
  boxes={[
    {
      name: "Channel",
      col: 0,
      role: "io",
      fields: [
        { name: "surface", type: "surface id" },
        { name: "modality", type: "screen, notification, speech" },
      ],
    },
    {
      name: "Surface profile",
      col: 1,
      role: "qa",
      fields: [
        { name: "form_factor", type: "phone, watch, …" },
        { name: "slots", type: "kind → guidance" },
        { name: "measure", type: "width, font" },
      ],
    },
    {
      name: "Block",
      col: 2,
      role: "translate",
      fields: [
        { name: "kind", type: "item, format or key" },
        { name: "hard limit", type: "item or format" },
      ],
    },
  ]}
  edges={[
    { from: 0, to: 1, label: "names" },
    { from: 2, to: 1, label: "kind selects" },
  ]}
/>

## Decision

### The asset

`core/surface.Profile` holds `form_factor`, `modality`, `words_per_minute`,
`slots` and `measure`. A slot (`surface.Slot`) holds `max_chars`, `max_lines`,
`max_words` and `max_seconds`, with `fails` and `advisory`. `measure` records
a line width in pixels and a font family and size, for a measurement of
rendered fit. The measurement is an extension point (`surface.Measurer`); none
is registered, so guidance is counted in characters and lines. A speech
surface's `words_per_minute` turns a word count into seconds.

A surface id the recipe declares no profile for is still a coordinate: the
prompt and the answers name the surface, and no guidance applies. Once a recipe
declares any surface profile, every id it binds must name one, so a misspelt id
fails on load. A binding takes the forms a voice binding takes, the id alone
or `{profile: <id>}`. A path is rejected, and so is `pack:`, because no
built-in surface profiles ship.

### Strength

- **Guidance** from a surface profile reports. It fails only when a person
  marks the slot `fails: true`, and `advisory: true` beside it still wins: the
  strength rule of a tone rule ([C-07](c-07-voice-profiles.md)).
- **Hard limits** fail. They come only from the slot: a format's facts
  (`maxwidth` in characters, `DisplayHint.MaxLength`) and an exact
  `max_chars` or `max_lines` on a content item. The strictest wins, and
  guidance never becomes a hard limit.
- The **allowance** per target language (`allowance: {nb: 15%}`) is declared
  under `defaults.constraints` and a profile's `constraints:`, and widens every
  character limit for its language, hard and guidance alike.

### The slot kind

The block's kind selects the guidance. It comes from, in order: the content
item's selector (`constraints: {kind: button}`), the format's fact
(`DisplayHint.ContentType`), and the block's key when its first segment names
a kind the surface declares (`button.save`, `buttons/save`). A connector that
reports where a string renders is a later source.

### Where it is read

`constraint.Constraint` carries the resolved surface and its profile, so every
consumer of the point's constraint reads the guidance with no second lookup:
the length check, the translate prompt (the surface, the kind, the hard limit
as a rule and the guidance as a target), the review model, the by-location
answer and the rules files, and the governing fingerprint, which folds in the
whole guidance table. A push carries the collection point's constraint with the
profile resolved into it.

## Consequences

- A project states each number once, where it is true, and a channel stays a
  description of where content ships.
- A guidance overrun is a report a person weighs; a slot overrun is a failure.
  Marking a slot `fails: true` is a decision a person records in the recipe.
- Rendered-fit measurement needs a `Measurer` before a profile's `measure`
  affects a check.

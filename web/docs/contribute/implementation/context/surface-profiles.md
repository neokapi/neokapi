---
sidebar_position: 12
title: "Surface profiles"
description: The surface profile's fields, how rendered fit is measured with reference glyph widths, how a profile is seeded from a W3C Design Tokens file, and where profiles and the allowance are stored.
architecture: ../../architecture/context/surface-profiles.md
keywords: [surface profile, surface.Profile, surface.Slot, rendered fit, surface.Measurer, design tokens, DTCG, allowance, implementation note, neokapi]
---

# Surface profiles

Implements [Surface profiles](../../architecture/context/surface-profiles.md).

The profile record, the rendered-fit measurement, the tokens reader and the
storage behind a surface profile.

## The profile {#the-profile}

`core/surface.Profile` holds `form_factor`, `modality`, `words_per_minute`,
`slots` and `measure`. A slot (`surface.Slot`) holds `max_chars`, `max_lines`,
`max_words` and `max_seconds`, with `fails` and `advisory`. `measure` records
a line width in pixels and a font family and size. A speech surface's
`words_per_minute` turns a word count into seconds.

## Measuring rendered fit {#measuring-rendered-fit}

The measurement is an extension point (`surface.Measurer`), and
`core/surface/fit` registers the one the length check uses. It wraps text
the way a browser wraps `white-space: normal` text: at spaces, between two
East Asian wide characters, and inside a word only when the word alone is
wider than the line.

kapi does not have the surface's font, so the glyph widths come from a
reference face: Go Mono when the family name reads as monospace, and Go
Regular, a proportional sans, otherwise. A glyph neither face holds counts as
one em when it is East Asian wide and half an em otherwise. The count is an
estimate of the rendered fit, close for a sans or monospace interface font and
rougher for a condensed or display face.

## Seeding from design tokens {#seeding-from-design-tokens}

`kapi context surface tokens` reads a W3C Design Tokens (DTCG) file and writes
a proposed profile YAML: the measure from the body text's font family, font
size and line width, and slot guidance from component tokens named as a
character or line limit. Each number names the token it came from. The reader
sits in the host (`host.ProposeSurfaceFromTokens`).

## Storage {#storage}

The store keeps the profiles and the allowance in their own tables of the
voice subsystem's database, written only by the projector, and a rebuild
replays them from the log. The host attaches them to a loaded recipe
(`KapiProject.UseContextAssets`) before it resolves a point.

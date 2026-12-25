---
sidebar_position: 12
title: "Surface profiles"
description: The fields of a surface profile, how kapi measures rendered fit with reference glyph widths, how to seed a profile from a W3C Design Tokens file, and where kapi stores profiles and the allowance.
architecture: ../../architecture/context/surface-profiles.md
keywords: [surface profile, surface.Profile, surface.Slot, rendered fit, surface.Measurer, design tokens, DTCG, allowance, implementation note, neokapi]
---

# Surface profiles

Implements [Surface profiles](../../architecture/context/surface-profiles.md).

This note covers the profile record, the rendered-fit measurement, the tokens
reader and the storage for surface profiles.

## Profile fields {#the-profile}

`core/surface.Profile` has the fields `form_factor`, `modality`,
`words_per_minute`, `slots` and `measure`. A slot (`surface.Slot`) has the
fields `max_chars`, `max_lines`, `max_words` and `max_seconds`, plus `fails`
and `advisory`. `measure` stores a line width in pixels, a font family and a
font size. For a speech surface, kapi uses `words_per_minute` to convert a
word count into seconds.

## Measuring rendered fit {#measuring-rendered-fit}

The measurement is an extension point (`surface.Measurer`).
`core/surface/fit` registers the measurer that the length check uses. It wraps
text the way a browser wraps `white-space: normal` text. It breaks lines at
spaces and between two East Asian wide characters. It breaks inside a word
only when the word alone is wider than the line.

kapi measures with a reference face in place of the surface's own font. It
uses Go Mono when the family name looks like a monospace font, and Go Regular,
a proportional sans, for any other family. A glyph that is in neither face
counts as one em if it is East Asian wide, and as half an em otherwise. The
result is an estimate of the rendered fit. It is close for a sans or monospace
interface font and less accurate for a condensed or display face.

## Seeding from design tokens {#seeding-from-design-tokens}

`kapi context surface tokens` reads a W3C Design Tokens (DTCG) file and writes
a proposed profile as YAML. It takes the measure from the font family, font
size and line width of the body text. It takes slot guidance from component
tokens whose names mark them as a character or line limit. The YAML records
the source token for each number. The reader is in the host
(`host.ProposeSurfaceFromTokens`).

## Storage {#storage}

The store keeps the profiles and the allowance in separate tables in the
voice subsystem's database. Only the projector writes these tables. A rebuild
replays them from the log. The host attaches them to a loaded project manifest
(`KapiProject.UseContextAssets`) before it resolves a point.

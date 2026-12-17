---
sidebar_position: 3
title: Brand tokens and the documentation palette
description: Where the brand colours are defined, how the documentation sites and the diagram kit get their colours from them, and what the drift gate asserts.
architecture:
  - ../../architecture/surfaces/kapi-desktop.md
  - ../../architecture/assurance/testing-and-documentation.md
---

# Brand tokens and the documentation palette

Implements [Kapi Desktop](../../architecture/surfaces/kapi-desktop.md) and [Testing and documentation](../../architecture/assurance/testing-and-documentation.md).

This repo ships two brands. Each brand is defined in exactly one file under
`packages/ui/src/styles/`:

| File | Brand | Who imports it |
| --- | --- | --- |
| `kapi-colors.css` | kapi teal palette | Kapi Desktop, the Kapi Storybook, the kapi documentation site |
| `theme-colors.css` | Rainlight | The bowrain app shells, landing page and documentation site |
| `semantic-colors.css` | Neither | Imported by both, and by nothing on its own |

The kapi palette uses teal accents that echo the existing neokapi logo in
`web/static/img/logo.png` and `hero-logo.png`, with neutral surfaces. The light
page is white (`#ffffff`) with deep teal primary actions (`#0f716d`) and charcoal
text (`#242526`). Dark mode pairs charcoal (`#1b1b1d`) with lighter teal actions
(`#78c9c5`) and dark button text (`#172322`). These sRGB values are derived from
the canonical OKLCH tokens and are never maintained separately.

Primary-button text contrast is 5.83:1 in light mode and 8.43:1 in dark mode.
Body, muted, secondary and accent text pairs also reach at least 4.5:1. The
documentation bridge separately verifies its text and diagram roles against
page, card and code backgrounds. Bowrain keeps its Rainlight palette. Shared
judgement and coordinate colors keep the same meaning.

`semantic-colors.css` contains the tokens for what a colour *means*, separate
from how a product looks: the judgement colours (`--success`, `--warning`,
`--info`) and one hue per coordinate axis. An approve button is the same green
on every surface, so these values are shared by both brands. See
`packages/ui/docs/judgement-colours.md`.

Each brand file also declares its faces, `--brand-font-sans`,
`--brand-font-mono` and, where the brand has one, `--brand-font-display`. An
app's `@theme inline` block maps Tailwind's `--font-*` onto them instead of
repeating the stack.

## The bridge {#the-bridge}

Docusaurus takes its colours from Infima's `--ifm-*` variables, and the diagram
kit takes them from its own `--kdx-*` variables. Neither supports OKLCH, so
`packages/docs-palette` computes an sRGB bridge from the brand tokens and
commits it:

| Generated file | Computed from |
| --- | --- |
| `web/src/css/palette.generated.css` | `kapi-colors.css` |
| `packages/docs-shared/src/diagram/palette.generated.css` | `kapi-colors.css` |
| `bowrain/web/docs/src/css/palette.generated.css` | `theme-colors.css` |

Each site's `custom.css` imports its generated file and contains only the rules
that are not colours. The diagram kit's file is its built-in default, and a
Storybook story renders with it. A site with a different brand declares the
same `--kdx-*` properties at a higher specificity. The drawing then uses the
colours of its page, in whatever order the stylesheets load.

`make generate-docs-palette` rewrites all three. `make check-docs-palette`
regenerates in memory and fails on a stale file; it runs in `make lint`, in
`make pre-push`, and in the Reference Data Drift Gate workflow.

## What is computed, and how {#what-is-computed-and-how}

Surface colours are copied directly: the page, the card, the border, the band
behind inline code. Three things are derived.

**The primary ramp.** Infima requires seven steps, `--ifm-color-primary` plus a
`dark`/`darker`/`darkest` and `light`/`lighter`/`lightest` around it. The base
is the brand primary, moved along its own lightness axis until it meets WCAG AA
against the lowest-contrast of the three backgrounds it can appear on. The six
steps are fixed multiples of that lightness. A brand primary chosen for a
button on a card is usually too light for a link on a page. The search
corrects this.

**The diagram roles.** `--kdx-io` uses the brand primary. The other five each
use a hue from the semantic tokens, so a role means the same thing on both
sites.

| Role | Hue from | Represents |
| --- | --- | --- |
| `io` | the brand primary | readers and writers |
| `annotate` | `--axis-brand` | annotators and overlays |
| `translate` | `--axis-language` | translators and targets |
| `check` | `--warning` | checks and enforcement |
| `resource` | `--success` | the content memory and terms |
| `plugin` | `--axis-product` | the plugin system |

All six use the same lightness and chroma per theme, so a diagram with several
of them looks consistent.

**The faces.** `--ifm-font-family-base` and `--ifm-font-family-monospace` come
from the brand's `--brand-font-*`, and the diagram kit's `--kdx-mono` from the
same monospace stack.

## What the tests assert {#what-the-tests-assert}

`packages/docs-palette` has its own suite, run against the real palettes:

- Every step of the primary ramp is lighter than the one below it.
- Links, body text, headings, muted text and every diagram accent meet WCAG AA
  (4.5:1) against the page, the card and the code band, in both themes.
- Each committed file matches what its brand tokens render to, and a second
  render is byte-identical to the first.
- The output contains no timestamp and no path from outside the repo. The kapi
  site's file never mentions bowrain, which `make check-docs-bowrain-clean`
  checks for.

A generated file is a tracked file, so the repo formatter processes it like any
other file. The renderer wraps a long declaration the same way the formatter
would. The tree therefore stays a fixed point of both
`make check-fmt-fixed-point` and the drift gate.

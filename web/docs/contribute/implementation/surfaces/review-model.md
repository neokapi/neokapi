---
sidebar_position: 5
title: "Review model: shared rendering"
description: "The React packages that render the review model: one card per layer in @neokapi/ui-primitives, and the parts each review shell renders itself."
architecture: ../../architecture/surfaces/context-centric-review.md
keywords: [review model, review cards, PointCard, LayerCard, "@neokapi/ui-primitives", implementation note]
---

# Review model: shared rendering

Implements [the review model](../../architecture/surfaces/context-centric-review.md).

## Shared rendering {#shared-rendering}

All review surfaces share the same rendering code. `@neokapi/ui-primitives`
has one card per layer in `packages/ui/src/components/review/`:

- `PointCard`
- `NeighbourhoodCard`
- `HistoryCard`
- `JudgementCard`, which contains the AI pre-review
- `ProvenanceCard`

Each card is built on the folding `LayerCard`. Each card takes its layer of the
generated model as its prop.

A review shell passes its layers to the cards and renders the rest itself.
Kapi Desktop's `TextPane` renders the text in its document, the buttons to
decide, the editor and the AI actions. A REST review surface (`TranslationDetail`) renders the
document around the block, the anchored marks on the target, the editor of the
target, the re-check, and the term and voice-rule dialogs. They pass the platform's own rows to the cards as extra props: the
term hits, the score against the bar, the latest block note, and the check
issues on the error and warning scale.

When a checkout or a server leaves a row empty, the card leaves the row out, and
a card with no row draws nothing. The same block then looks the same on either
surface. The cards define the origin kinds, the
decision states, the tone of a finding and the neutral chip for a term rule, in
one place.

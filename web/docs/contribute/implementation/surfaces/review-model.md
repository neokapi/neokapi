---
sidebar_position: 5
title: "Review model: shared rendering"
description: "The React packages that render the review model: one card per layer in @neokapi/ui-primitives, the parts each review shell renders itself, and the @neokapi/review queue package with its DOM-free rules entry."
architecture: ../../architecture/surfaces/context-centric-review.md
keywords: [review model, review cards, PointCard, LayerCard, "@neokapi/review", "@neokapi/ui-primitives", implementation note]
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
Kapi Desktop's `ReviewPage` renders the verdict bar, the AI actions and the
source-block pane. The REST review surfaces render the target editor, the
anchored marks on the target, the re-check, and the term and voice-rule
dialogs. They pass the platform's own rows to the cards as extra props: the
term hits, the score against the bar, the latest block note, and the check
issues on the error and warning scale.

When a checkout or a server leaves a row empty, the card draws its empty state. The same block
then looks the same on either surface. The cards define the origin kinds, the
decision states, the tone of a finding and the neutral chip for a term rule, in
one place.

The review queue around the cards is `@neokapi/review` (`packages/review`). It
is built on the editor package `@neokapi/editor` ([the visual editor data
model](../../architecture/surfaces/visual-editor.md)). The rules for verdicts,
blockers, grouping and navigation are in the `@neokapi/review/model` entry. That
entry imports no React, so a client without a DOM can apply the same rules to
the same model.

---
sidebar_position: 5
title: "Review model: shared rendering"
description: "The React packages that render the review model: one card per layer in @neokapi/ui-primitives, what each review shell keeps for itself, and the @neokapi/review queue package with its DOM-free rules entry."
architecture: ../../architecture/surfaces/context-centric-review.md
keywords: [review model, review cards, PointCard, LayerCard, "@neokapi/review", "@neokapi/ui-primitives", implementation note]
---

# Review model: shared rendering

Implements [the review model](../../architecture/surfaces/context-centric-review.md).

## Shared rendering {#shared-rendering}

The rendering is shared. One card per layer is in `@neokapi/ui-primitives`
(`packages/ui/src/components/review/`: `PointCard`, `NeighbourhoodCard`,
`HistoryCard`, `JudgementCard` with the AI pre-review inside it, and
`ProvenanceCard`, each on the folding `LayerCard`), and each card takes its
layer of the generated model as its prop. A review shell hands its layers to
the cards and keeps what is its own: Kapi Desktop's `ReviewPage` owns the
verdict bar, the AI actions and the source-block pane; the REST review surfaces
own the target editor, the anchored marks on the target, the re-check and the
term and voice-rule dialogs, and pass the platform's own rows (the term hits,
the score against the bar, the latest block note, the check issues on the
error and warning scale) as the cards' extra props. A row a venue leaves empty
draws the card's own empty case, so the same block reads the same way on either
surface. The origin kinds, the decision states, the tone a finding takes and
the neutral chip a term rule takes are all named once, in the cards.

The queue around the cards is `@neokapi/review` (`packages/review`), built on
the editor package `@neokapi/editor` ([the visual editor data model](../../architecture/surfaces/visual-editor.md)). Its rules
for verdicts, blockers, grouping and navigation sit under the
`@neokapi/review/model` entry, which imports no React, so a client without a
DOM applies the same rules to the same model.

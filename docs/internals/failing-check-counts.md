# Failing-check counts: convergence derive and the review deck

Status: the founder accepted every recommendation of the proposal on
2026-12-20. Nothing here is built yet. Paths were checked on `main` at
`125587bb7`.

Issue #4361 records that, for one stream, a convergence run reported 270
failing checks and the review deck reported 950. The two numbers count
different things, and nothing on either surface says so. This note states
what each one counts and proposes how to make them agree where they should.

## What the run counts

`FailingChecks` on a convergence run comes from the derive pass
(`bowrain/server/convergence_orchestrator.go`, `countFailingBlocks`). It
counts, per language:

- every translatable block of the stream, in an item outside the project's
  source-only collections;
- only in a language at full coverage. A language below full coverage is
  pending on production, and its checks do not run;
- skipping each item that waits for a person in that language
  (`needsPerson.skip`, `bowrain/server/convergence_needs_person.go`);
- a block fails when its target has an error-severity finding under the
  checks resolved at the item's point (`derivePointChecks.fails`,
  `jobs.ResolvePointChecks`). The point binds the voice profile, terms and
  check settings of the item's collection and coordinates.

Approved and established translations are counted like any other: the run
asks whether the content passes, not whether it waits for review.

## What the deck counts

The deck's failing count is the per-page `findings` column of
`ListReviewDeckPagesByLocale` (`bowrain/store/review_deck.go`). It counts:

- translations in the deck: a non-empty target of a translatable block, in
  any language the deck is asked for, whatever its coverage;
- excluding translations whose fresh facts place them in a group outside the
  deck (`reviewDeckWaiting`, a group rank below 0), so settled translations
  are not counted;
- a translation fails when its stored facts are fresh and hold at least one
  failing finding (`f.failing > 0`). `deckFactsFor`
  (`bowrain/server/handlers_review_deck.go`) computes the facts from:
  - the standard checks with no point: `standardFindings(ctx, b,
    pointChecks{TargetLocale: loc})`. No voice profile, terms or check
    settings of the item's collection apply;
  - the project-wide terms gate (`termGate.verdict`), where a violation
    counts as one failing finding.

## Where the two differ

| Difference | Run | Deck |
| --- | --- | --- |
| Languages below full coverage | not counted | counted |
| Items waiting for a person | not counted | counted |
| Approved and established translations | counted | not counted once settled |
| Checks applied | resolved at the item's point | standard set plus project-wide terms |
| Unit | block per language | translation (block per language) |

Source-only collections are not a real difference: their blocks hold no
targets, so the deck has no rows for them.

Three of these rows are differences of scope. They answer different
questions ("does the content pass" against "what waits for a reviewer"), and
each surface is right for its question. The checks row is a difference of
rules: the same translation can fail on one surface and pass on the other.

## Proposal

1. **One set of rules.** Classify the deck with the checks resolved at the
   item's point, as derive does: `jobs.ResolvePointChecks` per item and
   language, with a cache like `derivePointChecks`. The deck's term verdict
   then comes from the point's terms rather than the project-wide gate. Facts
   computed under the old rules must not stay fresh, so the change bumps the
   policy key the facts are stored under, and every deck reclassifies once. The expiry spread from #4589 does not apply
   to that one sweep.
2. **Name the scope on each surface.** The run's count reads as failing
   translations in fully covered languages. The deck's reads as failing
   translations waiting for review. The `kapi up` progress line, the run
   view and the deck header each say which they show.
3. **Keep the scope differences.** The run leaves out languages below full
   coverage and items waiting for a person, because those are pending for
   other reasons. The deck keeps them, because a reviewer can act on them.

After step 1, a translation fails on both surfaces or on neither. The counts
still differ by scope, and step 2 states the scope.

## Open items for #4361

- Agree on the proposal, then build step 1 with a test that classifies one
  translation on both paths and gets the same verdict.
- Step 2 touches the CLI progress line, the web run view and the deck header.

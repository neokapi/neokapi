# Render locations as a block signal

A design note for #4244. The founder accepted decisions 1 and 2 on
2026-12-20 and deferred decision 3. Context files replace all three: slot
facts are stated on the element or in a `.kapictx.yaml` beside the content,
and where a run showed a string is review context in the block's preview
hints (the coordinates and governance decision, "Context files").

## What exists

A `kapi.yaml` selector places blocks inside a content item by key globs and by
signals: globs over the properties a reader or connector records on a block
(`project.BlockSelector`, `constraint.BlockRule`). The signals in use today
come from formats, for example `androidxml.product`, and from the Figma
connector's `figma.frame`. When several selectors match one block,
`Constraint.AtBlock` holds the block to all of them at once (`Strictest`).

The surface profiles decision lists the sources of a block's slot kind and
says that a connector reporting where a string renders can be added later.

No reader or connector records where a string renders today.

## The property

`render.location` is the place a string was seen in the running product,
written as a `/`-separated path from the outermost container inward:
`settings/account/save-button`. A selector matches it with the same glob as
any other signal: `render.location: "settings/*"`.

## One string in several places

One source string often renders in several places ("Save" on every form). The
issue leaves open whether the property holds every place or whether the block
sits at several points. This note proposes the first:

- **The property holds every location, one per line.** A location path never
  contains a newline, so the encoding needs no escaping. The lines are sorted
  and deduplicated, so the value is stable for the transfer hash.
- **A signal glob matches when any line matches.** `BlockRule.Matches` splits a
  property value on newlines before it compares. Every signal recorded today
  is a single line, so their matching does not change.
- **A block that matches several selectors is held to all of them.** This is
  the current `Strictest` rule, so a "Save" seen in a narrow toolbar and on a
  wide form gets the toolbar's limit.

The alternative, one point per location, changes the point model: a block
would have several governing fingerprints, and every consumer of
`constraint.Constraint` (the length check, the translate prompt, the review
model, the rules files) would have to choose between them. The strictest-wins
rule already answers the question the alternative raises.

## Where locations come from

Our own apps are the first source, because the build already marks each
rendered string with its block:

- **Web apps built with `@neokapi/i18n-react`.** A build with `review: true`
  stamps `data-kapi-id` on each element that renders a block. A collector
  walks a running build (the Playwright end-to-end suites already visit every
  screen), and for each `[data-kapi-id]` element records the route pattern and
  the nearest landmark (its ARIA role and accessible name). It writes `render-locations.json`, a map of block hash to
  sorted locations, beside the app's KBF catalogs.
- **The mobile app.** React Native has no DOM. A development build records in
  the runtime lookup: each lookup of a block hash adds the current Expo Router
  pathname. A Maestro run writes the same map.
- **Extraction** reads `render-locations.json` when it is present and writes
  `render.location` on each block it covers. A block the collector did not see
  has no property, and selectors that name the signal skip it.

A Bowrain connector for a CMS can record locations later, for example a page
path and a field. It adds nothing a key does not already say for WordPress and
HubSpot today, so it is not the first step.

## Decisions

1. Accepted: one property with one location per line, matched by any line,
   with the strictest-wins rule for blocks several selectors match.
2. Accepted: the app collectors are the first source, web first, mobile
   second.
3. Deferred: whether the location map is committed beside the catalogs
   (reviewed in pull requests) or produced in CI on each run (always current,
   never reviewed). The collector takes the choice from a `kapi.yaml` setting, so
   either answer needs no change to the collector.

## Done when

- `BlockRule.Matches` matches multi-line signal values by any line, with tests.
- One app's catalogs carry `render.location`, and a selector in `kapi.yaml`
  places blocks by it in `kapi check`.
- The surface profiles decision lists render locations as a source of the slot
  kind, and the coordinates decision names the signal.

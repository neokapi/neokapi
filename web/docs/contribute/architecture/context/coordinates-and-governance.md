---
id: coordinates-and-governance
sidebar_position: 2
title: "Coordinates and governance"
description: "Architecture decision: content sits at a point in the context space. Two structural axes, the product and the channel, are derived from the recipe; declared axes such as brand and mode are stated once and inherited. A point resolves through layers from the project defaults down to the block. Governance (voice, terms, surface and constraints) binds at points, and one resolver returns what applies at a point, at an instant, for every caller. Facts about spans of words are overlays, not points."
keywords: [coordinates, context space, governance, points, profiles, channels, brand, mode, axes, geo, range, validity, constraints, surface profile, span facts, voice profile, neokapi, architecture decision]
---

import { AxisLadderDiagram, TypeDiagram } from "@neokapi/docs-shared";

# Coordinates and governance

## Summary {#summary}

Content is written for a **point** in the context space: where it ships and for
whom. Two axes are **structural**. A key under `profiles:` is the **product**,
and the channels that profile declares are the **channel** values it can carry.
The other axes are **declared**: a project names the dimensions its content
varies along (a brand, a document mode, a market) once under
`defaults.coordinates`, and a collection or content item that sits elsewhere
overrides only the axis it differs on. The `axes:` block can type a declared
axis as a closed list, an ordered list, a range or a geo axis of places.

A point resolves through layers, from the project defaults down to the content
item today and down to the **block** by decision. A block may sit at several
points.

**Governance** binds at points: a voice profile, terms, a surface profile, and
constraints on the slot the text fills. One function, `ResolveGovernanceFor`,
returns what applies at a point, at an instant, and every caller goes through it: a
run, a check, a push and the by-location retrieval answer. A binding outside its
validity window is skipped as if undeclared, and the transition is reported.

Facts about spans of words inside a block (a quotation in another language, a
legal passage, a product name) are overlays on the content
([the content model](../foundations/content-model.md#span-facts)), never points.
Governance resolves at the block's point, and its rules may target span kinds.

## Context {#context}

A project is not always one voice, and a voice does not read the same
everywhere. One repository can ship several products, and a single strings file
can feed a mobile app and a desktop app with different length limits. A
project-wide binding applies to the wrong content part of the time.

A free-form taxonomy declared beside the collections that use it drifts out of
step with them. Deriving the structural axes from what the recipe already
declares removes the taxonomy: the profile that governs a product and the
channels it ships on are one declaration. The axes a project names for itself
are stated once and inherited, as `defaults.voice` is a default with a
per-collection override.

## Decision {#decision}

### The structural axes {#the-structural-axes}

```yaml
profiles:
  northsea:
    channels: [docs, app]
  acme:
    channels: [docs, landing]
    voice:
      profile: acme-2026

collections:
  - name: northsea-docs
    channel: northsea/docs
  - name: acme-landing
    channel: acme/landing
```

A `channel:` is always written `profile/channel`, because a channel is a surface
of a product. A bare channel name is a load error that spells out the qualified
forms. A collection that binds no channel sits at the project's default point.

Profile names and channels are slugs: machine identifiers, never translated,
compared byte for byte. Either may carry a concept reference for display, and
resolution never reads it, so editing a term never moves governance.

The framework names the two structural axes `product` and `channel`. They are
derived from `channel:` and never written under `coordinates:` or `axes:`;
every coordinate edit rejects them, so a recipe cannot contradict its own
point.

A profile that binds no `voice:` is answered by the voice profile the store
holds under the profile's own name, before `defaults.voice`. Only governance is
scoped to a profile. Content memory and the decision record stay project-wide,
because a recycled translation and an approval are facts about a unit wherever
it is governed from.

### Declared axes {#declared-axes}

The coordinate map is open. The wire carries it as `map<string,string>`, the
context entry's hash folds it in sorted order, and the graph writes each axis
as a property.

```yaml
defaults:
  coordinates:
    brand: northsea
    mode: reference

collections:
  - name: northsea-tutorials
    channel: northsea/docs
    coordinates:
      mode: tutorial                 # moves on one axis; inherits the brand
    content:
      - path: "tutorials/first-steps/**/*.md"
        coordinates:
          audience: new-customers    # one item refines the collection's point
```

Two declared axes are spelled by the framework. `brand` is coarser than product: a workspace has brands, a brand has products, a
product ships channels. Brand is a coordinate: content sits at a brand as it
sits at a product, and the voice profile, terms and gates that apply there are
bound at the point. `mode` carries the kind of document in
the Diátaxis sense, with `tutorial`, `how-to`, `reference` and `explanation` as
conventional values. Style depends on mode: hedging is wrong in a tutorial and
right in an explanation.

### Declared axes can be typed {#declared-axes-can-be-typed}

An untyped axis is an open category: any slug is legal, and values match by
equality. The top-level `axes:` block types the axes that need more, and the
framework builds from it one axis space that every caller compares values
through:

| Kind | Values | An outer value contains an inner one by |
| --- | --- | --- |
| `category` (default) | any slug; `values:` closes the axis | equality |
| `ordered` | the declared `values:`, in order | equality |
| `geo` | place ids from the project's gazetteer ([Places](places.md)) | the inner place sits within the outer one |
| `range` | an interval: `13-17`, `65-`, or one number | interval inclusion |

A rule's scope is matched against a point by containment, from the scope to the
point: a rule scoped to `market: nordics` applies at `market: no`. A point's
own coordinates are single values. The axis space also reports whether two
values can overlap at all.
An axis absent from `axes:` stays an open category, so recipes without the
block load unchanged.

### Resolution layers, down to the block {#resolution-layers-down-to-the-block}

<AxisLadderDiagram
  rungs={[
    { grade: "1", name: "project defaults", gloss: "defaults.coordinates, defaults.voice" },
    { grade: "2", name: "governance axes", gloss: "product and channel from channel:" },
    { grade: "3", name: "collection", gloss: "its channel: and coordinates:" },
    { grade: "4", name: "content item", gloss: "its channel:, coordinates:, comments" },
    { grade: "5", name: "block", gloss: "format signals, selectors, render location" },
  ]}
  caption="The layers a point resolves through, coarsest first. Per axis the finest layer that sets a value wins."
/>

A point's coordinates are computed by overlaying the layers: the project's
defaults, the axes
derived from the governance resolved at the point, the collection that contains
it, and the content item whose path matches it. Per axis, the most specific
layer wins. An empty value leaves the broader value in place, because a blank
is an incomplete edit, and reading it as an erasure would let a typo move
content off its point. The item and collection are the ones governance
resolution uses, so coordinates and governance cannot disagree about where a
file sits.

Within a file, one block-level distinction is built: the comments in a file can
sit at a point of their own. An item's `comments.channel`, then
`defaults.comments.channel`, place a file's comments apart from the values its
reader extracts, so a style written for code comments applies to the comments
of a YAML file and leaves its values to the voice they ship under.

The block layer generalises this. A block's point comes from three sources:

- **format signals**: key prefixes, JSON paths, XLIFF attributes and
  design-tool frames that already say where a string ships;
- **recipe selectors** inside a content item, which place matching blocks of a
  file;
- **render locations** a connector reports, where a string was seen in the
  running product.

A block may sit at **several points**: one key in a shared strings file can
ship on mobile and on desktop. Hard limits then combine by taking the
strictest. A voice or term conflict between the points is reported and never
silently resolved by choosing one.

A **span never takes a point**. Text that ships on its own (a tooltip, a button
label, an alert) is its own block, and the reader or a recipe selector splits
it out. A span inside a block carries facts about its words, below.

Recipe selectors and format signals are built. A content item's `blocks:`
list matches blocks by key glob and by signal (`project.BlockSelector`). A
signal is a block property a reader or connector records (Android's
`androidxml.product`, XLIFF's `restype`, a Figma text's `figma.frame`), and a
selector's `signals:` match it by glob. Key prefixes and JSON paths are the
block's key, so `keys:` covers them. A selector's `channels:` place the
matching blocks at points of their own (`project.BlockPlacements`), each
resolved as the item's point with the selector's channel before the item's
(`GovernancePoint.Channel`). A selector's `constraints:` set the slot kind and
hard limits of its blocks, and a block two selectors match is held to the
strictest of them (`constraint.AtBlock`). The point's fingerprint folds the
selectors in. The check holds a placed block to each of its points, names
the point on every finding, and reports `voice.points-conflict` when the
points bind different voice profiles.

The producers (translate by an AI or an MT engine, and recycle) draft and
stamp a placed block under the governance of its point. The host injects
each placement's voice profile, term rules, constraint and point into the
step as `placements`, and `profile.PlacedAt` chooses per block: the file's
own governance for a block no selector places, the placement's for a block
one places, and for a block at several points the file's own voice and
point, the strictest of the placements' constraints, and every term rule and
keep_span rule in force at any of its points. The draft's origin names the
voice it was drafted under. The staleness
gate and a recorded decision recompute a block's context through the same
function, so a draft is judged against the governance it was made under.
The AI producer packs no batch across two points.

:::note[Decided, not yet built]
Render locations as a point source are not built: no connector reports
where a string was seen in the running product. A connector that does
records the location as a block property, and a selector's `signals:` place
the block by it (#4244). A hosted venue folds one governance fingerprint per
document or collection and does not yet recompute a placed block's context.
Tracked in #4251.
:::

### Three levels: point, span facts, governance {#three-levels-point-span-facts-governance}

<TypeDiagram
  caption="A block sits at one or more points. Governance binds at points, and its rules may target span facts, which overlay the block's runs."
  boxes={[
    {
      name: "Governance",
      col: 0,
      role: "qa",
      fields: [
        { name: "voice", type: "voice profile" },
        { name: "terms", type: "terms store" },
        { name: "surface", type: "surface profile" },
        { name: "constraints", type: "allowance, slot limits" },
        { name: "span rules", type: "by span kind" },
      ],
    },
    {
      name: "Point",
      col: 1,
      role: "io",
      fields: [
        { name: "product, channel", type: "structural" },
        { name: "surface, modality", type: "channel coordinates" },
        { name: "brand, mode, …", type: "declared axes" },
      ],
    },
    {
      name: "Span fact",
      col: 1,
      role: "annotate",
      fields: [
        { name: "language", type: "BCP 47" },
        { name: "role", type: "quotation, legal, …" },
      ],
    },
    {
      name: "Block",
      col: 2,
      role: "translate",
      fields: [
        { name: "Editions", type: "[]Run" },
        { name: "Overlays", type: "[]Overlay" },
      ],
    },
  ]}
  edges={[
    { from: 0, to: 1, label: "binds at" },
    { from: 0, to: 2, label: "rules target" },
    { from: 1, to: 3, label: "places" },
    { from: 2, to: 3, label: "overlays" },
  ]}
/>

| Level | Answers | Carried as |
| --- | --- | --- |
| **Point** | where the content ships and for whom | coordinates, resolved per block |
| **Span facts** | properties of particular words: their language, their role (quotation, legal, product name, citation, code) | stand-off overlays on the runs ([the content model](../foundations/content-model.md#span-facts)) |
| **Governance** | what applies: voice, terms, surface, constraints, span rules | bindings at points, resolved by `ResolveGovernanceFor` |

Governance resolves once, at the block's point. Its rules may then target span
kinds: keep foreign-language quotations as written, keep a legal passage
verbatim, never translate a product name. A check applies a span's own language
rules to that span. A quotation inside a paragraph therefore leaves the
paragraph's point whole.

A span rule is a `keep_span` constraint on the voice profile bound at the
point ([Voice profiles](voice-profiles.md#voice-constraints-and-point-constraints)).
It picks spans by role or by language and resolves with the voice, so its
scope and exceptions narrow it like any other constraint. A check of a
translation reports each span the rule picks that the translation changed.

### What governance binds {#what-governance-binds}

Four kinds of governance bind at a point and resolve together:

- **A voice profile**: the profile's voice, with the channel selecting the
  matching override inside it ([Voice profiles](voice-profiles.md)). A channel the
  voice does not mention leaves the base voice in place.
- **Terms**: the project's terms store, or a standalone store a profile binds
  with `termstore:`, filtered to the concepts in scope at the point
  ([Terms](terms.md)). The recipe's `term_rules:` for the language are
  added.
- **A surface profile**: the rendering environment the text is written for,
  with guidance per slot kind ([Surface profiles](surface-profiles.md)).
- **Constraints** on the slot the text fills: the allowance per target language, the slot kind, and the slot's hard
  limits. They are distinct from a voice profile's `constraints:` list, which
  holds statements about wording inside the voice
  ([Voice profiles](voice-profiles.md)).

The channel carries two coordinates that hold no numbers: `surface:` (phone,
tablet, desktop, watch, tv, or another slug) and `modality:` (screen,
notification or speech). The surface id names a surface profile the
project's context store holds. Only the profile and channel that govern
contribute, so a profile outside its window lends its channel's surface no
more than its voice.

The numbers have two sources, with two strengths:

- **Guidance** comes from the surface profile, for the slot's kind. A text
  over it reports, and fails only when a person marks the slot `fails: true`
  without `advisory: true`, the strength rule of a tone rule
  ([Voice profiles](voice-profiles.md)).
- **Hard limits** come from the slot, and a text over one fails. The format
  carries them: a block's display maximum length, and `maxwidth` with a
  character `size-unit`. For a format that cannot carry a
  limit, a content item may state an exact `max_chars` or `max_lines`, and a
  selector in its `blocks:` list may state one for the blocks it matches. A limit
  in pixels, points or bytes is not measured. The strictest hard limit wins.

The allowance per language is held in the context store beside the surface
profiles, and widens every character limit for its language, hard and
guidance alike. The recipe holds only the coordinates and the content item's
fallback: a `surfaces:` block, `defaults.surface`, `defaults.constraints`, a
profile's `surface:` or `constraints:`, and a limit on a channel or a
collection fail to load with where the value lives now.

The slot kind selects the guidance. It is the kind a content item selects as a
hint (`constraints: {kind: button}`), else the kind a format records
in its display hint, else a kind the block's key names among the kinds the
surface declares (`button.save`). The host attaches the store's surface
profiles and allowance to the recipe before it resolves; resolution layers the
allowance, the channel's surface and modality and the content item's slot, and
the block's facts join at the block. A point for a file's comments carries
none, because a comment fills no slot. The resolved governance carries the
constraint with the keys it came from, and a block at several points takes the
strictest combination.

The result is used where the voice and the terms are:

- `kapi check` holds the source and each translation to the hard limits, which
  fail, and to the guidance, which reports.
  `--max-chars` overrides the hard character limit for every block.
- The translate prompt carries the surface, the slot kind, the hard limits as
  a rule and the guidance as a target, resolved for the target language: a
  section on the single path and a `limit` on each segment of a batch.
- The review model carries the limits and the guidance with the unit's counts.
- The point's constraint, resolved for the locale, folds into the governing
  fingerprint ([Freshness and the composite ref](freshness.md)), the surface profile's guidance
  table and the language's allowance included, so a changed guidance, limit or
  allowance makes the targets and approvals made under the old one stale. A
  block's own facts travel with its content and stay out of the fingerprint.
- The by-location answer and the rules files state the surface, its guidance
  per slot kind and the allowance at a point.

The server resolves the same constraint through `ResolveGovernanceFor` over
the recipe governance a push carries, so a channel's surface and a content
item's kind and hard limits apply in its check, its translate prompt and its
review context. The surface profiles and the allowance reach it in the
project's operation log, as the voice profiles do, and the op-log projector
folds them for a venue that holds the log and no store. A server that attaches none resolves a surface as a coordinate with no
guidance and no allowance.

### One resolver {#one-resolver}

`GovernancePoint` names the point and the instant: a profile named directly, a
collection, or a project-relative path, with flags for a file's comments and
for a file no installed reader parses, and the instant.
`ResolveGovernanceFor` walks the declared bindings **from the finest to the
coarsest**:

1. the content item's own `channel:` (for comments, first the item's
   `comments.channel`, then `defaults.comments.channel`);
2. the collection's `channel:`;
3. the project's default point: `defaults.voice` and the project's own terms.

A path is matched against items in recipe order, and the first item that claims
it governs, which is the same walk that assigns a file to its collection. A
named profile outranks both location forms and does not fall through: a name
the recipe does not declare is an error, because a caller that asked about one
product is not served by the project default.

The result, a `ResolvedGovernance`, is ready to apply: the channel, the voice
binding, the terms store, the profile's name, the recipe key the voice came
from (so an unloadable profile names the line to fix), the validity window and
any fallback. The struct listings and the comment-claim rules are in
[kapi.yaml project file](../../implementation/context/kapi-project-file.md#the-context-space).

### Governance expires {#governance-expires}

A profile bounds its governance with `valid_from` and `valid_to`, a bare date
or an RFC3339 instant. The window is the half-open model terms and graph edges
use: from inclusive, to exclusive, a bare date read as
midnight UTC.

At resolution, a binding outside its window at the point's instant is skipped exactly as if
the recipe did not declare it, and the walk continues. The result carries a
`GovernanceFallback` naming the profile that stopped applying, the boundary
that excluded the instant, and what applies instead. `kapi run`, `kapi check`
and the by-location answer report it, because a governance change nobody is
told about reads as a bug.

There are two views of one recipe. **As declared** (no instant) carries windows
without applying them, for surfaces that report the recipe. **As of** (an
instant given) applies them, and every run uses it with one instant fixed for
the whole run.

### The resolved point is what is sent {#the-resolved-point-is-what-travels}

The resolution renders as the point it names, so a
push or a graph write carries what governed rather than what the recipe
declared. A resolution that fell through to the default point carries no
structural coordinates; the declared axes are still sent as the merged point.

The coordinate a collection is `governed_by` in the context graph
([the context store and graph](context-store-and-graph.md)), the coordinates on the wire and the
answer `kapi context <path>` gives are therefore one resolution.

A learned rule is scoped the same way. A context operation records the merged
point its evidence was seen at, and its rule applies only where that point is
covered, each axis compared as `axes:` types it
([Context operations](context-operations.md)). A rule proposed from a reference page
does not apply to a tutorial until a person widens it.

### Validation at load {#validation-at-load}

Every collection and item is resolved when the recipe loads, so a project that
loaded cleanly has no channel reference left to fail. The `places:` and `axes:`
blocks and every coordinate value are checked in the same pass. Each error names the
recipe key and the fix: the qualified channel forms, the declared profiles, the
legal values of a closed axis, the nearest place id. The full list is in
[kapi.yaml project file](../../implementation/context/kapi-project-file.md#validation-rules).

A `recipe` operation in a `kapi apply` change set edits the coordinate surface
(`defaults.coordinates.<axis>` and `collections.<name>.channel`) through the
recipe's single-field setter, with the same refusals. A collection is addressed by name,
because an index moves when an unrelated entry is added above it.

### Runs and checks {#runs-and-checks}

A run builds its tool chain before reading content, so it resolves governance
per file, groups the files by what they resolve to, and executes once per
group. A recipe where nothing binds a channel runs as one group.

`kapi check` reads rather than writes, so it resolves per file and, where a
file's comments sit apart, per block. Every finding and recorded context names
the point its block was checked at. The terminology gate of
`kapi check --ship`, the loop checks and coverage resolve terms at the same
point for each unit and language ([Terms](terms.md#the-terms-gate)). A
unit where neither the bound terms nor the recipe's rules answer for its
language counts as not governed.

## Consequences {#consequences}

- A repository holding several products has several profiles, and a project
  states its brand once.
- A rule kept for a place or an age range holds in every place or range inside
  it, without a copy per value.
- Governance with an end date is expressible, and every surface that resolves
  it announces the day it ends.
- With points at the block, one shared file can serve several surfaces, and the
  strictest limit of every surface a block ships on applies to it.
- Span facts keep the context space to places and audiences, so a quotation or
  a product name never fragments a block's point.

## See also {#see-also}

- [The project model](project-model.md): the recipe these bindings
  are in.
- [The context store and graph](context-store-and-graph.md):
  coordinate nodes and the `governed_by` edge.
- [Context retrieval](retrieval.md): the by-location answer, which
  renders this resolution.
- [Voice profiles](voice-profiles.md) and [Terms](terms.md):
  what a binding carries.
- [Places](places.md): the gazetteer a geo axis reads.
- [The content model](../foundations/content-model.md#span-facts):
  span facts as overlays.

## Implementation notes {#implementation-notes}

- [kapi.yaml project file](../../implementation/context/kapi-project-file.md): the schema, struct listings and validation rules.

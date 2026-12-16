---
id: coordinates-and-governance
sidebar_position: 2
title: "Coordinates and governance"
description: "Architecture decision: content is placed at a point in the context space. Two structural axes, the product and the channel, are derived from the recipe. Declared axes such as brand and mode are set once and inherited. A point resolves through layers from the project defaults down to the block. Governance (voice, terms, surface and constraints) binds at points. One resolver returns what applies at a point, at an instant, for every caller. Facts about spans of words are overlays and are never points."
keywords: [coordinates, context space, governance, points, profiles, channels, brand, mode, axes, geo, range, validity, constraints, surface profile, span facts, voice profile, neokapi, architecture decision]
---

import { AxisLadderDiagram, TypeDiagram } from "@neokapi/docs-shared";

# Coordinates and governance

## Summary {#summary}

Content is written for a **point** in the context space: where it ships and
for whom. Two axes are **structural**. A key under `profiles:` is the
**product**. The channels that the profile declares are the possible
**channel** values. The other axes are **declared**. A project lists the
dimensions along which its content varies (a brand, a document mode, a
market) once, under `defaults.coordinates`. A collection or content item at a
different point overrides only the axis where it differs. The `axes:` block
can give a declared axis a type: a closed list, an ordered list, a range or a
geo axis of places.

A point resolves through layers. The implemented layers go from the project
defaults down to the content item. The design extends them down to the
**block**. A block may be at several points.

**Governance** binds at points: a voice profile, terms, a surface profile,
and constraints on the slot that the text fills. One function,
`ResolveGovernanceFor`, returns what applies at a point, at an instant. Every
caller uses it: a run, a check, a push and the by-location retrieval result.
A binding outside its validity window is skipped as if it were not declared,
and the change is reported.

Facts about spans of words inside a block (a quotation in another language, a
legal passage, a product name) are overlays on the content
([the content model](../foundations/content-model.md#span-facts)). They are
never points. Governance resolves at the block's point, and its rules may
target span kinds.

## Context {#context}

A project does not always have one voice, and one voice does not apply the
same way everywhere. One repository can ship several products. A single
strings file can supply a mobile app and a desktop app with different length
limits. A project-wide binding applies to the wrong content some of the time.

A free-form taxonomy declared beside the collections that use it gets out of
sync with them. kapi derives the structural axes from what the recipe already
declares, so no separate taxonomy is needed. The profile that governs a
product and the channels it ships on are one declaration. The axes that a
project defines for itself are set once and inherited, in the same way that
`defaults.voice` is a default with a per-collection override.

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

A `channel:` is always written `profile/channel`, because a channel is a
surface of a product. A bare channel name is a load error. The error message
lists the qualified forms. A collection that binds no channel is at the
project's default point.

Profile names and channels are slugs: machine identifiers that are never
translated and are compared byte for byte. Either may have a concept
reference for display. Resolution never reads it, so editing a term never
changes governance.

The framework calls the two structural axes `product` and `channel`. They are
derived from `channel:` and are never written under `coordinates:` or
`axes:`. Every coordinate edit rejects them, so a recipe cannot contradict its
own point.

If a profile binds no `voice:`, kapi uses the voice profile in the store with
the profile's own name, before `defaults.voice`. Only governance is scoped to
a profile. Content memory and the decision record are project-wide, because a
recycled translation and an approval are facts about a unit, wherever it is
governed from.

### Declared axes {#declared-axes}

The coordinate map is open. The wire format sends it as
`map<string,string>`. The context entry's hash includes it in sorted order,
and the graph writes each axis as a property.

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

The framework defines two declared axes. `brand` is coarser than product: a
workspace has brands, a brand has products, and a product ships channels.
Brand is a coordinate. Content is at a brand in the same way as it is at a
product. The voice profile, terms and gates that apply there are bound at the
point. `mode` is the kind of document in the Diátaxis sense. Its
conventional values are `tutorial`, `how-to`, `reference` and `explanation`.
Style depends on mode: hedging is wrong in a tutorial and right in an
explanation.

### Typed axes {#declared-axes-can-be-typed}

An untyped axis is an open category. Any slug is valid, and values match by
equality. The top-level `axes:` block gives a type to the axes that need more.
From it, the framework builds one axis space, and every caller compares values
through it:

| Kind | Values | An outer value contains an inner one by |
| --- | --- | --- |
| `category` (default) | any slug; `values:` closes the axis | equality |
| `ordered` | the declared `values:`, in order | equality |
| `geo` | place ids from the project's gazetteer ([Places](places.md)) | the inner place sits within the outer one |
| `range` | an interval: `13-17`, `65-`, or one number | interval inclusion |

A rule's scope is matched against a point by containment, from the scope to
the point. A rule scoped to `market: nordics` applies at `market: no`. A
point's own coordinates are single values. The axis space also reports
whether two values can overlap at all. An axis that is not in `axes:` is an
open category, so recipes without the block load as before.

### Resolution layers {#resolution-layers-down-to-the-block}

<AxisLadderDiagram
  rungs={[
    { grade: "1", name: "project defaults", gloss: "defaults.coordinates, defaults.voice" },
    { grade: "2", name: "governance axes", gloss: "product and channel from channel:" },
    { grade: "3", name: "collection", gloss: "its channel: and coordinates:" },
    { grade: "4", name: "content item", gloss: "its channel:, coordinates:, comments" },
    { grade: "5", name: "block", gloss: "format signals, selectors, render location" },
  ]}
  caption="The layers a point resolves through, coarsest first. For each axis, the finest layer that sets a value is used."
/>

A point's coordinates are computed by combining these layers:

1. the project's defaults;
2. the axes derived from the governance resolved at the point;
3. the collection that contains it;
4. the content item whose path matches it.

For each axis, the most specific layer is used. An empty value keeps the
broader value. A blank value is an incomplete edit. If kapi treated it as an
erasure, a typo could move content off its point. Governance resolution uses
the same item and collection, so coordinates and governance always place a
file at the same point.

Within a file, one block-level distinction exists: the comments in a file can
have a point of their own. An item's `comments.channel`, and after it
`defaults.comments.channel`, place a file's comments apart from the values
that its reader extracts. A style written for code comments then applies to
the comments of a YAML file. The values keep the voice of their own point.

The block layer extends this. A block's point comes from three sources:

- **format signals**: key prefixes, JSON paths, XLIFF attributes and
  design-tool frames that already indicate where a string ships;
- **recipe selectors** inside a content item, which place the matching blocks
  of a file;
- **render locations** that a connector reports: where a string was seen in
  the running product.

A block may be at **several points**. For example, one key in a shared
strings file can ship on mobile and on desktop. Hard limits are then combined
by taking the strictest one. A voice or term conflict between the points is
reported. kapi never resolves it silently by choosing one.

A **span never has a point**. Text that ships on its own (a tooltip, a button
label, an alert) is its own block. The reader or a recipe selector splits it
out. A span inside a block has facts about its words, described below.

Recipe selectors and format signals are implemented. A content item's
`blocks:` list matches blocks by key glob and by signal
(`project.BlockSelector`). A signal is a block property that a reader or
connector records, such as Android's `androidxml.product`, XLIFF's `restype`
or a Figma text's `figma.frame`. A selector's `signals:` match it by glob.
Key prefixes and JSON paths are part of the block's key, so `keys:` covers
them. A selector's `channels:` place the matching blocks at their own points
(`project.BlockPlacements`). Each is resolved as the item's point, with the
selector's channel taking precedence over the item's
(`GovernancePoint.Channel`). A selector's `constraints:` set the slot kind and
hard limits of its blocks. If two selectors match a block, the strictest
constraint of the two applies (`constraint.AtBlock`). The point's fingerprint
includes the selectors. The check evaluates a placed block at each of its
points and states the point on every finding. It reports
`voice.points-conflict` when the points bind different voice profiles.

The producers (translate by an AI or an MT engine, and recycle) draft and
stamp a placed block under the governance of its point. The host passes each
placement's voice profile, term rules, constraint and point into the step as
`placements`. `profile.PlacedAt` chooses per block:

- for a block that no selector places: the file's own governance;
- for a block that one selector places: the placement's governance;
- for a block at several points: the file's own voice and point, the
  strictest of the placements' constraints, and every term rule and
  keep_span rule in force at any of its points.

The draft's origin records the voice it was drafted under. The staleness gate
and a recorded decision recompute a block's context through the same
function. A draft is therefore checked against the governance it was made
under. The AI producer never puts blocks from two points in one batch.

:::note[Decided, not yet built]
Render locations as a point source are not implemented: no connector reports
where a string was seen in the running product. A connector that does this
will record the location as a block property, and a selector's `signals:`
will place the block by it (#4244). A hosted venue computes one governance
fingerprint per document or collection. It does not recompute a placed
block's context. Tracked in #4251.
:::

### Point, span facts and governance {#three-levels-point-span-facts-governance}

<TypeDiagram
  caption="A block is at one or more points. Governance binds at points. Its rules may target span facts, which are overlays on the block's runs."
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

| Level | Describes | Stored as |
| --- | --- | --- |
| **Point** | where the content ships and for whom | coordinates, resolved per block |
| **Span facts** | properties of particular words: their language, their role (quotation, legal, product name, citation, code) | stand-off overlays on the runs ([the content model](../foundations/content-model.md#span-facts)) |
| **Governance** | what applies: voice, terms, surface, constraints, span rules | bindings at points, resolved by `ResolveGovernanceFor` |

Governance resolves once, at the block's point. Its rules may then target
span kinds: keep foreign-language quotations as written, keep a legal passage
verbatim, never translate a product name. A check applies a span's own
language rules to that span. A quotation inside a paragraph therefore does
not change the paragraph's point.

A span rule is a `keep_span` constraint on the voice profile bound at the
point
([Voice profiles](voice-profiles.md#voice-constraints-and-point-constraints)).
It selects spans by role or by language and resolves with the voice. Its
scope and exceptions narrow it like any other constraint. A check of a
translation reports each selected span that the translation changed.

### Governance bindings {#what-governance-binds}

Four kinds of governance bind at a point and resolve together:

- **A voice profile**: the profile's voice. The channel selects the matching
  override inside it ([Voice profiles](voice-profiles.md)). If the voice has
  no override for a channel, the base voice applies.
- **Terms**: the project's terms store, or a standalone store that a profile
  binds with `termstore:`, filtered to the concepts in scope at the point
  ([Terms](terms.md)). The recipe's `term_rules:` for the language are added.
- **A surface profile**: the rendering environment that the text is written
  for, with guidance per slot kind ([Surface profiles](surface-profiles.md)).
- **Constraints** on the slot that the text fills: the allowance per target
  language, the slot kind, and the slot's hard limits. They are separate from
  a voice profile's `constraints:` list, which contains statements about
  wording inside the voice ([Voice profiles](voice-profiles.md)).

The channel has two coordinates that contain no numbers: `surface:` (phone,
tablet, desktop, watch, tv, or another slug) and `modality:` (screen,
notification or speech). The surface id refers to a surface profile in the
project's context store. Only the governing profile and channel are used. A
profile outside its window therefore provides neither its voice nor its
channel's surface.

The numbers come from two sources, with two strengths:

- **Guidance** comes from the surface profile, for the slot's kind. A text
  that exceeds it is reported. It fails only when a person marks the slot
  `fails: true` without `advisory: true`. This is the same strength rule as
  for a tone rule ([Voice profiles](voice-profiles.md)).
- **Hard limits** come from the slot, and a text that exceeds one fails. The
  format stores them: a block's display maximum length, and `maxwidth` with a
  character `size-unit`. For a format that cannot store a limit, a content
  item may set an exact `max_chars` or `max_lines`. A selector in its
  `blocks:` list may set one for the blocks it matches. A limit in pixels,
  points or bytes is not measured. The strictest hard limit applies.

The allowance per language is stored in the context store beside the surface
profiles. It widens every character limit for its language, both hard limits
and guidance. The recipe contains only the coordinates and the content item's
fallback limit. A recipe with a `surfaces:` block, `defaults.surface`,
`defaults.constraints`, a profile's `surface:` or `constraints:`, or a limit
on a channel or a collection fails to load. The error states where the value
belongs.

The slot kind selects the guidance. kapi takes the kind from these sources,
in order:

1. the kind that a content item sets as a hint (`constraints: {kind: button}`);
2. the kind that a format records in its display hint;
3. a kind in the block's key that the surface declares (`button.save`).

The host attaches the store's surface profiles and allowance to the recipe
before it resolves. Resolution combines the allowance, the channel's surface
and modality, and the content item's slot. The block's facts are added at the
block. A point for a file's comments has no constraint, because a comment
fills no slot. The resolved governance contains the constraint and the keys
it came from. A block at several points gets the strictest combination.

The result is used in the same places as the voice and the terms:

- `kapi check` checks the source and each translation against the hard
  limits, which fail, and the guidance, which reports. `--max-chars`
  overrides the hard character limit for every block.
- The translate prompt includes the surface, the slot kind, the hard limits
  as a rule and the guidance as a target, resolved for the target language.
  On the single path this is a prompt section. In a batch it is a `limit` on
  each segment.
- The review model includes the limits and the guidance with the unit's
  counts.
- The point's constraint, resolved for the locale, is part of the governing
  fingerprint ([Freshness and the composite ref](freshness.md)). This
  includes the surface profile's guidance table and the language's allowance.
  A change to the guidance, a limit or the allowance therefore makes the
  targets and approvals made under the old value stale. A block's own facts
  move with its content and are not part of the fingerprint.
- The by-location result and the rules files show the surface, its guidance
  per slot kind and the allowance at a point.

The server resolves the same constraint through `ResolveGovernanceFor`, over
the recipe governance that a push sends. A channel's surface and a content
item's kind and hard limits therefore apply in the server's check, its
translate prompt and its review context. The surface profiles and the
allowance reach the server in the project's operation log, in the same way
as the voice profiles. The op-log projector folds them for a venue that has
the log and no store. If a server attaches no profiles, it resolves a surface
as a coordinate with no guidance and no allowance.

### The resolver {#one-resolver}

`GovernancePoint` identifies the point and the instant. The point is a
directly named profile, a collection, or a project-relative path. It has flags
for a file's comments and for a file that no installed reader can parse.
`ResolveGovernanceFor` checks the declared bindings **from the finest to the
coarsest**:

1. the content item's own `channel:` (for comments, first the item's
   `comments.channel`, then `defaults.comments.channel`);
2. the collection's `channel:`;
3. the project's default point: `defaults.voice` and the project's own terms.

A path is matched against items in recipe order. The first item that matches
it governs. This is the same matching that assigns a file to its collection.
A named profile takes precedence over both location forms and has no
fallback. If the recipe does not declare the name, the call is an error. A
caller that asked about one product would get the wrong result from the
project default.

The result, a `ResolvedGovernance`, is ready to apply. It contains:

- the channel;
- the voice binding;
- the terms store;
- the profile's name;
- the recipe key that the voice came from, so that the error for an
  unloadable profile shows the line to fix;
- the validity window;
- any fallback.

The struct listings and the rules for matching comments are in
[kapi.yaml project file](../../implementation/context/kapi-project-file.md#the-context-space).

### Expiry {#governance-expires}

A profile limits its governance in time with `valid_from` and `valid_to`.
Each is a bare date or an RFC3339 instant. The window uses the same half-open
model as terms and graph edges: the start is inclusive, the end is exclusive,
and a bare date means midnight UTC.

At resolution, a binding outside its window at the point's instant is skipped
exactly as if the recipe did not declare it, and resolution continues with the
next layer. The result contains a `GovernanceFallback`. It records the profile
that stopped applying, the boundary that excluded the instant, and what
applies instead. `kapi run`, `kapi check` and the by-location result report
it. An unreported governance change looks like a bug.

There are two views of one recipe. **As declared** (no instant) contains the
windows without applying them, for surfaces that report the recipe. **As of**
(with an instant) applies them. Every run uses this view, with one instant
fixed for the whole run.

### The resolved point is sent {#the-resolved-point-is-what-travels}

The resolution is rendered as the point it identifies. A push or a graph
write therefore sends the governance that applied, and not the recipe's
declarations. If resolution fell back to the default point, the result has no
structural coordinates. The declared axes are still sent as the merged point.

Three things are therefore the same resolution: the coordinate that a
collection is `governed_by` in the context graph
([the context store and graph](context-store-and-graph.md)), the coordinates
on the wire, and the result of `kapi context <path>`.

A learned rule is scoped in the same way. A context operation records the
merged point where its evidence was seen. Its rule applies only where that
point is covered, with each axis compared according to its type in `axes:`
([Context operations](context-operations.md)). A rule proposed from a
reference page does not apply to a tutorial until a person widens it.

### Validation at load {#validation-at-load}

Every collection and item is resolved when the recipe loads. A project that
loaded without errors therefore has no channel reference that can fail later.
The same pass checks the `places:` and `axes:` blocks and every coordinate
value. Each error states the recipe key and the fix: the qualified channel
forms, the declared profiles, the valid values of a closed axis, or the
nearest place id. The full list is in
[kapi.yaml project file](../../implementation/context/kapi-project-file.md#validation-rules).

A `recipe` operation in a `kapi apply` change set edits the coordinate keys
(`defaults.coordinates.<axis>` and `collections.<name>.channel`) through the
recipe's single-field setter, with the same validation. A collection is
addressed by name, because an index changes when an unrelated entry is added
above it.

### Runs and checks {#runs-and-checks}

A run builds its tool chain before it reads content. It therefore resolves
governance per file, groups the files by the result, and runs once per group.
A recipe in which nothing binds a channel runs as one group.

`kapi check` only reads, so it resolves per file. Where a file's comments are
at a separate point, it resolves per block. Every finding and recorded
context states the point where its block was checked. The terminology gate of
`kapi check --ship`, the loop checks and coverage resolve terms at the same
point for each unit and language ([Terms](terms.md#the-terms-gate)). If
neither the bound terms nor the recipe's rules cover a unit's language, the
unit counts as not governed.

## Consequences {#consequences}

- A repository with several products has several profiles. A project sets its
  brand once.
- A rule kept for a place or an age range applies in every place or range
  inside it, without a copy per value.
- Governance can have an end date. Every surface that resolves it reports the
  day it ends.
- With points at the block, one shared file can serve several surfaces. The
  strictest limit of every surface that a block ships on applies to it.
- Span facts keep the context space limited to places and audiences. A
  quotation or a product name therefore never splits a block's point.

## See also {#see-also}

- [The project model](project-model.md): the recipe that contains these
  bindings.
- [The context store and graph](context-store-and-graph.md):
  coordinate nodes and the `governed_by` edge.
- [Context retrieval](retrieval.md): the by-location result, which
  renders this resolution.
- [Voice profiles](voice-profiles.md) and [Terms](terms.md):
  the contents of a binding.
- [Places](places.md): the gazetteer that a geo axis reads.
- [The content model](../foundations/content-model.md#span-facts):
  span facts as overlays.

## Implementation notes {#implementation-notes}

- [kapi.yaml project file](../../implementation/context/kapi-project-file.md): the schema, struct listings and validation rules.

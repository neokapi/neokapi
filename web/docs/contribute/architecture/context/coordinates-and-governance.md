---
id: coordinates-and-governance
sidebar_position: 2
title: "Coordinates and governance"
description: "Architecture decision: content is placed at a point in the context space. Two structural axes, the product and the channel, are derived from kapi.yaml. Declared axes such as brand and mode are set once and inherited. A point resolves through layers from the project defaults down to the block. Governance (voice, terms, surface and constraints) binds at points. One resolver returns what applies at a point, at an instant, for every caller. Facts about spans of words are overlays and are never points."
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
sync with them. kapi derives the structural axes from what `kapi.yaml` already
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
`axes:`. Every coordinate edit rejects them, so a `kapi.yaml` cannot contradict its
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
open category, so project manifests without the block load as before.

### Resolution layers {#resolution-layers-down-to-the-block}

<AxisLadderDiagram
  rungs={[
    { grade: "1", name: "project defaults", gloss: "defaults.coordinates, defaults.voice" },
    { grade: "2", name: "governance axes", gloss: "product and channel from channel:" },
    { grade: "3", name: "collection", gloss: "its channel: and coordinates:" },
    { grade: "4", name: "content item", gloss: "its channel:, coordinates:, comments" },
    { grade: "5", name: "context files", gloss: "the folder's, then the file's" },
    { grade: "6", name: "block", gloss: "the file's block entries and the format's facts" },
  ]}
  caption="The layers a point resolves through, coarsest first. For each axis, the finest layer that sets a value is used."
/>

A point's coordinates are computed by combining these layers:

1. the project's defaults;
2. the axes derived from the governance resolved at the point;
3. the collection that contains it;
4. the content item whose path matches it;
5. the context files of the folders that contain it, outermost first, and
   its own file's context file;
6. the block entries of that file's context file.

For each axis, the most specific layer is used. An empty value keeps the
broader value. A blank value is an incomplete edit. If kapi treated it as an
erasure, a typo could move content off its point. Governance resolution uses
the same item and collection, so coordinates and governance always place a
file at the same point.

An item can give its comments a separate channel. An explicit
`comments.channel` on the item takes precedence over the project's comment
channel. The values in the same file keep their own voice.

For the values, the file's context file can place blocks by key glob at
channels of their own ([context files](#context-files)). For example, a
shared strings file can supply mobile tab labels and desktop menu items. A button used on both surfaces belongs to
both points. Each check applies at the point it reports. A conflict between
voices is visible to a reviewer.

A producer has to write one translation for a shared block. With one
placement it uses the voice and terms of that point. With several it uses
the file's voice, respects the strictest placement limits and keeps the
term rules and protected spans that apply across the placements. With no
placement it uses the file's governance. The order of the entries does not
affect the voice.

A draft records its governing context. A checkout and a server with
the same governance document and context must agree on the fingerprint
for a block in a given language. Review and the staleness check resolve
the block again, so a mobile rule can affect a shared button without
changing a desktop-only item beside it. A span inside a block carries facts
about the words. Text that ships independently needs its own block.

### Context files {#context-files}

`kapi.yaml` addresses folders and files. It never addresses a block inside a
file. What is true of one part of a file (a slot kind, an exact limit, a note
for the translator, text to leave untranslated) is stated beside the content,
at the narrowest scope that covers it:

1. **On the element**, in the format's own syntax, where the format has room
   for it: `maxwidth` and `restype` in XLIFF; `translate`, `data-i18n-note`,
   `data-i18n-kind` and `data-i18n-max-chars` on a React element, which the
   extractor records and the build removes. Most kinds need no annotation: a `<button>`, an `<h2>`
   or `role="tab"` states what the slot is, and the reader records it as the
   format's fact.
2. **In the file's context file**, `<file>.kapictx.yaml` beside the file
   (`en.json.kapictx.yaml`). It sets facts for the whole file, and for blocks
   of that file under `blocks:`, where each entry selects its blocks by key glob
   or by a signal the reader records.
3. **In a folder's context file**, `.kapictx.yaml`. It applies to every file
   in the folder and below it.

```yaml
# src/routes/settings/.kapictx.yaml: every file below this folder
coordinates: {feature: settings}
```

```yaml
# i18n/en.json.kapictx.yaml: en.json only
kind: body
blocks:
  - keys: ["nav.*"]
    kind: label
    max_chars: 24
  - keys: ["billing.usage_title"]
    max_chars: 40
    note: Card title. The card is 320 pixels wide.
  - keys: ["tabs.*"]
    channel: app/mobile
```

An entry can match by signal where keys do not distinguish blocks. Android
gives a string's tablet variant the key of its default, and the reader
records the variant as `androidxml.product`:

```yaml
# res/values/strings.xml.kapictx.yaml
blocks:
  - signals: {androidxml.product: tablet}
    channel: app/tablet
```

A context file may set `coordinates:` and `channel:`, with axes and channels
that `kapi.yaml` declares, and the slot facts `kind`, `max_chars`,
`max_lines`, `note` and `translate`. A block entry sets the same keys for
the blocks it matches. It binds no governance: a voice or a terms store is
bound at a point in `kapi.yaml`, and a context file places content at that
point.

For a fact with one value (a kind, a coordinate, a note), the narrowest scope
that sets it is used: the element, then the file's block entry, then the
file, then the nearest folder, then the project manifest's content item and
collection. Exact limits are the exception. Every limit that applies at any
scope is kept, and the strictest is used, so a narrower scope cannot loosen a
limit a wider one sets.

A context file is source, committed with the content it describes, and
changed by the people who own that content. Its facts are part of the block's
governing context, so a change to one marks the drafts it affects as stale.
The context files travel with `kapi.yaml` in the governance document a push
carries, so a server resolves the facts a checkout resolves. A
file is never named `kapi.yaml`, because project discovery stops at the first
`kapi.yaml` it finds. `kapi check` reports a context file whose folder
contains no content of any collection, and a block entry whose glob matches
no block.

Where a run of the product showed a text (the screens an end-to-end suite
visited, the frames of a design file) is review context, not governance. It
is recorded with the block's preview hints and shown to a reviewer, and no
fact or point depends on it
([the content model](../foundations/content-model.md#properties)).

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
  ([Terms](terms.md)). The project manifest's `term_rules:` for the language are added.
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
  format stores them where it can: a block's display maximum length, and
  `maxwidth` with a character `size-unit`. Otherwise a context file states
  them, for a file, a folder or blocks of a file. A limit in pixels, points
  or bytes is not measured. The strictest hard limit applies.

The allowance per language is stored in the context store beside the surface
profiles. It widens every character limit for its language, both hard limits
and guidance. `kapi.yaml` contains coordinates and no slot fact. A `kapi.yaml`
with a `surfaces:` block, `defaults.surface`, `defaults.constraints`, a
profile's `surface:` or `constraints:`, or a content item's `blocks:` or
`constraints:` fails to load. The error message shows where the value belongs,
and for a content item it includes the path of the context file.

The slot kind selects the guidance. kapi takes the kind from these sources,
in order:

1. the kind that a format records in its display hint, from the element;
2. the kind a context file states, narrowest first: the block entry, the
   file, then the nearest folder;
3. a kind in the block's key that the surface declares (`button.save`).

The host attaches the store's surface profiles and allowance to `kapi.yaml`
before it resolves. Resolution combines the allowance, the channel's surface
and modality, and the facts the context files state for the file. The block
entries and the block's own facts are added at the block. A point for a file's comments has no constraint, because a comment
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
the governance in `kapi.yaml` that a push sends. A channel's surface and a content
item's kind and hard limits therefore apply in the server's check, its
translate prompt and its review context. The surface profiles and the
allowance reach the server in the project's operation log, in the same way
as the voice profiles. The op-log projector folds them for a server that has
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

A path is matched against items in the order of `kapi.yaml`. The first item that matches
it governs. This is the same matching that assigns a file to its collection.
A named profile takes precedence over both location forms and has no
fallback. If `kapi.yaml` does not declare the name, the call is an error. A
caller that requested one product would get the wrong result from the project
default.

The result, a `ResolvedGovernance`, is ready to apply. It contains:

- the channel;
- the voice binding;
- the terms store;
- the profile's name;
- the `kapi.yaml` key that the voice came from, so that the error for an
  unloadable profile shows the line to fix;
- the validity window;
- any fallback.

A bound voice or terms store that cannot be read is an error, never an empty
result. A caller that went on without it would check or write content under
rules that nobody chose. What a server does with that error is in
[the update loop on the server](../server/server-convergence.md#governing-a-draft).

The struct listings and the rules for matching comments are in
[kapi.yaml project manifest](../../implementation/context/kapi-project-file.md#the-context-space).

### Expiry {#governance-expires}

A profile limits its governance in time with `valid_from` and `valid_to`.
Each is a bare date or an RFC3339 instant. The window uses the same half-open
model as terms and graph edges: the start is inclusive, the end is exclusive,
and a bare date means midnight UTC.

At resolution, a binding outside its window at the point's instant is skipped
exactly as if `kapi.yaml` did not declare it, and resolution continues with the
next layer. The result contains a `GovernanceFallback`. It records the profile
that stopped applying, the boundary that excluded the instant, and what
applies instead. `kapi run`, `kapi check` and the by-location result report
it. An unreported governance change looks like a bug.

There are two views of one `kapi.yaml`. **As declared** (no instant) contains the
windows without applying them, for surfaces that report `kapi.yaml`. **As of**
(with an instant) applies them. Every run uses this view, with one instant
fixed for the whole run.

### The resolved point is sent {#the-resolved-point-is-what-travels}

The resolution is rendered as the point it identifies. A push or a graph
write therefore sends the governance that applied, and not the project manifest's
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

Every collection and item is resolved when `kapi.yaml` loads. A project that
loaded without errors therefore has no channel reference that can fail later.
The same pass checks the `places:` and `axes:` blocks and every coordinate
value. Each error states the `kapi.yaml` key and the fix: the qualified channel
forms, the declared profiles, the valid values of a closed axis, or the
nearest place id. The full list is in
[kapi.yaml project manifest](../../implementation/context/kapi-project-file.md#validation-rules).

A `recipe` operation in a `kapi apply` change set edits the coordinate keys
(`defaults.coordinates.<axis>` and `collections.<name>.channel`) through the
project manifest's single-field setter, with the same validation. A collection is
addressed by name, because an index changes when an unrelated entry is added
above it.

### Runs and checks {#runs-and-checks}

A run builds its tool chain before it reads content. It therefore resolves
governance per file, groups the files by the result, and runs once per group.
A `kapi.yaml` in which nothing binds a channel runs as one group.

`kapi check` only reads, so it resolves per file. Where a file's comments are
at a separate point, it resolves per block. Every finding and recorded
context states the point where its block was checked. The terminology gate of
`kapi check --ship`, the loop checks and coverage resolve terms at the same
point for each unit and language ([Terms](terms.md#the-terms-gate)). If
neither the bound terms nor the project manifest's rules cover a unit's language, the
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

- [The project model](project-model.md): `kapi.yaml` that contains these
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

- [kapi.yaml project manifest](../../implementation/context/kapi-project-file.md): the schema, struct listings and validation rules.
- [Context files](../../implementation/context/context-files.md): the file schema, discovery, the precedence algorithm and how a server receives the facts.
- [Block placement](../../implementation/context/block-placement.md) follows a shared label from its block entries to the fingerprint recorded at review.

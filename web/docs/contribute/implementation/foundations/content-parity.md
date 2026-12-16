---
sidebar_position: 1
id: content-parity
title: "Content-Model Parity Across Wire Projections"
description: "The lossless round-trip invariant for a Block across the canonical content schema and every projection of it, what must round-trip, the extend-without-breaking checklist gated by conformance tests, the generated contract artifacts, and the schema guard."
keywords: [content parity, wire schema, projection, round-trip, overlays, protoconvert, kitchen sink, conformance test, drift guard, neokapi]
architecture:
  - ../../architecture/foundations/wire-schema.md
  - ../../architecture/foundations/content-model.md
---

# Content-Model Parity Across Wire Projections

Implements [the content-model wire schema](../../architecture/foundations/wire-schema.md) and [the content model](../../architecture/foundations/content-model.md).

The parity contract keeps a `model.Block` intact wherever it is serialized.
It is the operational companion to
[the content-model wire schema](/contribute/architecture/foundations/wire-schema)
(the canonical schema and the projection rule) and
[Content Model](/contribute/architecture/foundations/content-model)
(the model itself).

## The invariant {#the-invariant}

> A `model.Block` round-trips losslessly through the canonical schema
> (**model → proto → model** and **model → canonical JSON → model**) and
> through every projection of it for the fields that projection includes,
> including the full **model → wire → store → read-back → model** chain of a
> projection that persists.

[The content-model wire schema](../../architecture/foundations/wire-schema.md) allows exactly one canonical serialization: the `neokapi.content.v1`
protobuf in `core/proto/content/v1`, converted by `core/plugin/protoconvert`.
Every other serialized shape (a transport envelope, a REST payload, a set of
store columns) is an explicitly labeled **projection**. A projection may include
*fewer* fields than the canonical schema. It may also add envelope properties of
its own for data that [the content-model wire schema](../../architecture/foundations/wire-schema.md) keeps out of the canonical messages (per-edition status,
origin and score, and the block's durable `Key`). A projection must not change
the meaning of a field it includes. For those fields, the round-trip must be
exact.

This distinction makes parity testable. The framework proves the canonical leg
once, with `core/plugin/protoconvert`'s compat corpus and the canonical-JSON
golden files. Each projection then proves only its own legs, in the same way:
a fully populated fixture must be deep-equal after the round trip, and
reflection-based guards fail when a new model field is left unpopulated.

## A worked projection: the sync wire {#a-worked-projection-the-sync-wire}

The venue sync wire exercises more of the contract than any other projection
(two block shapes with a content store between them), so this note uses it as
the worked example. A connector, an archive format, or any other projection has
the same three requirements: declare which fields it includes, convert them in
both directions, and test both directions with a populated fixture.

| Path | Direction | Where | Overlay encoding |
| --- | --- | --- | --- |
| **Proto push** | kapi → server | `core/venue` (`BlockToProto`/`ProtoToBlock`), message `SyncBlock` in `core/proto/sync/v1` | typed `neokapi.content.v1.OverlayMessage` (reuses `protoconvert.OverlayToProto`) |
| **JSON pull** | server → kapi | `host/venue/client` (`StoredBlockToSyncBlock`/`SyncBlockToBlock`), JSON `SyncBlock` | discriminated JSON blob via `core/venue.MarshalOverlays` (matches the annotations blob idiom) |
| **Store** | venue persistence | a venue implementation's store (`StoreBlocks`/`GetBlock`) | an `overlays` column whose codec delegates to `core/venue` |

The overlay JSON codec is defined once in `core/venue` (`overlays_json.go`).
The JSON pull path and the store share it, so the wire shape is defined in one
place and not copied for each consumer.

### Segmentation on the proto push {#why-the-proto-push-carries-segmentation-explicitly}

The canonical `BlockMessage` reconstructs segmentation from its multi-segment
source/target boundaries. It therefore **excludes** segmentation from its
`overlays` field. A `SyncBlock` sends source/target as a **single wire
segment**, so segmentation cannot be rebuilt from segment boundaries. The
segmentation overlay is sent explicitly in the `SyncBlock.overlays` list,
beside term/entity/qa/… This is the only intentional difference from the
`BlockMessage` overlay rule.

## What must round-trip {#what-must-round-trip}

The list below is the model's parity surface. A projection's fixture must
populate all of it for the round-trip test to be meaningful. The sync wire's
fixture is `core/venue/venuetest.KitchenSinkBlock`. A new projection writes its
own fixture against the same list.

- **Scalars**: `ID`, `Name`, `Key`, `Type`, `MimeType`, `Translatable`,
  `PreserveWhitespace`, `IsReferent`, `SourceLocale`, and the status of the
  edition the block was read in.
- **The edition the block was read in**: a `[]Run` with **every Run kind**
  (Text, Ph, PcOpen, PcClose, Sub, Plural, Select), including `Run.Attrs`
  (href/src/alt/title) on Ph/PcOpen.
- **The other editions**: multiple `EditionKey`s (locale-only, locale+tone, and
  a same-language channel edition, `en;channel=short`), each with
  `Status`, `Score`, and a full `Origin`, both halves of it: how the target was
  made (kind, engine, tool, reference, timestamp, **confidence**) and the
  context applied to it (**profile**, **profile version**, **context
  fingerprint**). The French translation also records its derivation
  (`Edition.Derived`): the edition it was made from and that edition's
  revision. After a pull, its staleness is graded against that basis.
  Tone/channel travel in the text form of the target map key. Status, origin
  and score travel in the wire segment's properties. The derivation travels in
  `SyncSegmentList.derived` on the protobuf push, in the `__derived_from` and
  `__derived_rev` segment properties on the JSON pull, and in
  `target_json.derived` in the platform store.
- **Overlays**: **every OverlayType**: segmentation (incl. an ignorable span),
  term, entity, qa, alignment (on a translation's edition) and term-candidate,
  each with anchors, props, the edition it is on, and typed span `Value`. Typed values (`*EntityAnnotation`,
  `*TermAnnotation`, …) must rehydrate to their concrete type through the
  payload registry. A generic map is not enough.
- **Annotations**: block-scoped typed payloads (`*Notes`, …) keyed by type name.
- **Properties**, **Skeleton** (incl. polymorphic `SkeletonText`/`SkeletonRef`
  parts), **DisplayHint**, **ContentRef**.
- **Unknown/future overlay kinds** degrade gracefully. An unregistered payload
  round-trips by type name + JSON as a `GenericAnnotation`. It is never dropped
  and never causes a panic.

Two fields are **derived**. The sync wire's completeness guard allow-lists them
as intentionally excluded (`venuetest.BlockDerivedFields`). `Block.Identity` is
recomputed by `model.ComputeIdentity`. `Block.Native` is recorded by a reader
each time it reads a file, and a stream has no file, so it has no use for the
field. A projection that needs the hash without recomputing it stores the hash
in its own envelope, as the sync wire does in `SyncBlock.content_hash`.

## The conformance gate {#the-conformance-gate}

The parity contract is enforced by tests.

The framework tests the canonical leg once, for every projection:

- **Schema uniqueness** (`core/proto/content/guard_test.go`,
  `TestCanonicalContentSchemaIsUnique`): rejects a second Block, Run, or Segment
  message defined outside `neokapi.content.v1`. This prevents a projection from
  becoming a second model definition without notice.
- **Compat corpus** (`core/plugin/protoconvert/compat_test.go`): model → proto →
  model is identity across the Run kinds, overlays, multi-locale targets,
  segmentation, skeleton refs, display hints, and registered annotations.
- **Canonical JSON goldens** (`core/proto/content/v1/json_test.go`,
  `TestCanonicalJSONGolden`): the checked-in bytes must reproduce, and must keep
  decoding to the same messages.

Each projection then tests its own legs. For the sync wire:

- **Kitchen-sink round-trip** (`core/venue/conformance_test.go`,
  `TestKitchenSinkRoundTrip`): model → proto → model is deep-equal for the fully
  populated fixture. The JSON pull equivalent is in
  `host/venue/client/sync_conformance_test.go`.
- **Full chain**: a venue implementation's store tests its own leg the same
  way, model → proto → `StoreBlocks` → `GetBlock` → proto → model against a
  real database. This proves that the whole wire→store→pull chain preserves
  overlays and core content.
- **Reflect completeness guard** (`TestBlockFixtureIsComplete`): walks
  `model.Block`'s exported fields and fails if any is left zero in the fixture.
  A **new Block field** fails the test until it is populated (or allow-listed
  as derived).
- **Provenance completeness guard** (`TestOriginFixtureIsComplete`): the same
  walk one level down, over `model.Origin`. The Block-level guard only covers
  Block's own fields. A new `Origin` field would be zero inside a non-zero
  `Editions` map, and that guard would miss it. The round-trip would then pass
  while silently dropping the field. Provenance is the only record that cannot
  be reconstructed later, so it has its own guard.
- **Edition completeness guard** (`TestEditionFixtureIsComplete`): every
  exported field of `model.Edition` is set on at least one kitchen-sink
  translation. A new edition field fails until it is populated and converted.
- **Kind tables** (`venuetest.AllRunKinds`, `venuetest.AllOverlayKinds`): the
  round-trip tests iterate over them. A **new Run/Overlay kind** fails them
  until it is added to the table, the fixture, and the converter.

## Extend-without-breaking checklist {#extend-without-breaking-checklist}

Adding a Block/Run/Overlay field, or a new Run/Overlay kind:

1. **Canonical schema**: add the field to the `content.proto` message and run
   `make proto` (never hand-edit the generated `*.pb.go`), then wire it into
   `core/plugin/protoconvert` in both directions and extend the compat corpus.
   Everything downstream reads the model through this schema, so it comes first.
2. **Each projection's converters, both directions**: a projection that must
   include the field converts it on the way out and on the way back. On the sync
   wire that is `core/venue` (`BlockToProto`/`ProtoToBlock`) **and** the
   JSON pull path (`host/venue/client/sync_convert.go`); a projection with its
   own envelope message adds the field there too.
3. **Persistence**: if a projection stores the field, add the column and its
   (de)serialization. On the sync wire that is the venue implementation's store,
   and `core/blockstore/sqlitestore` locally.
4. **Fixtures**: populate the new field or kind in every projection's fixture,
   and add a new kind to the kind tables the round-trip tests iterate
   (`venuetest.AllRunKinds` / `venuetest.AllOverlayKinds` for the sync wire).
5. **Run the conformance tests**: they are the gate. When they pass, parity
   holds.

## Known limitations of the sync-wire projection {#known-limitations-of-the-sync-wire-projection}

These limitations belong to that one projection and not to the contract. They
are recorded here because each projection must document what it excludes.

- The **store persists a subset** of block fields (id/name/type/mime/
  translatable, source runs, properties, overlays, plus targets/annotations in
  side tables). Skeleton, DisplayHint, ContentRef, SourceLocale, SourceStatus,
  IsReferent, and PreserveWhitespace are **not** store columns, so they are
  lost on the store leg. They *do* survive the model↔proto and model↔JSON legs.
  The full-chain test therefore asserts overlays + core content, and does not
  require full deep-equality.
- **`Block.Skeleton` is not stored. Delivery rebuilds it.** The skeleton is a
  format's non-translatable document frame: comments, attribute order,
  non-translatable entries, element ordering. It is *typed scaffolding of one
  format*, and storing it would couple the format-agnostic content store to
  per-format structure. A venue's delivery connector rebuilds it **at the
  edge** instead. Its write path re-reads the co-located **source** document,
  captures the skeleton with the format reader, and splices the reviewed
  targets back in. This is the same round trip as the local `kapi merge`,
  which writes each edition into a re-read of the source through the change
  service's file home (`host/merge_changes.go` `materializeEdition`). This
  always works when the same checkout pushes and delivers, because the source
  is then on disk next to the delivery target. Pure-structure formats
  (json/yaml/arb/po/…), whose block set fully determines the file, deliver
  byte-identical output either way. The re-parse path makes no difference for
  them.
  - When a venue has **no** co-located source at delivery time, it falls back
    to the from-blocks reconstruction. Skeleton storage is not added to the
    venue for this case.
- An edition's **derivation** (`Edition.Derived`: the edition it was made from
  and that edition's revision) does not cross the sync wire in either direction.
  `TestOriginFixtureIsComplete` walks `model.Origin` and no guard walks
  `model.Edition`, so the round-trip test passes without it. KBF includes it
  (`core/kbf/edition.go`). A pulled block has no recorded basis.
- On the **proto push** path an *unregistered* overlay payload degrades to a
  `GenericAnnotation` whose `Fields` nests the payload's whole JSON (via
  `protoconvert`). The JSON pull / store codecs reconstruct it exactly. No data
  is lost either way. Registered (built-in) overlay kinds round-trip exactly on
  all paths.

## Generated artifacts {#generated-artifacts}

`scripts/gen-contract-types`, drift-gated by `make check-contract-types` in the
reference-data-drift workflow, derives two artifacts from the canonical schema:

- **TypeScript types**: `packages/contract-types/src/content.gen.ts`: the wire
  shapes as they appear in canonical protojson, rendered from the proto
  descriptors, with `RunMessage` and `ContentRef` as discriminated unions; plus
  the `model.Run` JSON and the content-tree projection shapes, reflected from the
  Go structs. Frontend packages import these instead of copying the model by hand.
- **JSON Schema**: `core/proto/content/v1/content.schema.json` (draft 2020-12),
  generated from the proto descriptors for non-proto consumers. The protojson
  golden files are the binding contract. The schema is a generated convenience.

## The schema guard {#the-schema-guard}

`core/proto/content/guard_test.go` walks every `.proto` in the repository and
fails on any message whose name defines Block, Run, or Segment content outside the
canonical file. The match is on message *names* (anything ending in `Run`,
`Block`, or `Segment`, bare or with an `s`, `List`, or `Message` suffix). A
request/response envelope named `SegmentRequest` therefore passes, and a
`BlockMessage` in the wrong file fails. Agent worktrees under `.claude` are
skipped, because a whole checkout of this repository contains the same file
and is not a second definition.

An explicit allowlist maps a proto file to the specific message names it may
define. Each entry is an envelope around canonical payloads. A second check
fails when an allowlisted message *disappears*. The allowlist therefore shrinks
with the code, and stale exemptions do not build up.

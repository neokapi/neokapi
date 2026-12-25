---
sidebar_position: 1
id: content-parity
title: "Content-Model Parity Across Wire Projections"
description: "What a plugin block and a sync block carry, how to check target derivations and overlays, and which tests to extend when a field changes."
keywords: [content parity, wire schema, projection, round-trip, overlays, protoconvert, kitchen sink, conformance test, drift guard, neokapi]
architecture:
  - ../../architecture/foundations/wire-schema.md
  - ../../architecture/foundations/content-model.md
---

# Content-Model Parity Across Wire Projections

Implements [the content-model wire schema](../../architecture/foundations/wire-schema.md) and [the content model](../../architecture/foundations/content-model.md).

## The invariant {#the-invariant}

A converter must preserve the meaning of each field it carries. When a
translation returns without its source revision, first identify the message
that carried it. Saving the words alone cannot establish whether a translation
is current.

| Model data | Plugin `BlockMessage` | Sync protobuf and JSON converters |
| --- | --- | --- |
| Reader `ID`, name, source and target runs | Included | Included |
| Segmentation | Rebuilt from segments | Explicit overlay |
| Durable `Key` | Omitted | `unit` |
| `SourceLocale` and connector `ContentRef` | Omitted | Included |
| Target status, origin and score | Omitted | Segment properties |
| Target `Derived` | Omitted | Protobuf derivation or JSON segment properties |
| `Identity` and `Native` | Omitted | No full fields, content hash travels separately |

This compares in-memory converters. A database must separately preserve the
fields a later pull needs. The standalone protobuf `ContentRef` in
`core/proto/content/v1/content.proto` locates bytes by value, path or URI.
The `ContentRef` field on `model.Block` records connector metadata such as an external ID.
`BlockMessage` has no field for that connector metadata.

## A worked projection: the sync wire {#a-worked-projection-the-sync-wire}

Consider a translated block with a term annotation and a recorded source
revision. The push, storage and pull paths each have to preserve both.

| Path | Direction | Where | Overlay encoding |
| --- | --- | --- | --- |
| **Proto push** | kapi → server | `core/venue` (`BlockToProto`/`ProtoToBlock`), message `SyncBlock` in `core/proto/sync/v1` | typed `neokapi.content.v1.OverlayMessage` (reuses `protoconvert.OverlayToProto`) |
| **JSON pull** | server → kapi | `host/venue/client` (`StoredBlockToSyncBlock`/`SyncBlockToBlock`), JSON `SyncBlock` | discriminated JSON blob via `core/venue.MarshalOverlays` (matches the annotations blob idiom) |
| **Store** | server persistence | a server implementation's store (`StoreBlocks`/`GetBlock`) | an `overlays` column whose codec delegates to `core/venue` |

The overlay JSON codec is defined once in `core/venue` (`overlays_json.go`).
The JSON pull path and the store share it, so the wire shape is defined in one
place and not copied for each consumer.

### Segmentation on the proto push {#why-the-proto-push-carries-segmentation-explicitly}

The canonical `BlockMessage` reconstructs segmentation from its multi-segment
source/target boundaries. It therefore **excludes** segmentation from its
`overlays` field. A `SyncBlock` sends source/target as a **single wire
segment**, so segmentation cannot be rebuilt from segment boundaries. The
segmentation overlay is sent explicitly in the `SyncBlock.overlays` list,
alongside term, entity and check overlays.

## What must round-trip {#what-must-round-trip}

The sync converter fixture, `core/venue/venuetest.KitchenSinkBlock`, covers
the following fields. Other projections need fixtures for their own contracts.

- **Scalars**: `ID`, `Name`, `Key`, `Type`, `MimeType`, `Translatable`,
  `PreserveWhitespace`, `IsReferent`, `SourceLocale`, and the status of the
  edition the block was read in.
- **The edition the block was read in**: a `[]Run` with **every Run kind**
  (Text, Ph, PcOpen, PcClose, Sub, Plural, Select), including `Run.Attrs`
  (href/src/alt/title) on Ph/PcOpen.
- **The other editions**: multiple `EditionKey`s (locale-only, locale+tone, and
  a same-language channel edition, `en;channel=short`). The French translation
  exercises `Status`, `Score` and the full `Origin`. This includes how the
  target was made (kind, engine, tool, reference, timestamp and confidence)
  and the context applied (profile, profile version, context fingerprint and
  prompt contract). The French translation also records its derivation
  (`Edition.Derived`): the edition it was made from and that edition's
  revision. After a pull, its staleness is graded against that basis.
  Tone/channel travel in the text form of the target map key. Status, origin
  and score travel in the wire segment's properties. The derivation travels in
  `SyncSegmentList.derived` on the protobuf push, in the `__derived_from` and
  `__derived_rev` segment properties on the JSON pull, and in
  `target_json.derived` in the platform store.
- **Overlays**: **every OverlayType**: segmentation (incl. an ignorable span),
  term, entity, qa, alignment (on a translation's edition), term-candidate and appearance,
  each with anchors, props, the edition it is on, and typed span `Value`. Typed values (`*EntityAnnotation`,
  `*TermAnnotation`, …) must rehydrate to their concrete type through the
  payload registry. A generic map is not enough.
- **Annotations**: block-scoped typed payloads (`*Notes`, `*AppearanceAnnotation`, …) keyed by type name.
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

Check the path that actually handles the field.

| Check | What it exercises |
| --- | --- |
| `core/plugin/protoconvert/compat_test.go` | The plugin corpus of run, block and part conversions |
| `TestCanonicalJSONGolden` in `core/proto/content/v1/json_test.go` | Encoding and decoding the checked-in protobuf JSON examples |
| `TestKitchenSinkRoundTrip` in `core/venue/conformance_test.go` | Model to sync protobuf and back, comparing the populated fixture with `Identity` cleared |
| `TestSyncBlockJSONKitchenSinkRoundTrip` in `host/venue/client/sync_conformance_test.go` | The equivalent check for the JSON sync converters |
| `TestSyncOverlayFullChainRoundTrip` in the server store | A database round trip for selected fields, including overlays, source runs, properties, edition text, status and derivation. The test also checks the source runs and the French derivation through the JSON pull converter. |

`core/venue/conformance_test.go` uses reflection to check fixture coverage.
`TestBlockFixtureIsComplete` checks exported block fields with the exclusions
above. `TestOriginFixtureIsComplete` and `TestEditionFixtureIsComplete` check
nested fields that a nonempty editions map can hide. `TestRunFixtureIsComplete`
checks that every exported field of each run struct, such as
`TextRun.NoTranslate`, is set on at least one source run in the fixture.

`TestKitchenSinkCoversEveryRunKind` and `TestKitchenSinkCoversEveryOverlayKind`
check the fixture against `venuetest.AllRunKinds` and `venuetest.AllOverlayKinds`.
Those tables are maintained by hand. A new constant alone cannot update them.

## Extend-without-breaking checklist {#extend-without-breaking-checklist}

1. Identify which consumers need the field. Shared content belongs in
   `core/proto/content/v1/content.proto`. Sync-specific metadata belongs
   in the sync envelope. Append a new field number and regenerate protobuf
   code with `make proto` for a schema change.
2. Update both conversion directions. For shared messages check
   `core/plugin/protoconvert`. Sync uses `core/venue/convert.go` and
   `host/venue/client/sync_convert.go`.
3. For persisted data, test a write and read through the actual store.
   Include an older record without the field.
4. Populate the corresponding fixtures. For a new kind, update the kind
   tables and any fixed counts in the coverage tests.
5. Run the affected converter, golden, schema and store tests. Compare what
   each asserts with the field's contract.

## Known limitations of the sync-wire projection {#known-limitations-of-the-sync-wire-projection}

- **Derivation depends on the payload.** The protobuf decoder returns no
  derivation for a missing `SyncSegmentList.derived` or an invalid `from`
  key. On JSON pull, the presence of `__derived_rev` signals a recorded
  basis. `__derived_from` can be empty when it refers to the edition the
  block was read in. An older payload without the revision property yields
  no basis. A valid recorded basis lets the client check for stale text.
- **Storage has a narrower contract.** A converter can carry a skeleton or
  source locale even when a store read returns neither. The database test
  above uses the item-less store path and compares the source under the
  zero key. Check item-scoped paths separately.
- **File structure depends on the source.** Delivery can recover comments,
  attribute order and other structure by rereading the original file and
  applying reviewed editions. See `materializeEdition` in
  `host/merge_changes.go` for local merge. A writer reconstructing from
  blocks alone can only restore structure represented by those blocks.
  Test the output for the specific format.
- **Unregistered overlay payloads** use `GenericAnnotation`. The protobuf
  path can nest the payload JSON inside `Fields`. Test the resulting
  representation separately from registered typed annotations.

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

`TestCanonicalContentSchemaIsUnique` in `core/proto/content/guard_test.go`
scans protobuf definitions outside the canonical file. The match is on message *names* (anything ending in `Run`,
`Block`, or `Segment`, bare or with an `s`, `List`, or `Message` suffix). A
request/response envelope named `SegmentRequest` therefore passes, and a
`BlockMessage` in the wrong file fails. The scan skips directories such
as `.git`, `.claude`, `node_modules` and `build`. It does not compare fields.

The explicit allowlist permits `SyncBlock` and `SyncSegmentList` in
`core/proto/sync/v1/sync.proto`. `TestProjectionAllowlistIsCurrent` fails
when an allowed message disappears from that file.

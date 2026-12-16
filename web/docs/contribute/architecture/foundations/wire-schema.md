---
id: wire-schema
sidebar_position: 4
title: "The content-model wire schema"
description: "core/proto/content/v1 is the single canonical serialization of the content model. Every other serialized shape either imports that schema or is a labeled projection. A guard test enforces the boundary."
keywords: [wire schema, protobuf, protojson, content model, canonical serialization, protoconvert, projection, compatibility policy, architecture decision, neokapi]
---

# The content-model wire schema

## Summary {#summary}

The content model has one canonical wire representation. It is the set of
protobuf messages in `core/proto/content/v1/content.proto` (proto package
`neokapi.content.v1`). `core/plugin/protoconvert` converts these messages to and
from `core/model`. Every surface that serializes Parts, Blocks, or Runs either
imports this schema or is a labeled **projection**. A projection is a lossy shape
built for one purpose, and it is never a model contract. A guard test rejects new
Block, Run, or Segment message definitions outside the canonical package.

## Context {#context}

The content model crosses process boundaries: plugin subprocesses, generated
frontend types, and JSON on disk. At each crossing it is easy to write a second
definition of the model. Two definitions drift apart, and nothing reports it.
Each side still compiles, and the fields they disagree about are lost. The
remedy is a single definition and a test that fails when a second one appears.

## Decision {#decision}

### The canonical schema {#the-canonical-schema}

`core/proto/content/v1/content.proto` defines the complete, symmetric message set
for the model: `PartMessage`, `BlockMessage`, the `RunMessage` discriminated union
(`TextRunMessage`, `PlaceholderRunMessage`, `PcOpenRunMessage`,
`PcCloseRunMessage`, `SubRunMessage`, `PluralRunMessage`, `SelectRunMessage`),
`OverlayMessage` with `SpanMessage` / `AnchorMessage` / `VariantMessage`,
`SegmentMessage` and `TargetEntry`, `SkeletonMessage` and `SkeletonPartMessage`,
`DisplayHintMessage`, `LayerMessage`, `DataMessage`, `GroupStartMessage` and
`GroupEndMessage`, `MediaMessage`, `AnnotationEntry`, the lightweight
`ContentBlock`, and `ContentRef`.

The Java bridge plugin uses these messages across languages in production. They
sit in a dedicated package instead of inside a plugin proto, so the model schema
is a separate artifact and not a plugin detail. The bridge service proto
(`core/plugin/proto/v2/neokapi_bridge.proto`) imports the canonical package. It
keeps only the `BridgeService` definition and its request and response envelopes.
The generated Go package re-exports the content types as aliases, so plugin
hosts compile unchanged.

`core/plugin/protoconvert` is the canonical converter. Every message kind has a
symmetric `XToProto` / `ProtoToX` pair. Its test suite is the reference for
compatibility, in particular the compat corpus in
`core/plugin/protoconvert/compat_test.go`. A conversion from model to proto and
back to model returns the same value for every Run kind, for overlays, for
multi-locale targets, segmentation, skeleton refs, display hints, and registered
annotations.

Some data stays outside this schema: per-edition status, origin, score and
derivation (`Edition.Derived`), the block's durable `Key`
([Identity](identity.md)), and the list of editions past the first that the
document's bytes contain (`Block.Native`). A protocol that needs them puts them
in its own envelope and leaves the canonical messages unchanged.

The source segments contain the block's first native edition. Each
`TargetEntry` contains one of the other editions, under the text form of its key:

- the bare language for an edition with no tone and no channel;
- `fr;tone=formal` or `en;channel=short` for an edition of a tone or a channel;
- the empty locale for a translation filed under no language.

A peer that reads `locale` as a language tag maps a key with a tone or a channel
to a tag of its own. The Okapi bridge parses the key with Okapi's
`LocaleId.fromString`. That gives `und` for both examples above and `en` for
`en-US;channel=short`. Such a peer stores that edition under a different key.
When a host sends the edition through a step that returns the block, the host
gets the edition back under the peer's key. A writer that matches the locale it
writes is not affected.

### Canonical JSON {#canonical-json}

The canonical JSON for the content model is **protojson of the canonical proto**.
It uses the fixed options in `core/proto/content/v1/json.go` (`MarshalJSON`,
`MarshalJSONIndent`, `UnmarshalJSON`):

- lowerCamelCase protojson JSON names (`pc_open` becomes `"pcOpen"`). Unmarshal
  accepts proto-name spellings, but marshal never writes them.
- Unpopulated fields are omitted. Bytes are base64 strings. `int32` values are
  JSON numbers.
- Output is deterministic. protojson randomizes its whitespace, so both
  marshal helpers re-serialize through `encoding/json`. That keeps protojson's
  stable field order.
- Unmarshal ignores unknown fields, so an older consumer can read output from a
  newer producer.

Golden files under `core/proto/content/v1/testdata/` lock the encoding.
Marshalling must reproduce the checked-in bytes. The checked-in bytes must keep
decoding to the same messages. A failure there is a break in wire compatibility,
and it must be treated as one.

`core/model`'s own JSON struct tags use the same camelCase convention. camelCase
applies to the content model only. Every other machine-readable document kapi
writes uses snake_case field names
(see [Field names](../../../reference/cli-contract.md#field-names)).
`model.AltTranslation.UnmarshalJSON` also accepts the snake_case spelling that
released bridge builds write. When a document contains both spellings, the
camelCase one is used.

The model's in-process Run JSON (`model.Run.MarshalJSON`, with flat
`{"text":"literal"}` text runs) is a separate, stable encoding. It is used
*inside* projections such as the content tree, KBF, and flow traces. The wire
form nests the text payload as `{"text":{"text":"literal"}}`. The two encodings
are different by design, and each is correct for its own use.

### Generated artifacts {#generated-artifacts}

CI generates two artifacts from the canonical schema and fails when they drift.
One is a set of TypeScript types for the wire shapes. Frontend packages import
these types instead of copying the model by hand. The other is a JSON Schema for
consumers that do not use proto. The protojson golden files are the binding
contract. The JSON Schema is a generated convenience
([the generated files](../../implementation/foundations/content-parity.md#generated-artifacts)).

### Projections {#projections}

A projection is a lossy serialization built for one purpose. It must be labeled
as a projection where it is defined. It is never the model contract.

- **`core/editor.BlockIndex`**: runs flattened to plain and HTML strings for
  editor listings. Its own version field versions it independently.
- **`core/editor.ContentTree`**: the run-native anatomy tree used by the
  in-browser explorers.
- **`core/structrec.Record`**: the flat anchor record used for structural
  conversion to JSON and YAML (`kapi convert --to json|yaml`).

The framework defines one envelope of its own: the sync wire,
`core/proto/sync/v1/sync.proto`. Its `SyncBlock` and `SyncSegmentList` messages
are on the guard's allowlist by message name. The envelope adds item scoping,
hashes, the block's durable `unit` key and `*_json` escapes around canonical
payloads. `core/venue` (`BlockToProto` / `ProtoToBlock`) passes every run and
segment conversion to `protoconvert`. An envelope adds context around canonical
payloads and does not redefine them.

### Compatibility policy {#compatibility-policy}

- Field numbers in `neokapi.content.v1` are frozen. They are never renumbered
  or reused. Removed fields become `reserved`.
- Field names are stable, because protojson and peers in other languages depend
  on them.
- New fields are appended with new numbers.
- Moving a proto *package* does not change the wire. The encoding depends only on
  field numbers and types. Fully qualified message names matter only for
  `google.protobuf.Any` packing and descriptor-based reflection. These messages
  use neither. The guard test keeps the definitions in one place, which keeps
  this true.

### Enforcement {#enforcement}

A guard test fails on any `.proto` message, anywhere in the repository, that
defines Block, Run, or Segment content outside the canonical file. An explicit
allowlist lists the envelope messages a file may define around canonical
payloads. A second check fails when an allowlisted message *disappears*. As a
result, the allowlist shrinks when the code does, and stale exemptions do not
build up ([how the guard matches](../../implementation/foundations/content-parity.md#the-schema-guard)).

## Consequences {#consequences}

- The content model's serialization is changed in one place. One test fails
  when someone adds a second.
- Frontend types and JSON Schema cannot drift from Go. Both are generated, and
  CI fails on drift.
- A break in wire compatibility shows up as a golden-file failure when the change
  is made. It does not wait to appear as a decode error in another process weeks
  later.
- Adding a field is cheap and safe: append a number and regenerate. Renaming or
  renumbering a field is a deliberate, visible break.
- A consumer that needs a shape outside the canonical schema writes a labeled
  projection. The contract is not widened, so it stays small.

## See also {#see-also}

- [The content model](content-model.md): the types this schema serializes
- [Identity](identity.md): the hashes sent on the wire
- [The plugin system](../engine/plugin-system.md): the bridge service that imports this schema
- [Content packages](../multilingual/content-packages.md): the KBF bundle and its use of the in-process Run JSON
- [The visual editor data model](../surfaces/visual-editor.md): the editor projections
- [Plugin protocol v1](/contribute/implementation/engine/plugin-protocol-v1): the contract plugin repositories verify against

## Implementation notes {#implementation-notes}

- [Content-Model Parity Across Wire Projections](../../implementation/foundations/content-parity.md): the parity contract, generated artifacts and the schema guard

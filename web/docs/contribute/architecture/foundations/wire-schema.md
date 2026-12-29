---
id: wire-schema
sidebar_position: 4
title: "The content-model wire schema"
description: "The shared content messages used by plugins and sync, the metadata server sync adds and the limits of schema and fixture checks."
keywords: [wire schema, protobuf, protojson, content model, canonical serialization, protoconvert, projection, compatibility policy, architecture decision, neokapi]
---

# The content-model wire schema

## Summary {#summary}

The content model has one canonical wire representation. It is the set of
protobuf messages in `core/proto/content/v1/content.proto` (proto package
`neokapi.content.v1`). `core/plugin/protoconvert` converts these messages to and
from `core/model`. The plugin bridge uses these messages directly. Server sync reuses
run, segment and overlay messages in its own envelope. A consumer that needs a
smaller view can define a labeled **projection** for its purpose.

## Context {#context}

A translator changes “Save” to “Lagre”. A plugin needs the runs and inline
codes. A reviewer also needs the source revision on which the translation
was based. Reusing the same run messages keeps those words and codes portable.
The review workflow needs a way to transfer its additional state.

## Decision {#decision}

### The canonical schema {#the-canonical-schema}

`core/proto/content/v1/content.proto` owns the common shapes. A `PartMessage`
can contain a `BlockMessage`. Its segments contain `RunMessage` values with a
choice of text, placeholder, paired code, subflow, plural or select.
`OverlayMessage` contains annotations anchored to the content. The package also
defines the document structure, skeletons and display hints.

The bridge service (`core/plugin/proto/v2/neokapi_bridge.proto`) imports these
types and adds service-specific requests, responses and batches. Its Go
package exposes aliases for the shared types. `core/plugin/protoconvert`
converts the plugin payloads between protobuf and `core/model`.

**A plugin block and a sync block have different contracts.** A plugin
`BlockMessage` contains the reader ID, name, source and target content. It
omits the durable `Key` ([Identity](identity.md)), `SourceLocale`, the
connector reference and target status, origin, score and derivation. A
standalone conversion through this message cannot recover them. A host that
needs these values must retain them or use an envelope that includes them.
Server sync adds these fields. The list of editions native to a file
(`Block.Native`) comes from the reader. See the
[comparison by field](../../implementation/foundations/content-parity.md#the-invariant).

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
- The helpers normalize whitespace with `json.Compact` and `json.Indent`.
  Both preserve the order of the tokens emitted by protojson.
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

The sync envelope in `core/proto/sync/v1/sync.proto` adds item scoping,
hashes, the durable `unit` key and metadata. Its `SyncBlock` and
`SyncSegmentList` wrap canonical segments. `core/venue` builds one segment
per populated edition and uses `protoconvert` for runs and overlays. The
segmentation overlay is therefore sent explicitly. A target's derivation
is sent alongside its segments in `SyncSegmentList.derived`. A `SyncTranslation`
wraps one `SyncSegmentList` for a translation that a push sends without its
block. The message also has the item name, the block key and the language. For a
[correction](../server/push-and-pull.md#corrections), it has `corrects` and the
revisions of the wordings that the correction replaced.

### Compatibility policy {#compatibility-policy}

- Field numbers in `neokapi.content.v1` are frozen. They are never renumbered
  or reused. Removed fields become `reserved`.
- Field names are stable, because protojson and peers in other languages depend
  on them.
- New fields are appended with new numbers.
- Moving a proto *package* does not change the wire. The encoding depends only on
  field numbers and types. Fully qualified message names matter only for
  `google.protobuf.Any` packing and descriptor-based reflection. These messages
  use neither.

### Enforcement {#enforcement}

The [schema guard](../../implementation/foundations/content-parity.md#the-schema-guard)
checks protobuf message names for common Block, Run and Segment definitions
outside the canonical file. It allows the two sync envelopes by path and
name, and checks that both still exist. A differently named message can
describe the same data without triggering the guard. Reviewers must still
check what a new type represents.

## Consequences {#consequences}

- Regenerating the TypeScript types and JSON Schema exposes drift between
  those artifacts and their inputs.
- Golden files detect changes to the JSON examples they cover. A new field
  needs its own conversion and compatibility coverage.
- Each projection or envelope must state which fields it preserves. A passing
  plugin test does not show whether a server stores the revision a reviewer
  needs.

## See also {#see-also}

- [The content model](content-model.md): the types this schema serializes
- [Identity](identity.md): the hashes sent on the wire
- [The plugin system](../engine/plugin-system.md): the bridge service that imports this schema
- [Content packages](../multilingual/content-packages.md): the KBF bundle and its use of the in-process Run JSON
- [The visual editor data model](../surfaces/visual-editor.md): the editor projections
- [Plugin protocol v1](/contribute/implementation/engine/plugin-protocol-v1): the contract plugin repositories verify against

## Implementation notes {#implementation-notes}

- [Content-Model Parity Across Wire Projections](../../implementation/foundations/content-parity.md): the parity contract, generated artifacts and the schema guard

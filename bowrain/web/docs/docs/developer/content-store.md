---
title: Content Store
sidebar_position: 11
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# Content Store

The Content Store is the versioned, content-addressable persistence layer for Bowrain projects.

It implements the storage side of the server venue contracts:
[Push, pull and the sync tree](https://neokapi.github.io/contribute/architecture/server/push-and-pull) and
[Streams and previews](https://neokapi.github.io/contribute/architecture/server/streams-and-previews).

## Architecture {#architecture}

The store sits between connectors, which pull and push external content, and the processing pipeline: flows, tools, content memory and terms. Versions record named snapshots of the store.

<PipelineDiagram
  channelLabel=""
  stages={[
    { label: "Connectors", sub: "fetch · publish", role: "io" },
    { label: "ContentStore", sub: "blocks · versions", role: "annotate" },
    { label: "Flows and tools", sub: "read and write blocks", role: "translate" },
  ]}
/>

### Key Concepts {#key-concepts}

- **BlockIdentity**: content-addressable hashing (SHA-256) for block deduplication and change detection
- **ContentRef**: links blocks to their external connector source with sync tracking
- **DisplayHint**: UI rendering guidance (preview, context, max length, content type)
- **Version**: named snapshot of project state with block-level diffing

## ContentStore Interface {#contentstore-interface}

`ContentStore` (`bowrain/core/store/store.go`) is the union of role
interfaces, one per concern. All content operations are **stream-scoped**: an
empty stream name defaults to `"main"`, which every project implicitly has.

```go
// ContentStore is the primary persistence interface for content,
// the union of the role interfaces. All content operations are stream-scoped.
type ContentStore interface {
    ProjectStore    // projects: create, get, list, update, delete
    StreamStore     // streams within a project
    CollectionStore // collections (stream-scoped)
    ItemStore       // items (stream-scoped)
    BlockStore      // blocks, notes, history (stream-scoped)
    VersionStore    // named versions + diffs (stream-scoped)
    ChangeFeed      // incremental sync change log (stream-scoped)
    AssetStore      // assets and locale variants

    Close() error
}
```

Representative signatures; note the `stream` parameter throughout:

```go
// BlockStore
StoreBlocks(ctx context.Context, projectID, stream string, blocks []*model.Block) error
GetBlocks(ctx context.Context, query BlockQuery) ([]*StoredBlock, error)

// VersionStore
CreateVersion(ctx context.Context, projectID, stream, label, description string) (*Version, error)
Diff(ctx context.Context, fromVersion, toVersion string) (*VersionDiff, error)
```

## Backends {#backends}

Two backends implement `ContentStore`, with different roles:

- **PostgreSQL** is the server's only backend. `bowrain-server` fails to
  start without a `postgres://` database URL and builds all of its stores on
  that connection. This is the source of truth for every workspace.
- **SQLite** (`bowrain/store/sqlitestore`) is an embedded backend for tests
  that need a store without a database server. It is never a source of truth
  for a workspace.

```go
import "github.com/neokapi/neokapi/bowrain/store/sqlitestore"

store, err := sqlitestore.NewSQLiteStore("working-copy.db")
if err != nil {
    log.Fatal(err)
}
defer store.Close()
```

Both backends share one logical schema: projects, streams, collections,
items, blocks, versions, the change log, and assets.

## Held block writes {#held-block-writes}

The server's change service reads and writes a stream's blocks through
`BlockWriteStore`, which the PostgreSQL backend implements and the
event-emitting decorator forwards:

```go
// BlockWriteStore
ItemBlocks(ctx context.Context, projectID, stream, itemName string, keys []string) ([]*StoredBlock, error)
BeginBlockWrite(ctx context.Context, projectID, stream string) (BlockWrite, error)

// BlockWrite
Hold(ctx context.Context, itemName string, keys []string) ([]*StoredBlock, error)
Store(ctx context.Context, blocks []*StoredBlock) error
Commit() error
Rollback() error
```

`keys` identifies blocks by their durable key, their name or their row id. A
`BlockWrite` is one transaction under the stream's shared write lock. `Hold`
reads an item's blocks and locks their rows until the write ends. `Store`
writes the changed blocks back to those rows with their history and change-log
entries, and deletes the row of each translation the change removed, recording
the removal as `target_removed`. The change service holds every item a change
set references on one `BlockWrite` and compares the revision each operation
specifies against the held rows, so no other write is committed between that
comparison and the commit, and the whole change set is committed on one
connection.

Revert, restore-to-point and rollback read a translation's history by the rows
that record its content (`target_added`, `target_modified`, `target_removed`).
A `target_removed` row restores no translation, and a decision row restores
nothing.

## Streams {#streams}

Every project has a `main` stream. Any other stream names a parent and records
`base_cursor`, the parent's change-feed cursor when the stream was created. A
stream's `kind` and properties are set when it is created and never change.

A stream is stored in one of two forms:

- **Branch stream** (empty `kind`). Creation copies the parent's content into
  the stream, and the reconciler drafts it like main. `MergeStream` copies it
  back only when the parent has not moved past `base_cursor`.
- **Overlay** (`kind = "overlay"`, `bowrain/core/store/overlay.go`). The stream
  starts empty and holds only the items that differ from its parent. Before an
  item is first written, `CopyItemsFromParent` copies the parent's version of
  it, so the blocks the change leaves alone keep the parent's translations.
  Items the overlay removes are listed in its `overlay_removed` property. A
  read of an overlay is the parent's current content with the overlay's items
  over it. A preview push creates it, AI drafting stays off unless the stream
  opts in, and it is deleted when its origin closes or after 14 days with no
  preview.

Only a preview push creates an overlay. Stage 8 of
[#4487](https://github.com/neokapi/neokapi/issues/4487) makes the overlay the
form of every non-main stream, a developer's push from a feature branch
included, and retires branch streams and `MergeStream`. In the store, "overlay" also names a block's
target and annotation layers (`bowrain/store/blockstore`); user-facing text
says stream.

### A frozen parent {#frozen-parent}

An overlay reads its parent as the parent is now. A long-lived line that takes
fixes while main moves on, such as a maintenance release, needs the parent as
it stood at `base_cursor` instead. That form is not built. Three rules keep it
possible:

- Every stream keeps `base_cursor`.
- Reads of a parent beneath a stream stay in one place, so a frozen parent
  changes where that one place reads, not every query.
- What separates one stream from another (how the parent shows through,
  whether AI drafts, how long the stream lives) is a property set at creation,
  not a new kind.

A frozen parent can be read from the change feed at `base_cursor`, or from a
copy made when the stream is created.

## Block Identity {#block-identity}

Every stored block gets a content-addressable identity computed from its source text:

```go
identity := model.ComputeIdentity(block)
// identity.ContentHash = SHA-256 of normalized source text
// identity.ContextHash = SHA-256 of block name, type, and properties
```

This enables:

- **Deduplication**: identical source text shares the same content hash
- **Change detection**: version diffs compare content hashes instead of full text
- **Cache invalidation**: results can be cached by content hash

## Version Tracking {#version-tracking}

Versions are named snapshots of a project's block state:

```go
// Create a snapshot of a stream
v, err := store.CreateVersion(ctx, projectID, "main", "v1.0", "Initial release")

// List a stream's versions
versions, err := store.ListVersions(ctx, projectID, "main")

// Diff two versions
diff, err := store.Diff(ctx, v1.ID, v2.ID)
for _, change := range diff.Changes {
    fmt.Printf("%s: %s\n", change.BlockID, change.ChangeType)
}
```

## Flow Integration {#flow-integration}

Server-side flows read from and write to the content store through the flow
service: a run loads the project's blocks
from the store, executes the flow, and stores the produced targets back. See
[Server-side flows](/server/flows).

## Architecture page {#architecture-page}

This page implements [Content and streams](/developer/architecture/content-and-streams).

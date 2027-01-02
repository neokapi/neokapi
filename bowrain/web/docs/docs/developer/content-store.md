---
title: Content Store
sidebar_position: 11
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# Content Store

Architecture: [Content and streams](/developer/architecture/content-and-streams).

The Content Store is the versioned, content-addressable persistence layer for Bowrain projects.

It implements the storage side of the server protocol:
[Push, pull and the sync tree](https://neokapi.github.io/next/contribute/architecture/server/push-and-pull) and
[Streams and previews](https://neokapi.github.io/next/contribute/architecture/server/streams-and-previews).

## Architecture {#architecture}

The store is between connectors, which fetch external content and deliver files to repositories, and the processing pipeline: flows, tools, content memory and terms. Versions record named snapshots of the store.

<PipelineDiagram
  channelLabel=""
  stages={[
    { label: "Connectors", sub: "fetch · deliver", role: "io" },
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

Depend on the smallest role the caller needs. For example, a reader of
version differences can take `VersionStore`. A block query takes
`BlockStore` and returns blocks from the framework's `core/venue` package.
See [the role interfaces](https://github.com/neokapi/neokapi/blob/main/bowrain/core/store/store.go)
for the signatures. Optional capabilities such as overlays have their own
interfaces.

## Push, changes and incremental reads {#incremental-reads}

- **Push.** `bowrain/jobs/worker.go` defines the transaction boundary for
  a push. `PushApplyStore` exposes the narrower `PushApplier` during
  application and `PushApplied` to look up a committed job by ID.
- **Edit.** `bowrain/changes/home.go` locks the rows of a stream item while
  it checks the operation's precondition. Block history and the change log
  commit with the rows. The service in `bowrain/server` supplies policy.
- **Read.** `bowrain/sync/ref.go` builds the stream's freshness reference.
  `bowrain/server/handlers_sync.go` handles content paging and separately
  reads decisions. A client can send `decisions_since`. A store implementing
  `DecisionChangesReader` can return the changes and the next position.
  The fallback reads the full ledger. If the ledger read fails, the page
  can still include content. An empty decision list alone cannot prove that
  the checkout is current.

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

## Locked block writes {#held-block-writes}

The server's change service reads and writes a stream's blocks through
`BlockWriteStore`, which the PostgreSQL backend implements and the
event-emitting decorator forwards:

```go
// BlockWriteStore
ItemBlocks(ctx context.Context, projectID, stream, itemName string, keys []string) ([]*StoredBlock, error)
BeginBlockWrite(ctx context.Context, projectID, stream string) (BlockWrite, error)

// BlockWrite
Hold(ctx context.Context, itemName string, keys []string) ([]*StoredBlock, error)
BlockAccess(ctx context.Context, blockID string) (string, error)
Store(ctx context.Context, blocks []*StoredBlock) error
Commit() error
Rollback() error
```

`keys` identifies blocks by their durable key, their name or their row id. A
`BlockWrite` is one transaction under the stream's shared write lock. `Hold`
reads an item's blocks and locks their rows until the write ends. `BlockAccess`
reads the access state of a locked block, so a write can keep to the state it
was permitted at. `Store` writes the changed blocks back to those rows with
their history and change-log entries, and deletes the row of each translation
the change removed, recording the removal as `target_removed`. The change
service locks every item a change set references on one `BlockWrite` and
compares the revision each operation specifies against the locked rows, so no
other write is committed between that comparison and the commit, and the whole
change set is committed on one connection.

Revert, restore-to-point and rollback read a translation's history by the rows
that record its content (`target_added`, `target_modified`, `target_removed`).
A `target_removed` row restores no translation, and a decision row restores
nothing.

A push to main retires the items whose source file is gone. `ApplyPush` gives
its function a `PushApplier`, whose `RetireItems` and `ReturnItem` move an item's
content out of main and back in the push's transaction. Other reads of the store
leave a retired item out, and `RetiredItemStore.RetiredAmong` returns the retired
ones among a list of paths. The contributor note
[The server venue wire](https://neokapi.github.io/contribute/implementation/server/server-wire#retired-items)
describes the rows.

PostgreSQL plans a read from statistics that it takes from time to time, and
they do not include the rows of a push that has just ended. After a push that
wrote a few thousand blocks, the worker calls
`StatisticsStore.RefreshStatistics` before anything reads them. The first pass
that checks the translations of a large project calls it once more, after the
first few thousand verdicts. A read of a large set inside the push's own
transaction runs in `storage.WholeSetPlan`.

## Streams {#streams}

Every project has a `main` stream. Any other stream has a parent and records
`base_cursor`, the parent's change-feed cursor when the stream was created. A
stream's `kind` and properties are set when it is created and never change.

A stream is stored in one of two forms:

- **Branch stream** (empty `kind`). Creation copies the parent's content into
  the stream in one transaction, and the reconciler drafts it like main.
  `MergeStream` copies it back under the write lock of both streams.
  It fails when anything it would replace on the parent was written or
  removed after the copy: a block, its access, a note or a decision. For that
  comparison, the stream's `branched_at` property contains the database cluster and
  snapshot the copy read, and the number of rows in each table. It replaces only the
  rows it copies back (`branchStreamCopies`). The parent's edit history, source
  proposals and conflicts stay, and the branch's are added to them. A conflict
  on a block where the parent has an open one stays on the branch, because
  `block_conflicts` has one open row for each block.
- **Overlay** (`kind = "overlay"`, `bowrain/core/store/overlay.go`). The stream
  starts empty and contains only the items that differ from its parent. Before
  an item is first written, `CopyItemsFromParent` copies the parent's version
  of it, so the blocks the change leaves alone keep the parent's translations.
  Items the overlay removes are listed in its `overlay_removed` property. A
  read of an overlay is the parent's current content with the overlay's items
  over it. A preview push creates it, AI drafting stays off unless the stream
  opts in, and it is deleted when its origin closes or after 14 days with no
  preview. `MergeStream` rejects it.

`project_governance` has a document for main, and `GetProjectGovernance` returns
it on every stream. A collection has a `stream` column. A stream can use its own
collections and those of the streams it was made from, and the nearest of two with
one name (`bowrain/store/stream_collections.go`). The other one is hidden from
that stream. A file is always in a collection its stream can use. When a stream
gets a collection of its own, a preview copies a file, a merge replaces files or a
stream is deleted, the files in a hidden collection move to the nearest one with
the same name.

`DeleteStream` removes the rows of the stream from the tables in
`storeutil.StreamScopedTables` and `erasedWithAStream`, and `CreateStream` does
the same for what was written under the name since. Both close the stream's open
tasks. A test lists every table with a `stream` column that either leaves out,
with the reason.

The word *overlay* also refers to target and annotation layers on a block
in `bowrain/store/blockstore`. These layers are independent of stream kind.

### A frozen parent {#frozen-parent}

An overlay reads the parent's current content. Its `base_cursor` records
the position at creation. It does not pin later reads to that snapshot.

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
[Flows](/server/automation#flows).

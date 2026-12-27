---
sidebar_position: 6
title: "Checkout state"
description: How kapi keys a checkout's state directory, follows a renamed checkout, records one-time notices, imports and relinks state, shares the parse cache with CI, and keeps the freshness ref cache.
architecture:
  - ../../architecture/context/project-model.md
  - ../../architecture/context/freshness.md
keywords: [checkout state, data root, checkout.json, state relink, state import, parse cache, KAPI_PARSE_CACHE_DIR, implementation note, neokapi]
---

# Checkout state

Implements [the project model](../../architecture/context/project-model.md) and [Freshness and the composite ref](../../architecture/context/freshness.md).

This note describes how kapi stores the state of each checkout under the data
root ([a checkout's own state](../../architecture/context/project-model.md#a-checkouts-own-state)).

## Directory layout {#the-layout}

```
<data root>/checkouts/<key>/    ← THIS CHECKOUT'S STATE (never in the checkout)
├── checkout.json               ← the checkout's location, folder identity and project
├── filters.local.json          ← personal saved filters
├── vault/                      ← withheld originals, owner-only
├── sync/                       ← a server's refs and sync cache
└── work/                       ← free to delete, always
    ├── store.db                ← this checkout's projection
    └── cache/                  ← parse cache, extraction batches, collection overlays
```

The vault stores the originals that
[Redaction and clearance](../../architecture/context/redaction.md) withholds.
`sync/` stores the refs of
[Freshness and the composite ref](../../architecture/context/freshness.md).
`work/store.db` is the projection of
[the context store and graph](../../architecture/context/context-store-and-graph.md).

## State directory key {#the-key}

kapi stores a checkout's state under the data root (`core/dataroot`), in
`checkouts/<key>/`. It reads state only from there, and never from inside the
checkout. `core/project.Layout.LocalStateDir` returns the directory. Every path
to the store, the caches, the drafts, the locks, the sync state, the vault and
the saved filters is built from it. `core/project.EnsureLocalDir` creates the
vault and the sync directory with owner-only permissions.

The key is a hash of two values: the checkout's resolved location and the
identity of its root folder. kapi reads the identity from the operating
system. On Unix it is the device, the inode and the birth time (where the file
system records a birth time). On Windows it is the volume serial number and the
file index. The browser build uses the location only. The files in the
checkout do not affect the key. A `kapi.yaml` can copy the id of another project,
but a folder cannot take the identity of another folder. As a result, a
repository cloned into the location of an earlier project starts with no
state, and two checkouts of one project have separate state. `checkout.json`,
next to the state, records the location and the identity.

## Moves, copies and remounts {#moves-copies-and-remounts}

- **A checkout renamed or moved on its volume** keeps its identity. Suppose no
  state exists for the new location, and a record has the same identity and a
  location that is gone. Then kapi uses that state directory for the checkout.
  Without a birth time, kapi cannot distinguish the checkout from a new folder
  that reuses its inode. In that case, and on a platform with no folder
  identity, kapi does not follow the rename. The checkout gets fresh state,
  and kapi prints the relink command.
- **One folder typed in two spellings** on a case-insensitive volume gets one
  state directory. If no state exists under the given spelling, kapi uses a
  record whose location resolves to the same folder.
- **Another folder at a recorded location** (a checkout was deleted and
  something else was cloned there) gets fresh state. kapi keeps the earlier
  state under its own key. If that state contains more than `work/`, which
  kapi rebuilds, kapi reports it once. If the earlier state belongs to this
  project, the notice prints the relink command. Otherwise the notice states
  that the state belongs to another project.
- **A copy, a restored backup or a checkout moved to another volume** has
  a different identity and starts without state. kapi rebuilds `work/`. To
  bring the rest across, run `kapi state relink --from <old location>`.
- **A volume mounted again with new device numbers** gives the checkout fresh
  state. kapi reports the earlier state at the location once, if it contains
  more than `work/`. The vault and the sync state stay where they are until
  you run `kapi state relink`.
- **A state directory with no record** (for example, one that a CI cache
  restored into the directory printed by `kapi state path`) belongs to the
  checkout through its key alone. kapi writes the record on first use.

## When the directory is created {#when-the-directory-is-created}

kapi creates a checkout's state directory and its record the first time it has
state to store for the checkout (`project.EnsureLayout`). That state is the
store, the parse cache, or the record that a person saw a one-time notice. A
command that only reads a project, such as `kapi ls` or `kapi state path`,
leaves the data root unchanged. `kapi check`, `kapi status` and
`kapi context <path>` open the store. They read the project's terms, voice
profiles and content memory through the store, and the store's projection is
in the state directory. So these commands create the directory on a checkout
that has none.

## One-time notices {#one-time-notices}

There are two one-time notices. One reports state kept for another folder at
the location, when a relink has something to bring across. The other reports
state that an earlier kapi left in the checkout. kapi records a notice as given in `checkout.json` only when a person
saw it (`project.StateNotice`, `project.RecordStateNoticeGiven`). That is the
case when all of these are true:

- the command works on a project;
- its standard error is a terminal;
- its output is text, and neither `--json` nor YAML.

Each command declares whether it works on a project
(`cli.ProjectDeclaration`). A command that takes `-p` works on a project. A
command without `-p` declares this with `cli.UsesProject` or `cli.NoProject`.
A command served by a plugin resolves its project in the plugin's own process.
kapi resolves no project before a command that works on none, such as
`kapi version`, `kapi help` or `kapi plugin list`.

Kapi Desktop shows the same lines in a dialog when a project opens
(`host.PendingCheckoutState`). The dialog lists the files that an import or a
relink would move, their sizes, and the servers that issued any sync state.
The person confirms in the dialog. kapi applies the plan only if its digest
still matches what the dialog showed (`host.App.ApplyCheckoutStateTransfer`).
Closing the dialog records the lines as given.

## Import and relink {#import-and-relink}

`kapi state import` moves state that an earlier kapi left inside a checkout's
`.kapi/` into the checkout's state directory. This covers the vault, the sync
state, the saved filters, and the locations where earlier layouts stored them.
`kapi state relink` moves the state recorded for another location. Both
commands:

- list every file with its size, and the server that issued any sync state;
- prompt at a terminal, or accept `--yes`;
- move exactly the files they listed;
- reject a link or an irregular file.

`import` leaves the copies in the checkout unless you ask it to remove them.
An agent or an MCP call cannot run either command. `kapi state path` prints
the directory.

`checkout.json` also records the project that the state belongs to: the
project manifest's `id` and its name (`dataroot.CheckoutProject`). kapi writes these
when it first writes the checkout's state, and keeps them current. A relink
compares the recorded project with the checkout's project
(`project.PlanRelink`). These cases count as different projects:

- two different ids;
- an id in the record, and no id in the current project manifest;
- two project manifests with no id and different names.

For a different project, kapi rejects the relink and prints both projects.
Some records lack the information for this check, because kapi wrote them before
it recorded the project, or because `kapi.yaml` has no id. For such a record,
the relink moves the saved filters. It leaves the vault and the sync state in
the state directory, unless the person passes `--same-project`.

The sync state is bound to one server project: the cache's `server_url`,
`workspace` and `project_id`. kapi compares them after the host's server URL
normalisation. A relink moves the sync state only when the project manifest's server
block sets every one of those fields, and each one equals the cache's value.
If a field differs, the sync state belongs to another server project, and it
stays where it is whatever the person passes. If either side leaves a field
unset, kapi cannot compare it. The sync state then stays unless the person
passes `--same-project` (`project.bindingVerdict`). A relink deletes the
source directory only after every file is in place and has been read back.
The plan states this.

`kapi state import` skips this comparison. The state it moves is in the same
folder as `kapi.yaml`, so the folder identifies the project. Its plan shows the
servers that issued the sync state before the person confirms.

kapi sends a claim token in the sync state only to the server and project
that issued it, as recorded in the sync state. If the sync state records no
issuer, kapi sends no token.

kapi does not query git about a checkout's state. None of the state is in the
checkout, so kapi never reads a file that a repository tracks there as its own
state. The walk that rejects a link or an irregular file (`Layout.CheckState`)
applies to the committed sources that kapi reads under `.kapi/`.

## Parse cache {#the-parse-cache}

The parse cache is the only part of the state that a CI job keeps between
runs. `host.ParseCacheDir` returns its directory for every reader and writer.
The directory is `work/cache/docs` in the state directory, or the absolute
path in `KAPI_PARSE_CACHE_DIR`. That path must be outside the git work tree
of the project, must not be a link and, on Unix, must be private to the user
(`dataroot.PrepareCacheDir`). Several checkouts may share it.

kapi files an entry under three values: the source's path relative to the
project root, the content hash, and a key over the parse configuration,
`kapi.yaml` and the build. A clone in another folder finds the entry, and a file
from another project does not. The size and modification time identify the
content only in the checkout that recorded them. kapi discards an entry when
its recorded files fail to match their digests, and parses the file again.

## Extraction bookkeeping {#extraction-bookkeeping}

`work/cache/extractions/<batch-id>/manifest.yaml` in the state directory
records each `kapi extract` run
([Bilingual format interop](/contribute/architecture/multilingual/bilingual-interop)).
It lists the emitted source and output pairs, the source SHA-256 of each file,
leverage counts, the bilingual format version and the skeleton filenames.
kapi writes the batch id into each emitted bilingual file. `kapi merge` reads
it to match a returned file to the right extraction, so it never has to infer
the extraction from the file name.

## Freshness ref and cache {#the-freshness-ref-and-its-cache}

`core/ref.Ref` is the ref that
[Freshness and the composite ref](/contribute/architecture/context/freshness)
describes:

```go
type Ref struct {
    Content   int64  `json:"content"`
    Context   string `json:"context,omitempty"`
    Terms     string `json:"terms,omitempty"`
    Decisions string `json:"decisions,omitempty"`
}
```

The code for each part:

| Concept | Code |
| --- | --- |
| Moving the position forward, never back | `Ref.Advance` |
| The comparison | `ref.Compare(local, remote)` returns a `ref.Divergence`, one `ComponentDiff` per component; `Divergence.Moved()` returns the moved governance components, `Divergence.Current()` reports that nothing diverged |
| The two hash definitions | `ref.Fold`, `ref.Identity` |
| Compare-and-swap per component | `ref.Assert(component, expected, actual)`, which returns a `*ref.Conflict` |
| The default stream | `ref.DefaultStream` (`"main"`) |
| The cache at `sync/refs.json` | `core/ref/refcache` |
| The two readers | `refcache.Load` (destination-keyed, for writes) and `refcache.LoadObserved` (for reports) |
| Binding positions to the project store | `Cache.BindStore`, given `projectdb.DB.InstanceID` |
| The governance axis of `kapi status` | `StatusGovernance.Divergence()` in `host/status.go` |
| The staleness note on a retrieval result | `host/freshness.go` |
| The staleness gate | `host/verify_staleness.go`, comparing `state.UnitState.GoverningBasis` |

### Resuming a live pull {#resuming-a-live-pull}

[`refcache.Cache`](https://github.com/neokapi/neokapi/blob/main/core/ref/refcache/refcache.go)
stores content cursors in `streams` and ledger positions in a separate
`decision_positions` map. Both maps use the stream name. `Ref.Decisions`
is the governance identity and never serves as a position.

The [paged pull test](https://github.com/neokapi/neokapi/blob/main/host/venue/source/pull_decisions_since_test.go)
follows two approvals on the same stream. Each request uses the previous
page's [pair of positions](../server/server-wire.md#pull).

| Read | Request (`cursor`, `decisions_since`) | Response (`cursor`, `decisions_position`) | Approval received |
| --- | --- | --- | --- |
| First page | (0, 0) | (10, 100) | `greeting` |
| Second page | (10, 100) | (20, 110) | `farewell` |

The [checkout](https://github.com/neokapi/neokapi/blob/main/host/venue/source/source.go)
collects both approvals. It calls `Consume` and `ConsumeDecisions` after
applying the pull. The next live pull starts at (20, 110). The content
cursor only advances. The ledger position takes the value supplied by
the server, even if it decreased. Reading a tag or bundle never advances
the live ledger position.

A page without a positive ledger position invalidates the saved ledger
position for this pull, even when a later page supplies one. If the page
includes a whole ledger, it replaces the decisions collected so far.
The next pull sends `decisions_since=0`.

Deleting `work/store.db` leaves `sync/refs.json` in place. When
[`InstanceID`](https://github.com/neokapi/neokapi/blob/main/core/projectdb/meta.go)
differs from a previously bound store id, `BindStore` zeros every
content cursor and clears `decision_positions`. `Reset` clears both
positions for one stream.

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

How kapi keeps a checkout's own state under the data root
([a checkout's own state](../../architecture/context/project-model.md#a-checkouts-own-state)).

## The layout {#the-layout}

```
<data root>/checkouts/<key>/    ← THIS CHECKOUT'S STATE (never in the checkout)
├── checkout.json               ← the checkout's location, folder identity and project
├── filters.local.json          ← personal saved filters
├── vault/                      ← withheld originals, owner-only
├── sync/                       ← a venue's refs and sync cache
└── work/                       ← free to delete, always
    ├── store.db                ← this checkout's projection
    └── cache/                  ← parse cache, extraction batches, collection overlays
```

The vault holds what [Redaction and clearance](../../architecture/context/redaction.md)
withholds, `sync/` the refs of
[Freshness and the composite ref](../../architecture/context/freshness.md), and
`work/store.db` the projection of
[the context store and graph](../../architecture/context/context-store-and-graph.md).

## The key {#the-key}

kapi keeps a checkout's state under the data root (`core/dataroot`), in
`checkouts/<key>/`, and reads no state from inside a checkout.
`core/project.Layout.LocalStateDir` names the directory, and every path to the
store, the caches, the drafts, the locks, the sync state, the vault and the
saved filters goes through it. `core/project.EnsureLocalDir` writes the vault
and the sync directory owner-only.

The key is a hash of the checkout's resolved location and its root folder's
identity, which kapi reads from the operating system: the device, inode and
birth time on Unix (the birth time where the file system records one) and the
volume serial number and file index on Windows. The browser build uses the
location alone. Nothing the checkout contains feeds the key. A recipe can copy
another project's id; it cannot give its folder another folder's identity. So
a repository cloned where a project used to live starts with no state, and two
checkouts of one project keep separate state. `checkout.json` beside the state
records the location and the identity.

## Moves, copies and remounts {#moves-copies-and-remounts}

- **A checkout renamed or moved on its volume** keeps its identity. When no state
  exists for its new location and a record has its identity and a location that
  no longer exists, the state directory follows it. Without a birth time the
  identity cannot tell the checkout from a new folder that reuses its inode, so
  kapi follows no rename there (or on a platform with no identity): the checkout
  gets fresh state and the relink command.
- **One folder typed in two spellings** on a volume that folds case gets one
  state directory: when no state exists under the spelling given, a record whose
  location names the same folder now is used.
- **Another folder at a recorded location** (a checkout deleted and something
  else cloned there) gets fresh state. The earlier state is kept under its own
  key, and kapi reports this once. When the state is this project's, the notice
  prints the command that relinks it; otherwise it states that the state belongs
  to another project.
- **A copy, a restored backup or a checkout moved to another volume** has
  another identity and starts without state. kapi rebuilds `work/`; a person
  brings the rest across with `kapi state relink --from <old location>`.
- **A volume mounted again with new device numbers** gives the checkout fresh
  state. kapi reports the earlier record at the location once, and the vault
  and the sync state wait for `kapi state relink`.
- **A state directory with no record** (one a CI cache restored into the
  directory `kapi state path` printed) is the checkout's by its key alone, and
  kapi writes the record on first use.

## When the directory is created {#when-the-directory-is-created}

kapi creates a checkout's state directory and its record when it first has
state to keep for the checkout: the store, the parse cache, or the fact that a
person was given a one-time notice (`project.EnsureLayout`). A command that
only looks at a project, such as `kapi ls` or `kapi state path`, leaves the
data root as it found it. `kapi check`, `kapi status` and `kapi context <path>`
open the store, because the project's terms, voice profiles and content memory
are reached through it and its projection is in the state directory, so
they create it on a checkout that has none.

## One-time notices {#one-time-notices}

The one-time notices (state recorded for another folder at the location, state
an earlier kapi left in the checkout) are recorded in `checkout.json` as given
only when a person saw them: the command concerns a project, its standard
error is a terminal, and its output is text rather than `--json` or YAML
(`project.StateNotice`, `project.RecordStateNoticeGiven`). Each command declares
whether it concerns a project (`cli.ProjectDeclaration`). Taking `-p` declares
it; a command that takes no `-p` declares it with `cli.UsesProject` or
`cli.NoProject`, and a command a plugin serves resolves its project in the
plugin's own process. kapi resolves no project before a command that concerns
none, such as `kapi version`, `kapi help` or `kapi plugin list`.

Kapi Desktop shows the same lines in a dialog when a project opens
(`host.PendingCheckoutState`), with the files an import or a relink would take,
their sizes and the servers any sync state was issued by. The person confirms
there, and kapi takes the plan only while it still digests to what the dialog
showed (`host.App.ApplyCheckoutStateTransfer`). Closing the dialog records the
lines as given.

## Import and relink {#import-and-relink}

`kapi state import` takes the state an earlier kapi left inside a checkout's
`.kapi/` (the vault, the sync state, the saved filters, and the places earlier
layouts kept them) into the checkout's state directory. `kapi state relink`
takes the state recorded for another location. Both list every file with its
size and the server any sync state was issued by, prompt at a terminal or take
`--yes`, take exactly what they listed, and reject a link or an irregular file.
`import` leaves the copies in the checkout unless asked to remove them. An agent
or an MCP call cannot run either. `kapi state path` prints the directory.

`checkout.json` also names the project the state belongs to: the recipe's `id`
and its name (`dataroot.CheckoutProject`), written when kapi first writes the
checkout's state and kept current after. A relink compares the recorded project
with the checkout's (`project.PlanRelink`). Two different ids, an id recorded
where the recipe now has none, or two recipes with no id and different names
are different projects, and the relink is refused naming both. A record that
cannot say (written before kapi recorded the project, or a recipe with no id)
brings the saved filters and leaves the vault and the sync state in place, with
the state directory, unless the person passes `--same-project`.

The sync state is bound to one server project (its cache's `server_url`,
`workspace` and `project_id`, compared through the host's server URL
normalisation). A relink brings it only when the recipe's venue block names
every one of those fields and each equals the cache's. A field that differs
means another server project, and the sync state stays whatever the person
states; a field either side does not name cannot say, and the sync state stays
unless the person passes `--same-project` (`project.bindingVerdict`). A relink
removes the directory it took from only once every file is in place and read
back, and the plan states this.

`kapi state import` makes no such comparison: the state it takes sits in the
same folder as the recipe it is taken for, so the folder names the project.
Its plan shows the servers the sync state was issued by before the person
confirms.

A claim token in the sync state is sent only to the server and project the sync
state records it was issued for. A sync state that records none sends no token.

kapi does not query git about a checkout's state. None of it is in the checkout,
so nothing a repository tracks there is read as kapi's. The walk that rejects
a link or an irregular file (`Layout.CheckState`) applies to the committed
sources kapi still reads under `.kapi/`.

## The parse cache {#the-parse-cache}

The parse cache is the one part of the state a CI job carries between runs.
`host.ParseCacheDir` names its directory for every reader and writer:
`work/cache/docs` in the state directory, or the absolute directory
`KAPI_PARSE_CACHE_DIR` names, which must lie outside the git work tree that
holds the project, be no link and, on Unix, be private to the user
(`dataroot.PrepareCacheDir`). Several checkouts may share it. An entry is filed
under the source's path relative to the project root, the content hash and a
key over the parse configuration, the recipe and the build, so a clone in
another folder finds it and another project's file does not. The size and
modification time stand for the content only in the checkout that recorded
them, and an entry whose recorded files no longer match their digests is
discarded and parsed again.

## Extraction bookkeeping {#extraction-bookkeeping}

`work/cache/extractions/<batch-id>/manifest.yaml` in the state directory
records each `kapi extract` run
([Bilingual format interop](/contribute/architecture/multilingual/bilingual-interop)): the
emitted source and output pairs, per-file source SHA-256, leverage counts, the
bilingual format version and the skeleton filenames. The batch id is stamped in
each emitted bilingual file so `kapi merge` resolves a returning file back to
the right extraction without guessing from its name.

## The freshness ref and its cache {#the-freshness-ref-and-its-cache}

The ref [Freshness and the composite ref](/contribute/architecture/context/freshness) describes is
`core/ref.Ref`:

```go
type Ref struct {
    Content   int64  `json:"content"`
    Context   string `json:"context,omitempty"`
    Terms     string `json:"terms,omitempty"`
    Decisions string `json:"decisions,omitempty"`
}
```

Where each part of it lives:

| Concept | Code |
| --- | --- |
| Moving the position forward, never back | `Ref.Advance` |
| The comparison | `ref.Compare(local, remote)` returns a `ref.Divergence`, one `ComponentDiff` per component; `Divergence.Moved()` names the moved governance components, `Divergence.Current()` reports that nothing diverged |
| The two hash definitions | `ref.Fold`, `ref.Identity` |
| Compare-and-swap per component | `ref.Assert(component, expected, actual)`, which returns a `*ref.Conflict` |
| The default stream | `ref.DefaultStream` (`"main"`) |
| The cache at `sync/refs.json` | `core/ref/refcache` |
| The two readers | `refcache.Load` (destination-keyed, for writes) and `refcache.LoadObserved` (for reports) |
| Binding positions to the project store | `Cache.BindStore`, given `projectdb.DB.InstanceID` |
| The governance axis of `kapi status` | `StatusGovernance.Divergence()` in `host/status.go` |
| The staleness note on a retrieval answer | `host/freshness.go` |
| The staleness gate | `host/verify_staleness.go`, comparing `state.UnitState.GoverningBasis` |

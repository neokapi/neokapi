---
sidebar_position: 4
title: "Workspace storage"
description: The files in a workspace, the tables in each pool, the backend, the projector and the operation format, the block history and the workspace home, sharing through a remote, the three settings for every pool, the contention harness results, the browser build and the workspace location.
architecture: ../../architecture/context/context-store-and-graph.md
keywords: [workspace, context store, projection, SQLite, ATTACH, WAL, advisory lock, write gate, contention, read-only, implementation note, neokapi]
---

# Workspace storage

Implements [the context store and graph](../../architecture/context/context-store-and-graph.md).

This note describes the files in a workspace, the tables in each pool, and how
kapi opens and queries them.

## Files {#the-files}

A workspace is a directory of SQLite databases, created on first use
(`core/workspace.LocalBackend`):

```text
<DataDir>/workspaces/default/
  workspace.db                  the project registry, the context graph,
                                the operation log, widened rules, agent sessions
  projects/
    prj_9f2k…q7.db              one project's context store
    prj_4c8m…b1.db
```

`workspace.RegistryFileName` is `workspace.db` and `workspace.ProjectsDirName`
is `projects`. A project's file is `FileNameFor(key) + ".db"`. If the key is
already a safe file name (1 to 64 characters of `a-z`, `0-9`, `-` and `_`),
the file name is the key itself, so a directory listing shows the project
keys. Otherwise the name is a sanitized prefix of at most 32 bytes, followed by
the first eight bytes of the key's SHA-256 in hex. An empty key uses the file
`unidentified.db`.

A `kapi.yaml` with neither an `id:` nor a `name:` gets the key
`workspace.KeyForCheckout(normalizedRoot)`. This is `at_` followed by the
first ten bytes of `SHA-256` over the slash-separated normalized checkout
path, in lowercase unpadded base32.

[`project.Layout.StorePath`](https://github.com/neokapi/neokapi/blob/main/core/project/layout.go)
locates the projection at `<DataDir>/checkouts/<checkout key>/work/store.db`,
outside the checkout. The [checkout key](checkout-state.md#the-key) identifies
one checkout. The project key above identifies the context it shares with
other checkouts.

## Tables in each pool {#the-tables-each-pool-holds}

| Tables | Subsystem | Pool |
| --- | --- | --- |
| block cache, overlays | `core/blockstore` | projection |
| `store_meta` | `core/projectdb` | projection |
| `first_seen_file` (document, edition, digest of the two files, number of blocks with another source), `first_seen` (block, translation, source) | `core/firstseen` | projection |
| `tb_*` | `terms/` | context |
| `tm_*` | `memory/` | context |
| `voice_*` | `voice/` | context |
| `unit_decision`, `unit_view`, `document`, `document_adoption`, `checkout`, `state_meta` | `core/state` | context |
| `block_history`, `block_history_op` | `core/history` | context |
| `edition_head`, `edition_subject_head`, `document_head` | `core/workhome` | context |
| `projector_cursor` | `core/projector` | context |
| `graph_nodes`, `graph_edges` | `host/storage/graph` | workspace |
| `workspace_projects`, `workspace_checkouts` | `core/workspace` | workspace |
| `workspace_ops` (arrival `seq`, operation `id`, optional content `address`, optional `subject`, `received` flag) | `core/workspace` | workspace |
| `workspace_blobs` (`sha256:` digest, size, gzip-compressed bytes) | `core/workspace` | workspace |
| `workspace_rules` | `core/workspace` | workspace |
| `workspace_agent_sessions` | `core/workspace` | workspace |

Each subsystem migrates its own schema under its own ledger table
(`storage.Migrate(db, "<subsystem>", …)`). So a subsystem can change its
schema without replaying the migrations of other subsystems, in whatever pool
it uses. The rules and sessions schemas migrate lazily on first use. So a
workspace whose projects widened no rule never creates the table.

`core/projectdb` opens both project pools and gives each subsystem its handle.
Callers request a capability, not a file. `Blocks()`, `BlocksAutocommit()` and
`FirstSeen()` come from the projection. `Memory()`, `Terms()`, `Voice()`, `Work()`,
`History()`, `Heads()` and `Raw()` come from the context store.

## Backend {#the-backend}

`core/workspace.Backend` stores the authoritative copy of a workspace:

| Method | Returns or does |
| --- | --- |
| `Describe` | which backend this is, where the workspace is, whether it can be written |
| `Registry` | the workspace-wide database: registry, graph, operation log, widened rules, agent sessions |
| `Project` | one project's context store, created on first use |
| `HasProject` | whether a project's context store exists, without creating it |
| `Forget` | drop one project's context store |
| `Record` | append operations, creating an id for each one received without an id; an id or content address already in the log is not written twice |
| `RecordIf` | `Record`, appending only while the last operation of each given subject is still at the position the writer read (`ErrHeadMoved` otherwise) |
| `SubjectHead` | the local position of the last operation on one subject of one project |
| `Since` | read operations back from a local arrival position |
| `Select` | read one project's operations, or one kind's, from a position |
| `PutBlob`, `Blob` | store the bytes that an operation refers to under the digest of those bytes, up to 64 MiB each |
| `Head` | the arrival position of the last operation, recorded here or merged in |
| `Close` | release every handle the backend owns |

`Registry` and `Project` return handles that the backend owns. A caller reads
and writes through a handle, and closes the backend, never the handle. One
adapter ships: `workspace.LocalBackend`.
`core/workspace/workspacetest.RunConformance` is the suite that every adapter
passes. It runs one table of behaviours against the backend that a factory
returns.

## Project registration on first use {#projects-register-on-first-use}

The host [binds the workspace](https://github.com/neokapi/neokapi/blob/main/host/projectstore.go)
using the project manifest's `id`, then its `name`, then the
[checkout fallback](https://github.com/neokapi/neokapi/blob/main/core/workspace/local.go).
Opening a project in a writable workspace registers its key, display name,
checkout path and last-active time in `workspace.db`. A draft waits until
its `kapi.yaml` is on disk. A read-only workspace skips registration.

Opening another checkout adds its path to the same registration. An
unchanged registration writes nothing, so the log's revision stays the same
for unchanged context.

Checkout paths are hints. They are local to the machine and normalized through
`host.NormalizeCheckoutPath`. So a directory reached through a symlinked
parent and the same directory reached directly are one entry. A surface that
lists projects shows these paths to open. A moved checkout stays in the list
until the project is opened at another path.

The project's settings (`projectdb.DB.Setting`) are team choices that are
neither content nor governance, such as the saved filters a team shares. They
are stored in the context store.

## Projector {#the-projector}

`core/projector` is the only writer of `tb_*`, `tm_*`, `voice_profiles`,
`voice_profile_versions`, `unit_decision`, `document_adoption`,
`block_history`, `block_history_op`, `edition_head`, `edition_subject_head`,
`document_head` and `workspace_rules`
([the context store and graph](../../architecture/context/context-store-and-graph.md#the-stores-are-projections-of-the-log)).
A write is two transactions under one in-process mutex per context store.
First the operation goes into `workspace_ops`, with its steps in
`workspace_blobs` when they exceed 32 KiB. Then come the store calls, then the
cursor. The mutex is keyed by the context pool, so two projectors over one
store in one process take turns. A second process on the same store applies
the first process's operations on its next write, from the cursor.

A step stores content-memory entries in the entry form of the `.memory.json`
bundle (`memory/kmb`). It stores concepts and relations as the terms store's
own JSON, and voice profiles as `core/profile.VoiceProfile`. The projector
applies a step with the store call that created it. So `Bulk` steps go through
`BulkAddWithStream`, and single writes go through `AddWithStream`. A run of 32
or more single writes goes through `ReplayWithStream`, whether in one batch or
in consecutive operations during a rebuild. `ReplayWithStream` writes the same
rows as `AddWithStream` in one transaction, and rebuilds the two FTS5 tables
once at the end.

A ledger entry is one `decision.record` operation, with the address
`decision:<project>:<entry id>`. An import produces such entries by the
thousand. `state.ApplyEntries` applies a run of them in one transaction, both
live and in a rebuild.

A document adoption is one `document.adopt` operation. Its step contains a
`state.Adoption`: the key, the path, the digest, the content hash of each
block, and `prev`, the id of the key's previous adoption. Its address is
`adopt:<project>:` followed by its id, `state.AdoptionID`. The id is the hex
SHA-256 over the key, the path, the digest and `prev`, joined by NUL. The
digest is `sha256:` followed by the SHA-256 over the content hashes joined by
newlines.

`state.ApplyAdoptions` keeps one `document_adoption` row per key. The row has
the id, path, digest and content of the adoption with the latest moment. Ties
go to the greater digest, then the greater path, then the greater id. The row
also has the earliest moment as `first_at`. So the rows are the same in any
order of operations. The next adoption of the key uses the row's id as its
`prev`. As a result, a return to an earlier path or content is a separate
adoption.

An applied edit is one `content.edit` operation per document. Its payload is
the `projector.Edit` itself, and not a list of steps:

```json
{
  "doc": {"key": "d-7f3c0a91e4b2d6f8", "path": "docs/guide.md"},
  "home": "file",
  "actor": {"kind": "agent", "name": "claude", "session": "s_01"},
  "origin": {"by": "apply"},
  "fingerprint": "gov_4b2",
  "note": "Point the guide link at the handbook",
  "doc_before": "sha256:5e1c…", "doc_after": "sha256:a07d…",
  "transitions": [
    {"block": "install/p", "key": "u-3f9a1c0e7b2d4a55", "edition": "fr",
     "before": "r:3f9a1c0e7b2d4a55", "after": "r:c41e92d07a8b1f30", "basis": "r:9d0e…",
     "content_hash": "…", "context_hash": "…", "ops": ["replace_text"],
     "runs_before": "blob:sha256:…", "runs_after": "blob:sha256:…"}
  ],
  "overridden": [{"rule": "terms.vocabulary", "message": "…", "fails": true}],
  "change_set": "blob:sha256:…",
  "blobs": ["sha256:…", "sha256:…", "sha256:…"]
}
```

`runs_before` and `runs_after` refer to blobs with the
`model.CanonicalRunsJSON` of the edition. These are the bytes that
`model.RunsRevision` is computed over. A tool's edit leaves them and
`change_set` out. On each derived edition's transition, a tool's edit adds a
`producer`: the `model.Origin` that the producing tool stamped (provider,
model, profile and governing context fingerprint). A file of strings stores
this value nowhere else. On every transition, the edit also records the `tool`
that changed the edition, where the record has one. `ops` lists the kinds of
the operations that changed the edition, in the order they were applied. An
observed edit (actor `{"kind": "external"}`, origin `observed`) keeps only
revisions, hashes and, for a translation, the governing context fingerprint. It
lists no operation. A tool's edit keeps no runs. The
exception is a write to the workspace home, which keeps `runs_after` whoever
made it (see below).

Under a declared redaction policy, `host.App.EditRecorder` redacts the runs and
the note with the project's rules before they are stored. It treats each run
sequence as the source of a block named
`edit:<doc>#<block>@<edition>:<revision>`, so the project vault keeps the
originals under their source content. It leaves `change_set` out. Under a
policy with the `entities` detector, the edit keeps no runs and no note.

`blobs` lists every blob that the payload refers to. `workspace.BlobRefs` reads
only a payload's top-level `blob` and `blobs`, and those are the blobs that a
push writes and a pull fetches. An edit whose JSON exceeds 32 KiB moves into a
blob, and the payload becomes `{"blob": …, "blobs": […]}` with the same list.

The operation's address is `edit:<project>:` followed by a hex SHA-256. The
hash covers the project, the document key, the actor, and for each transition:
its block, key, edition, revisions, basis, and the address of the operation
that last set the edition to the `before` revision (`history.Store.Reached`).
`Projector.RecordEdits` looks up those addresses after catching up, under the
projector's lock. It looks up one `(block, edition, before)` at a time through
the `block_history_reached` index. It records all its edits in one write to
the log and one catch-up. `RecordEdit` is the same call for one edit. Within
one call, an edit that extends an earlier edit in the call uses that edit's
address instead.

The projector writes one `block_history` row per transition, with the
operation id and the operation's own instant. So a rebuild writes the same
rows:

| Column | Contents |
| --- | --- |
| `doc`, `block`, `edition`, `op` | the primary key, in the order the per-edition reads walk it: the document key, the block as read, the edition key, the operation |
| `key` | the durable key reconciliation assigned, where there is one |
| `before`, `after`, `basis` | edition revisions, `absent` for an edition created or removed |
| `content_hash`, `context_hash` | the block's identity signals after the change |
| `actor`, `actor_name`, `session` | `person`, `agent`, `tool`, or `external` for a change made outside kapi that a read observed |
| `origin` | `apply`, `ksed`, `mcp`, `browser`, `desktop`, `extract`, `context`, `flow:<name>`, `merge`, `pull` or `observed` |
| `producer` | the producing tool's `model.Origin` as JSON, empty when the transition has none. For a translation by a person, by an agent or outside kapi, only the governing context fingerprint |
| `ops` | the kinds of the operations that changed the edition, comma-separated, empty for a change without an operation, such as an edit made outside kapi |
| `tool` | the tool in a flow that changed the edition, where the record has one |
| `at` | the operation's instant, RFC 3339 with nanoseconds in UTC |

A write to the workspace home is a `content.edit` with `"home": "workspace"`.
It has up to four more fields:

- `edition`: the edition that the write changed, in its text form;
- `base`: the operation at the edition's head when the write was staged,
  empty for the first write;
- `cause`: the divergent operation that a rebase reapplies;
- `release`: true for a delivery's release of the whole edition.

Each of its transitions also has the edition's `status` and `origin`. For a
producer's draft, it also has a `stamp` (`{"key", "provider", "config",
"source", "runs"}`). The stamp contains the block-store overlay key, the reuse
fields of the overlay that the producer returns the draft from, and the
overlay's runs where a later step of the flow changed the draft. Its
transitions have `ops` and `tool`, as any edit does. A change set uses its own
kinds. A producer's draft uses `set_content` or `replace_text`
(`change.EditionKind`, the kind that `change.Diff` would send), with the tool
from the flow. A release uses `remove_edition`. A rebase copies the
transitions of the write it reapplies, with their kinds and tool.

Under a declared redaction policy, the runs and the note are redacted in the
same way as the recorder redacts them, under the same vault names. The change
set is left out. `workhome.Home` restores the originals from the project vault
when it reads a row. A policy that detects entities rejects the write.

The operation's `subject` column contains `<doc key>@<edition>`. The address
also covers `workspace`, the edition, the base and the cause. So two machines
that rebase one write onto one head record one operation. `workhome.Home` and
the projector append the operation with `LocalBackend.RecordIf`. This is the
same IMMEDIATE transaction as `Record`. It first reads `COALESCE(MAX(seq), 0)`
over `(project, subject)` through the partial index
`idx_workspace_ops_subject`. If the result differs from the head that the
writer read, it appends nothing (`workspace.HeadMovedError`). The writer reads
that head with `SubjectHead` before the projector catches up.

The projector folds those operations into two tables:

| Table | Key | Contents |
| --- | --- | --- |
| `edition_head` | `doc`, `edition`, `block` | `rev`; `runs`, the canonical run JSON inline when it is at most 16 KiB; `blob`, the address of the blob with the runs; `status`; `origin` as JSON; `basis`; `stamp`; `op`, the write that produced the row |
| `edition_subject_head` | `doc`, `edition` | `path`, where the document was at the head; `op`, the operation at the head; `last`, the largest folded operation id; `divergent`, a JSON list of `{op, blocks: [{block, before, after}], release}` for the writes that did not advance the head and that are still unsettled |

A write whose `base` equals `edition_subject_head.op` advances the head. Each
block that it changed is written to `edition_head`, or deleted for an `after`
of `absent`. A `cause` removes that write from `divergent`. A `release` empties
`divergent`. A person's or an agent's write removes the blocks it wrote from
every write in `divergent`, and drops a write that has no blocks left. Any
other write is appended to `divergent`.

A write whose id sorts before `last` arrived out of order, merged in from
another log. The projector then selects every operation on the subject
(`OpQuery.Subject`), folds them again in id order (`workhome.Fold`), and
replaces the subject's rows (`workhome.Store.Replace`). The projector reads the
runs of a foreign write from its blob during the fold. So a rebuild writes the
same rows as the live writes. Neither table stores a log position. A
checkpoint includes both tables, and a position from another machine's log
would have no meaning here.

The workspace home can store a whole document, such as a KPZ's source opened
for editing. A write to such a document is a `content.edit` with
`"home": "workspace"`, no `edition`, and a `document` field:
`{"format", "blob"}`. These are the format that reads the document, and the address of the
blob with its bytes after the write. `blobs` lists that blob too. `base` is the
operation at the document's head. `doc_before` and `doc_after` are its
revisions (`sha256:` over the bytes). The transitions are the editions that
the change set changed, in the same form as for a write to a file. The write
that opens a document has no transitions.

A person's or an agent's write also lists the blocks it wrote or kept in
`document.decided`. Each item is `{block, edition}`, with an empty `edition`
for the document's own blocks. A rebase or a discard of a divergent write puts
that write in `cause`, and records the head's bytes again. It lists in
`document.contested` the blocks that the rebase left for a person. A discard,
or a rebase that reapplied every block, lists none. The `subject` column
contains `document:<doc key>`. The address also covers `workspace`,
`document`, the base, both revisions, the format and the blob. For a write
with a cause, it also covers the cause and the contested blocks. The projector
folds those operations into a third table:

| Table | Key | Contents |
| --- | --- | --- |
| `document_head` | `key` | `path`, the reference through which the head was written; `rev`; `format`; `blob`; `op`, the operation at the head; `last`, the largest folded operation id; `divergent`, a JSON list of `{op, before, after, contested}` for the writes that did not advance the head, with `contested` listing the blocks that a rebase left |

A write with a `cause` leaves the head unchanged. If it lists no contested
blocks, it drops the divergent write in its `cause`. Otherwise it sets that
write's `contested`. Any other write whose `base` equals `op` advances the
head. A write with another base is appended to `divergent`. A person's or an
agent's write that advances the head removes its decided blocks from every
`contested` list. It drops a write that has no blocks left. A divergent write
that nobody has rebased stays until it is rebased or discarded. A write
received out of order makes the projector fold the document again from every
operation on its subject (`workhome.FoldDocument`, `Store.ReplaceDocument`).

The projector also writes one `block_history_op` row per operation: its id
(the primary key), its content address (unique) and its document. So the
address is stored once per operation, and not on each of its rows. An
operation may arrive with an address that another operation already has. The
new operation then replaces the other: the projector first removes the
other's rows and its `block_history_op` row. This happens when a merge kept
one operation in place of another with the same address (the older id,
`workspace.LocalBackend.Record`). The resulting rows match the rows from a
rebuild of the merged log.

Runs of consecutive `content.edit` operations are written in one transaction,
with one prepared statement, both live and in a rebuild. A row for a key that
the table already has is written again with the new values. So the same
operation applied twice writes the same rows. Operation ids sort by time, so
"most recent" is `ORDER BY op DESC`. SQLite's `MAX()` with bare columns
returns the latest row per block for `history.Store.Priors` in one statement.
`history.Store.Latest` reads the latest row of each edition of a document,
with one primary-key seek per edition.

Sometimes the latest row did not produce an edition's current revision, for
example when a branch switch restored another revision. `history.Store.Wrote`
then finds the row that did, and takes a recorded write over an observed one.
Coverage, a decision, the review context and a push use it to find the
write behind a translation. The staleness gate reads only the source and uses
the latest row. A second index, `(doc, op)`, serves the reads of a whole
document. A third index, `block_history_reached` on
`(doc, block, edition, after, op)`, serves three lookups: the address lookups
of a recording, the `Wrote` lookups, and an observing read's check of the
revisions it found.

`Rebuild` takes these steps:

1. It deletes every row of the projection tables. It skips the FTS5 shadow
   tables, because emptying the virtual table empties them.
2. It resets their `sqlite_sequence` entries, so autoincrement ids repeat.
3. It narrows every rule whose origin is the project.
4. It replays the project's operations in id order.

If a checkpoint exists, the rebuild first loads the checkpoint's tables. It
then replays only the operations that the log received after the checkpoint.
A checkpoint's tables are JSON Lines, with one object per row. Each cell is
tagged with its SQLite type (`{"i": 1}`, `{"s": "x"}`, `{"b": "<base64>"}`).
The tables include the `rowid` of every table whose rows are not numbered by
an INTEGER PRIMARY KEY.

A table whose lines exceed 1 MiB is cut at line boundaries into parts of at
most 16 MiB. Each part is stored as a blob. The checkpoint's manifest lists the
parts (`kpz.CheckpointMark.Parts`, table and blob, in load order), and so does
the `checkpoint.write` payload's `blobs`. A table that only grows is cut at the
same lines each time, so successive checkpoints share its earlier parts.
`workspace.Applier.CheckpointMark` reports the parts. `workspace.Sync` writes
them to `blobs/` before the checkpoint on a push, and fetches them before it
installs the checkpoint on a first pull. If a rebuild cannot load a
checkpoint, it empties the tables again, replays the whole log and reports the
checkpoint under `Failed`. If it finds operations of a kind in
`projector.RetiredKinds`, it counts them under `Retired`.

### Recording, forgetting and rebuilding {#recording-forgetting-and-rebuilding}

A write records an operation with the rows it puts or removes. Every timestamp
that the store would take from the clock is set from the operation's instant.
A write that would leave the store unchanged records nothing. An operation
larger than 32 KiB stores its steps in a blob that it refers to. A batch of
entries or concepts is split, so each blob stays well below the 64 MiB limit.
A pass that writes many rows, such as an import or a run's
absorbed record, collects them into one batch. The batch is recorded as one
operation per store.

A step of a `terms.write` or a `voice.write` contains each record it puts whole, and
beside it the changes that led there: `concept_changes` and `voice_changes` contain,
by record id, `{new, fields: [{field, key, was, now}]}`. Applying the step makes the
changes in the record the store has. A record that is missing from the store
is created. An existing one is updated when its content differs, and the
replaced version of a voice profile is archived. A writer that records into the
project's log without its own checkout, such as a shared server, reads the content of
the log and builds the operation with `projector.TermsChange.Over` or
`projector.VoiceWriteOver`. Both leave out what changes nothing. Removing a
profile that the checkout does not have is not an error. The profile's id is its name
as spelled by `profile.Slug`. The writer records the operation next to the
`context.edit` that describes the change. The history reads the context
operation, and the store applies the `voice.write`.

`Workspace.Forget` records a `project.forget` operation when it removes a
project's context store. A store that has applied nothing starts after the
project's latest `project.forget`. So a project registered again starts with
an empty context. A rebuild also starts there. The operations before the
removal stay in the log for history, and count as not present. The log records
such an operation again when it is received again. A pull counts it as new,
and a push leaves out everything before the removal. The removal also clears
the workspace's records about the project's remotes. So a project imported or
pulled again after a reset gets its context back.

On a log written by one machine, a rebuild produces the same rows as the
writes. The exception is two columns: the voice store stamps an edit and the
version it archives from the clock. A log can contain operations of a retired
kind, because the project resets data instead of migrating it. A rebuild
leaves them out and counts them (`RebuildReport.Retired`, from
`projector.RetiredKinds`). One such kind is `unit.record`, the earlier form of
the ledger's entries before `decision.record`. `kapi store import` reads those
decisions in again from the shards.

A checkpoint (`Projector.Checkpoint`, behind `kapi store rebuild
--checkpoint`) writes every projection table in its current state, with the
project's widened rules, into a `.kpz` of kind `kapi-checkpoint`. It stores the
file as a blob, and records a `checkpoint.write` operation that refers to the
blob and to the last operation it includes. If a checkpoint cannot be loaded,
the rebuild replays the whole log and reports the failure.

The host's `App.Projector` provides the
[writers](https://github.com/neokapi/neokapi/blob/main/core/projector/facades.go)
for terms, content memory and voice profiles. Code that only reads borrows
[`TermsView`, `MemoryView` or `VoiceView`](https://github.com/neokapi/neokapi/blob/main/core/projector/views.go).
Keep the project open throughout the read. The project owns the underlying
database handles.

A [bulk import](https://github.com/neokapi/neokapi/blob/main/host/memory.go)
can defer search indexing while it records entries. Call
`RebuildMemorySearchIndexes` with the writer's `Memory()` when the batch
is complete. This maintenance needs write access and adds no `memory.write`
to the log.

`make check-projection-writes` type-checks the Apache
modules. It fails on a store write outside the projector, or on a store passed
to an interface that can write it. This covers `history.Store.Put` and the
workspace home's `workhome.Store.Apply` and `Replace`. A write method reached
through a type that embeds the store counts as a direct call. The guard also
reads the store packages. Each exported method that writes the database must
be in the guard's list of writes, or in its list of writes that the log does
not project (a search-index rebuild, the workspace's project registry). The
guard lists, with the reason, the few functions that open a store given on the
command line.

### Measured costs {#measured-costs}

Measured in process on an M-series laptop, 16 goroutine writers
(`KAPI_MEASURE_OPLOG=1 go test -tags fts5 ./core/projector -run Measure -v`):

| Measure | Result |
| --- | --- |
| rebuild: 13 000 entries from one batch, 2 000 single-entry operations, 1 000 single-concept operations | 2.8 s |
| a concept or an entry written through the projector, 16 writers, over a store of 13 000 entries | p50 141 ms, p99 283 ms |
| the same writes straight to the stores, no log | p50 138 ms, p99 342 ms |
| an agent's observation (`Ledger.Append`, which writes no store), 16 writers, 13 000 other operations | p50 21 ms, p99 31 ms |
| a decision (`WorkStore.Put` through the journal), 16 writers, 13 000 decisions in the log | p50 5 ms, p99 39 ms |
| 13 000 decisions read in as one import | 0.7 s |
| rebuild of those 13 000 decisions from the log | 0.3 s |
| checkpoint of them (10.6 MB) / rebuild from the checkpoint | 0.3 s / 0.4 s |
| a pass of the update loop: 400 `content.edit` operations, 75 200 hash-only transitions, a document at a time | 22.2 MB in the operations and their blobs; 2.0 s (0.027 ms a transition), under a machine load average of about 18 |
| the same pass recorded in one `RecordEdits` call, over a history that contains the first | 1.8 s |
| after both passes | `workspace.db` 17.7 MB, the context store 85.8 MB (150 400 `block_history` rows) |
| rebuild of the 800 edits | 2.2 s |
| checkpoint after both passes / rebuild from it | 4.3 s, a 0.2 MB file and 6 parts / 4.1 s |
| a gated pass's drafts kept in the workspace home: 400 writes, 75 200 drafts with their runs, basis and stamp | 62.5 MB stored; 15 to 26 s (0.20 to 0.35 ms a draft), one blob insert per draft, under a load average of 6 to 9 |
| every draft made again / the same drafts again, as a steady pass | 18 to 23 s / 1.3 s, nothing recorded |
| after the two passes that write | `workspace.db` 82.2 MB, the context store 126 MB |
| reading every kept edition / rebuild of the 800 writes / releasing every edition | 0.5 s / 8.2 to 8.6 s / 3.5 to 3.6 s |

The projector adds about a millisecond to a single write. The tail latency
under 16 writers comes from the content memory's row-by-row FTS5 maintenance,
described below. The direct writes show the same tail.

## Edits and the block history {#edits-and-the-block-history}

[Projector](#the-projector) describes the operation format and the
`block_history` columns. This section covers which code records an edit, and
how the history is read.

`core/change` defines the hook (`change.Recorder`) that an applier of change
sets calls after the homes commit. `host.App.EditRecorder` is the project's
recorder. It records every document of a change set through one
`Projector.RecordEdits` call. Every flow that the host runs records each
document it writes through the same recorder, as one `content.edit` with the
actor `tool:<flow>`. Each transition contains:

- the translation's basis;
- the kind of operation that the run's change to the edition amounts to, as
  `change.Diff` would send it;
- the tool that made the change: the tool's stamp, or the run's only tool,
  without the counter that a pass of the update loop adds;
- as the row's producer, the producing tool's stamp (provider, model and
  governing context fingerprint).

The basis is the source that the run read before it started. So a source edited
during the run reads as drift. A run that reproduces a person's or an agent's
wording records nothing over their write. `kapi pull` records a server's
translation with a basis only where the server's record states that it was made
from the source in the checkout (`host.WithStatedBases`). It records any other
pulled translation without a basis. The producer of the row is the maker that
the server states: its kind, engine and tool (`host.WithStatedOrigins`). The
row has no governing context of the server. Kapi Desktop, `kapi apply`, ksed, the MCP
edit tools and the browser engine edit content through the change service. So
their edits reach the same recorder under their own origins.

`history.Store.Wrote` returns the writer of an edition's current content. This
is the change that set the edition to that revision, and a recorded write
takes precedence over an observed one. `LastWrite` and `Latest` read the most
recent change to one edition, or to every edition of a document, in one pass.
`Edition` and `Document` read the changes back, most recent first. A read of
the change service that shows at most a page of blocks calls `LastWrite` for
each edition it shows. A longer read calls `Latest` once. In both cases, a
read calls `Wrote` only for an edition whose most recent change did not
produce its current revision. This happens after a branch switch.

An edit made outside kapi records nothing at the time it is made. The change
service passes each block that it reads to its observer (`change.Observer`), and
`kapi up` passes the blocks of each translated file that changed since its last
run ([the record absorber](decision-ledger.md#the-record-absorber)).
The host's observer (`host/changes_observe.go`) compares every edition with the
changes in the history for it. If no recorded change produced an edition's
revision, the observer records one `content.edit` without runs for the document.
It has the actor `external` and the origin `observed`, and starts from the
revision in the history's last record. A revision from an earlier change
counts as explained, so a checkout of another branch records nothing. The read
checks the history again at the end (`history.Store.Reached`). So if a writer
in another process recorded its own change during the read, that change counts
as the explanation. A translation that moved with its text is explained too: the
document had it under another name, or the block no longer shows one that was
made from another text (`history.Store.Made`). An edition with no history is left alone. A flow's read of
a document that it has just committed is not observed (`change.Unobserved`).
The same applies to every read of a run that prints its change set instead of
writing it.

A project that declares redaction stores no withheld value in a record. The
recorder redacts the stored runs and the note with the project's rules, and
sends the originals to the project vault. It leaves the change set out. A
policy that detects entities needs a read's entity annotations, and a record's
runs do not include them. So under such a policy, a record keeps only
revisions and hashes, and the workspace home stores no edition. kapi rejects a
change to a translation with no file, and a gated run leaves the drafts it
does not deliver in the producer's cache.

When two logs that recorded one edit under different ids merge, the log keeps
the older id. Its rows replace the rows that the newer id projected
(`block_history_op`). The identity evidence on every transition lets history
re-attach after a reorder. Reconciliation against the history's priors
(`history.Store.Priors`, `reconcile.Blocks`) finds a recorded block among
siblings whose positions changed.

The block history is part of the workspace log. So a checkout reads another
machine's history with `kapi context sync`. Until the checkout pulls, a
translation whose source was edited before the clone's first pass is not
graded as stale there. `kapi up` and `kapi status` report this in one line
(`host.HistoryNotPulledNote`) when three things are true: the project sets a
backend, translations exist on disk, and the history is empty.

## Workspace home {#the-workspace-home}

[Projector](#the-projector) describes the operation fields and the three head
tables. This section covers the behaviour.

Each write to an edition with no file is one `content.edit` with the result.
It contains the runs, status and origin of each resulting block edition, the
basis, the block's identity signals, and the stamp that the producer uses to
return the draft again. The operation records its subject, the document's key
and the edition. The writer appends it with `workspace.Backend.RecordIf`. The
projector's lock is per process. So this check makes two processes that write
one edition, such as Kapi Desktop and an agent's MCP server, take turns. The
writer reads its expected head from the log (`SubjectHead`), never from a
projection, because a position is local to one log. If the head moves after a
change set settled and before its commit, kapi rejects the change set with
`doc_changed`, and nothing is written.

A write advances the head when it was staged on the current head. Otherwise it
is **divergent** and changes nothing. So two machines that wrote one edition
from one head reach the same head after their logs merge, in any order of
arrival. A pull then **rebases** (`Projector.RebaseWorkspace`). For a divergent
write whose blocks all still have their starting revision, the pull applies
the write onto the head as a new `content.edit` with the write as its cause.
The address ensures that two machines that rebase one write onto one head
create one operation. A divergent write that changed a block that the head has
since changed is a **conflict**. `kapi status` reports it, and Kapi Desktop
shows both wordings. A person's or an agent's write that advances the head
settles the conflict for every block it writes. Keeping the head's wording
also counts as such a write: kapi records a `set_content` that leaves a
contested block unchanged (`change.ContestedSession`). A delivery's release of
the whole edition settles every conflict on it.

The file home connects to the workspace home through a keeper
(`filehome.Keeper`). Under `on-converge`, a translation without a file is
stored in the workspace home, so a change set never delivers a file that the
ship gate withholds. Under `manual`, the translation is written to its file,
unless the workspace still has a draft of it. When the file exists, each block has
[a place of its own](#beside-a-file).

Every delivery (`kapi merge`, or `kapi up` for a locale that passed its gate)
writes the file from the workspace's copy, with the basis of each draft. It
then releases what it read with a `content.edit` that removes each block. The
release requires the head that the delivery read. So an edit that arrives in
between is delivered by reading again. A run that delivers a locale first
replaces the drafts from an earlier run with its own.

For a block that the workspace home does not store, a delivery writes the
draft in the block store (`materializeEdition`). The draft stays in the block
store after the file has other wording. So before a draft replaces wording in
the file, the delivery reads the record of the text
(`reviewedDocument.writtenOrApproved`). It leaves the wording in place when it
was approved for the present source, or when a person or an agent edited it and
nobody rejected it since. An edit for an earlier source stays as well, and the
block then
[waits for a person](decision-ledger.md#stale-and-rejected-blocks-as-work).

An edit made outside kapi has no source on record (`reviewedDocument.edited`).
Where the source changed since the change before the edit, nothing on record shows
which of the two came first. The edit stays all the same. It does not stay where it
can be of another block: its pair is a guess (`Overlaid.Guessed`), or another block of
the document has the source of that earlier change. The draft then replaces it. The
same applies to a block without any record. A copy of the source is no
edit when an earlier change replaced that copy with a translation. `git checkout`,
or another checkout of the project, then brought the copy back.

A translation that `kapi pull` brought counts as an edit when a person or an agent
wrote it on the server. When the record of the pull has no maker, it counts as the
draft of a run. A record from kapi 1.6.0 or earlier has none.

The workspace home can have an edit for a source that has changed since. The
delivery writes it to the file with its own basis, so the block is stale there too.
The content memory gets no pair from it (`editionWrite.earlier`).

### Beside a file {#beside-a-file}

A gate can withhold a language whose file exists. `host/withheld.go` has the rule
for the place of a block (`fileTranslations.atWorkspace`), and every reader and
writer uses it:

| The file has | The workspace home has | Place |
| --- | --- | --- |
| no translation, or the text of the original | a translation | workspace home |
| an outdated or a rejected one | an edit of a person or an agent | workspace home |
| a rejected one, or an outdated one that a run made | a tool's draft of the present original | workspace home |
| an outdated one that somebody wrote | a tool's draft | file, or the workspace home when a person asked for the draft |
| a current one, or one without a record | anything | file |
| the same runs | the same runs | file |

An older draft, made from an earlier original, is never the place beside a file
that has a translation. A rejected translation stays rejected in the file, and a
new draft takes its place in the workspace home.

- **Readers.** `readBilingual` in `host/verify.go` reads the file and joins the
  blocks of the workspace home (`joinWorkspace`), and `Overlaid.Withheld` marks
  them. Coverage, the plan, the checks and the review list use it. Kapi Desktop
  uses the same join through `OverlayRecordedTargets`. The earlier version of a
  block and the rejected wordings for the AI prompt come from the file and from
  the log of the workspace home, so they are the same before and after a draft is
  kept.
- **Change sets.** The layout sets `filehome.EditionFile.Apart` to `besideFile`,
  so one change set can write some blocks to the file and others to the workspace
  home ([the file home](../engine/file-home.md)).
- **Runs.** `keepDrafts` keeps the blocks whose draft has its place in the
  workspace home (`draftsBeside`), and leaves the others out. A block that the
  workspace keeps nothing of is written to the file by a change set, as before.
- **Deliveries.** `kapi merge` and `kapi up` write the file and then release what
  they read. When a run stops in between, the file has the block as current, and
  `settleKept` releases the other copy at the end of the next run.

When a person approves the translation in the file for the new original, that
translation is current, so the file is the place again. The next run releases a
tool's draft of the block, with the approval as its reason (`Release.Note`). The
wording of a person stays, and `kapi status` lists it as a conflict.

An older kapi on the same workspace does not read the blocks beside a file, and
its next run releases the tools' drafts among them. kapi then makes them again.

### Requested drafts {#requested-drafts}

Somebody can ask for a new draft of an edited text (`App.Redraft`). Where a ship
gate withholds the language, the stored draft then has the revision of the
translation it was asked to replace and the time of its approval
(`TargetOverlay.Replaces`, `ReplacesApproval`). The next delivery writes the draft
while the file has that translation with that approval. It leaves wording that
somebody wrote or approved after the request. In both cases it clears the fields.
The workspace home keeps the same draft with the request in its stamp. A delivery of
that copy clears the fields too, so a later merge does not replace wording that
somebody put back.
A run between the request and the delivery reads the translation of the file
again. It then leaves the stored draft and its fields (`blockstore.PutTarget`).
The time of an approval has whole seconds. A second approval of the same wording
in the second of the first one is therefore not distinguished from it.

The recorder counts each edit that a run or a delivery replaced
(`editRecorder.Record`, `unitWriteTally`): wording that an edit on record left,
or wording with nothing on record. `kapi up` and `kapi merge` print the count
with the first replaced translations. Their JSON has the count in
`replaced_edits` and every translation in `replaced`, with its words before and
after.

A translation's file can also appear in other ways. A person writes it,
`kapi pull` or a checkout adds it, or a pass writes it after `kapi.yaml`
switched to `manual`. The end of every run **settles** such an edition. The
workspace releases each block whose place is the file now, except the wording
that a person or an agent wrote and that is missing from the file. `kapi status` lists that wording as a conflict, and
`kapi merge` writes it into the file. When a person resolves it in Kapi
Desktop, the chosen wording is written into the file, and the workspace then
releases its copy (`host.ReleaseKeptWording`).

Whole documents fold into `document_head` by the same rule. A whole document
is a native document opened for editing without a file of its own, such as a
source inside a `.kpz`. A change reads the document at its head through its
format, applies the operations, and writes it through the same format. It
commits with a conditional record of the new bytes (`workhome.Documents`).

Deleting the checkout's `work/` loses no kept draft. The next `kapi up` uses
the stamps in the workspace home to write the producer's overlays back into
the block store, and the pass calls no provider for them. If a person or an
agent edited a draft after it was made, kapi restores it from the latest
producer draft, which the log keeps. Deleting the redaction vault loses the
withheld values, in kept drafts too.

## Sharing through a remote {#sharing-through-a-remote}

`host.ResolveContextBackend` reads `kapi.yaml` without opening a store.
`ContextBackendInfo.From` records how it resolved the backend.

| Project manifest | Backend | `From` |
| --- | --- | --- |
| No `server.url` | `local` | `default` |
| `server.url` | `server` | `venue` |
| A `context:` block | rejected with `project.ErrContextBlock` | |

Opening the server's remote also requires a project in a workspace.

`kapi pull`, `kapi push` and `kapi up` exchange the context of a project on a
server through one helper in the server plugin.
`kapi context sync` pulls, settles a merge when `--merged` gives one,
and pushes (`host.App.SyncProjectContext`). `kapi context sync --status`
reports the backend and the last known distance without contacting it. Every
shared backend is a `workspace.Remote` with the same layout:

| Path | Contents |
| --- | --- |
| `log/<writer>/<first-op-id>.jsonl` | the operations one workspace pushed, one JSON object a line, in id order |
| `blobs/<sha256>` | the payloads that those operations refer to |
| `checkpoints/<op-id>.kpz` | the projections as of one operation (`kpz.KindCheckpoint`) |

A remote that governs its content (`RemoteDescriptor.Governed`, a hosted server)
also lists `judged/<writer>/<op-id>.json` (`workspace.RemoteJudgedDir`). These
are judgement objects. Each lists the governed operations that the server
admitted. Only such a remote has them, and no push writes them. A pull reads
the objects that it has not read yet (`workspace_sync_judgements`). It records
the operations that they mark (`workspace_sync_admitted`).

A governed operation of a fetched segment with no marker is kept as a
suggestion. The pull records a verdict for it next to the segment
(`<segment>#unadmitted` in `workspace_sync_segments`). It marks the verdict as
already present on the remote, so no push sends it. It gives the verdict an id
just after the newest operation that the verdict refers to. The projector
reports which kinds are governed (`workspace.JudgedKinds`). kapi rejects a pull
from a governing remote through an applier that cannot report the kinds. A
server older than the markers rejects requests for the directory. Its remote
returns `workspace.ErrNoJudgements`, and the pull applies the server's verdicts
without markers.

`<writer>` is an id that each workspace creates once (`Workspace.WriterID`).
So a machine only adds files under its own name, and takes no lock. A remote
must support three operations, defined by
`workspacetest.RunRemoteConformance`: list a directory, read an object, and
create an object that does not exist. A second create with the same bytes does
nothing. A second create with other bytes returns `ErrObjectExists`.

| Adapter | Create-only write | Access |
| --- | --- | --- |
| `host/venue/contextremote` | the server's context object routes, which create an object once and reject other bytes under an existing name | the sign-in that `kapi auth login` stores, or a token in CI |
| `FileRemote` | a temporary file linked into place; tests use it, and the browser engine's folder remote uses its layout | the filesystem's |
| `MemoryRemote` | a map, packed into a transfer file | none |
| the browser engine's folder remote (`kapiSyncContext`) | the `FileRemote` layout in a folder that the page has access to, with each file written under a dot-name and moved into place | the folder that the person granted to the page |

`workspace.Sync` moves one project's operations.

- A **pull** lists `log/` and reads the segments that are new to this
  workspace. It merges their operations into the log by id
  (`workspace.Merge`) and passes them to the projector. If every merged
  operation sorts after the applied ones, the projector catches up. If one
  sorts before, it rebuilds in id order.
- A remote that implements `workspace.RemoteChanges` lists only the names
  created since the last pull. `workspace.Sync` keeps the position for `log/`
  and for `judged/` in `workspace_sync_meta`, once it has recorded every name
  that the position covers. It lists every name again after `RelistEvery`,
  because a position cannot show that the remote was restored from a backup.
  It also does so when the workspace has fewer records than the position
  covers.
- A **push** writes, as new segments, the operations that the remote may not
  have, with the blobs they refer to. It writes a checkpoint once the remote
  has `CheckpointEvery` new operations since its last checkpoint.

An operation lists its blobs in its payload's top-level `blob` field and
`blobs` list (`workspace.BlobRefs`). The
[projector's sync adapter](https://github.com/neokapi/neokapi/blob/main/core/projector/sync.go)
runs `RebaseWorkspace` after catching up or rebuilding. This applies
divergent edits in the workspace home onto the head.

On the [first pull](https://github.com/neokapi/neokapi/blob/main/core/workspace/sync.go)
into an empty project log, a governing remote can supply a checkpoint.
The receiver checks that the checkpoint covers the segments through its
last operation. It still merges the segments and can replay the log if
there is no usable checkpoint. From a peer or transfer file it always
replays the operations. [`JudgePulled`](https://github.com/neokapi/neokapi/blob/main/core/projector/judge.go)
applies the receiving workspace's policy to the recorded actors. An agent's governed change remains a suggestion.
A peer
cannot supply an authoritative verdict or checkpoint.

`projector.LocalKinds` excludes the following operations from outgoing
segments.

| Kind | Why it stays local |
| --- | --- |
| `project.register`, `project.forget` | The registry describes this machine's checkouts. |
| `checkpoint.write` | The sync adapter publishes remote checkpoints separately. |
| `context.check` | A check records a session, paths and quotations. |
| `gate.verdict` | A checkout's admission decision applies only in that workspace. |

Outgoing segments also leave out received operations (`Op.Received`, the
`received` column of `workspace_ops`). The projector sets the flag in the same
insert that records the operation, when it is a `decision.record` whose entry
came from a server (`state.OriginVenue`), or any write whose origin is `pull`
(`projector.OriginPull`): a translation a pull wrote to its file, or terms it
copied from the server. The flag stays with the row in this log and is not
written into a segment. The operation replays like any other. The migration
that adds the column marks the operations already in a log from the origin in
each payload. An edit stored in a blob keeps its origin in the blob and is not
marked.

A rule widened to the whole workspace is still [sent with the
project](https://github.com/neokapi/neokapi/blob/main/core/projector/sync_rules_test.go)
where its `rules.write` was recorded. A checkpoint includes those rules too.

The workspace stores its records about a remote in `workspace.db`, keyed by
the project and the remote. The records contain the operation ids on the
remote, the segments read and whether they are merged, and the last contact.
Every context result and `kapi status` include a sync line
(`N to push, M to pull`). kapi computes it from these records without
contacting the remote. The push count separates the context operations
(`context.*` kinds) from the store writes next to them. For a remote never
contacted, there is no pull count. An unreachable remote returns
`ErrRemoteUnreachable`, and the CLI exits with status 5.

A **transfer file** is the same layout in one `.kpz` (`kpz.KindContext`).
`kapi store export` pushes the project into a `MemoryRemote` and packs it.
`kapi store import <file>.kpz` unpacks a transfer file and pulls from it.

## Joining across the two files {#joining-across-the-two-files}

`projectdb.DB.Join` runs a function on one connection with both files open:
the projection as `main` and the context store attached as `context`
(`projectdb.ContextSchema`).

```sql
SELECT DISTINCT bt.block_hash
FROM block_texts bt
JOIN context.tb_terms t ON instr(bt.text_lower, t.text_lower) > 0
WHERE t.concept_id = ?
```

The connection has `PRAGMA query_only=ON` for the length of the call. It
detaches the context store at the end, so the pooled connection returns to the
pool unchanged. A join only reads. A write across both pools is two
transactions. For this reason, the decision ledger and the content memory are
in the same pool: a decision and the wording that the content memory takes from
it must be written atomically.

## Settings for every pool {#the-three-settings-every-pool-is-opened-with}

`storage.ProjectOptions()` is `ImmediateTx`, `SerializeWrites` and
`CrossProcessWrites` together:

- **`BEGIN IMMEDIATE`** on every transaction. A deferred transaction that reads
  before it writes must upgrade its lock. SQLite rejects a contended upgrade
  immediately, without checking `busy_timeout`. Taking the write lock at the
  start moves the wait to a place where the busy handler applies.
- **An in-process FIFO permit** (`core/storage.writeGate`), held by every write
  for its whole duration. SQLite's busy backoff does not track which writer has
  waited longest. At dogfood scale, a stream of small unit-state writes
  completed 32 of 2650 attempts against a content-memory writer that saturated
  the file. The permit prevents this writer starvation.
- **A cross-process advisory lock** on `<database>.lock`, a separate file next
  to the database. It is taken inside the permit and released by the same
  `Commit` or `Rollback`. It is `flock` on Unix and `LockFileEx` on Windows,
  and a no-op on a build with neither. The separate file avoids interference
  with SQLite's locks on the database.

`core/storage/write.go` applies both. `ExecContext`, `Exec`, `BeginTx` and
`Begin` shadow the promoted `*sql.DB` methods, and take the gate and then the
lock. Reads stay promoted and are never gated. Under WAL, a reader never blocks
a writer and never waits for one.

Permits and locks are per file. A long block-store transaction locks only the
projection, allowing review decisions to be written concurrently to the context
store.

Two consequences at the call site:

- A block-store session from `Blocks()` is one transaction over a whole
  purge-and-refill. So it keeps the projection's permit from `Begin` to
  `Commit`. A write to the same pool from the goroutine with the permit
  would deadlock. kapi returns `storage.ErrWriteGateReentrant` instead of
  hanging.
- A second kapi process on the same project waits on the cross-process lock,
  not in SQLite's backoff, for both pools. It tries the lock again after a
  pause that starts at 1 ms and doubles up to 50 ms. It stops waiting as soon as
  its context is done.

## Contention harness results {#what-the-contention-harness-measured}

`scripts/contention-harness -mode=workspace` runs the workload that the split
creates:

- 16 writer processes that act like agents, each in its own checkout, write
  small transactions into one shared context store;
- one reader process that acts like the desktop app polls the store for
  changes;
- one process that acts like the CLI keeps a purge-and-refill transaction open
  over its own projection.

The harness uses eighteen operating-system processes, because an in-process
permit can only order writers that share a handle.

Target: zero failed writes across every stream, and a p99 below 50 ms for the
small writes of an observation and a decision.

Measured over 120 s at dogfood scale (75 000 blocks, 20 000 content-memory
entries, 2 000 concepts, 75 000 units), 16 agents recording a decision once a
second and promoting wording into the content memory every tenth round:

| Workload | ops | failed | p50 ms | p95 ms | p99 ms | max ms |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| agent: decision put | 1895 | 0 | 0.68 | 4.80 | 30.19 | 76.99 |
| agent: register in workspace | 16 | 0 | 0.33 | 0.53 | 0.53 | 0.53 |
| agent: content-memory promotion | 198 | 0 | 33.19 | 48.78 | 90.98 | 105.36 |
| desktop: poll for change | 599 | 0 | 16.36 | 25.44 | 29.89 | 33.47 |
| CLI: projection purge+refill | 11 | 0 | 74.81 | 93.26 | 93.26 | 93.26 |
| CLI: context write | 11 | 0 | 32.13 | 44.07 | 44.07 | 44.07 |

The measured projection transactions took 75–93 ms, and agent decision writes
met the p99 target. Content-memory promotion and projection writes are
reported separately from the latency target for small context writes.

**Content-memory writes have additional indexing costs.** `memory.Add`
maintains the FTS5 tables row by row, and this cost grows with the corpus. On
this store, with a single writer and no other process on the file, it costs
32 ms at the median and 47 ms at the 99th percentile. The sixteen-process run
above measures 33 ms and 89 ms. So contention adds about a millisecond to the
median. A 50 ms target for that write would measure FTS5, not the workspace. A
server worker with a batch of entries should use `BulkAddWithStream`, which
writes the batch in one transaction. At the decision rate
(`-memory-every=1`), the store saturates, and the tail latency rises with it.

**Cross-process locking reduces tail latency.** With only the in-process
permit, sixteen agents recorded zero failed writes. But the write had a 66 ms
p99 and a 778 ms maximum, with a median of 0.45 ms. The tail came from
`busy_timeout`, not from the work. A writer that loses the race sleeps for a
fixed step of the backoff ladder (1, 2, 5, 10, 15 and 20 ms, then 25 ms three
times, 50 ms twice and 100 ms), then tries again. So a lock released a
millisecond later stays free for the rest of the step. Waiting on the
cross-process lock reduced the p99 to 21 ms and the maximum to 57 ms on the
same configuration.

## Reading from a write-restricted sandbox {#reading-from-a-write-restricted-sandbox}

A check may run where it can read the workspace but not write to it: a
restricted sandbox, a read-only mount, or a workspace owned by another account.
Under WAL, opening the database is a write, because SQLite creates the
write-ahead log's shared-memory index next to the database on the first
connection.

`storage.OpenReadOnly` handles this in two steps. It first opens the database
in place, skips the journal-mode switch, and sets `PRAGMA query_only=ON` on
every connection. If SQLite still cannot open it, it copies the database and
its log to a writable temporary directory and opens the copy. The copy is
deleted when the handle closes. The workspace then reports that it is
read-only. It serves reads and rejects a write with `workspace.ErrReadOnly`,
so no write is silently lost.

## Synchronized folders {#a-synchronized-folder-is-refused}

kapi rejects a workspace in a synchronized folder. `workspace.CloudSyncedDir`
matches a workspace root one path segment at a time, case-insensitively,
against the folder names of iCloud Drive, Dropbox, OneDrive and Google Drive.
A prefix match must end at a space, a hyphen or an underscore. So
`OneDrive - Contoso` matches, and `OneDriveProjects` does not. The message
gives the folder, the product and the fix: set `KAPI_DATA_DIR` to a directory
outside it.

SQLite keeps a database, a write-ahead log and a shared-memory index
consistent through byte-range locks that the operating system enforces. A sync
client copies each of the three files whenever it detects a change. It takes
no lock, and it replaces a file under an open handle when a second machine
writes. The result is a database whose log describes a different state from
the main file. SQLite reports this as corruption, long after the copy. The
cost of the rule is a false positive on a directory that only has one of those
names.

## Adoption out of the embedded layout {#adoption-out-of-the-embedded-layout}

Before it binds the subsystems, `projectdb.Open` checks whether the context
store has any user table, because binding creates those tables. If the context
store is empty and the projection still has context tables, the workspace
adopts them.

Every context row moves, because no process can reproduce one. The terms, the
content memory, the voice profiles and every record in the decision ledger are
read from the old store and recorded in the new one. The old store's own
migration runs first. So for a project that predates the ledger, its rows are
moved into a ledger before they are read.

The list of tables to drop afterwards is computed. kapi builds an empty
projection in memory. Its tables are the tables that a projection may contain.
Every other table in the file belonged to a subsystem that has moved out. kapi
drops virtual tables first, because dropping them also drops their shadow
tables. The whole pass is best-effort. If a project cannot be adopted, it keeps
both copies and works from the context store, which `kapi store import` fills
from the checkout's own files.

## Locales, presence and drift {#locales-presence-and-drift}

Every subsystem keys its rows by the canonical BCP-47 locale next to the text:
the content memory's variants, the terms store's terms, the block cache's
`targets/<locale>` overlays and its `block_texts` rows. The stores apply
`locale.Normalize` on every write, read and list. So a producer that writes
`targets/nb_NO` and a reader that requests `targets/nb-NO` use one overlay.
Rows that a store wrote before it normalized locales use the project manifest's spelling
from that time. `projectdb.NonCanonicalLocales` reports them across both
pools, with the pool of each row. `kapi status` and `kapi up` print the report
once, with the fix for that pool. The projection is derived, so deleting the
database and running `kapi up` derives every row again. The context store is a
projection of the log, and the stores normalize on write. So
`kapi store rebuild` writes its rows again under the canonical spelling.

An empty subsystem in an existing database behaves in the same way as a
missing store. The terminology gate enforces nothing on a project with empty
terms tables, `kapi up --plan` never creates state, and `kapi pack` includes
only non-empty parts. `projectdb.DB.DetectStoreDrift` treats "store missing"
as *the block cache has no blocks*.

## Browser build {#the-browser-build}

`core/storage` has a driver for every build. The browser driver
(`core/storage/driver_js.go`) runs the SQL on the official SQLite WebAssembly
build. It reaches the build through a bridge that the page installs before the
engine starts. In the browser, the following are the same native code: the
workspace, its operation log, the projector, the content memory, the terms
store, the voice store, the decision ledger, the context graph and the block
cache. A lab's writes are operations in the log, and the projector is their
only writer. The workspace is under the engine's data root, `/.kapi-data`.

The driver declares its capabilities in a profile (`storage.DriverProfile`):
one connection per file, no WAL, and no lock that another process respects.
The engine runs in a dedicated Worker. There, the databases and the engine's
files are in the origin private file system (SQLite's `opfs-sahpool` VFS), and
they survive a reload. One tab has access to them. If a page cannot get access,
because another tab has it or the browser lacks the API, it keeps them in
memory, and the profile reports the lower durability. A tab takes over the
workspace by stealing the Web Lock that identifies its owner. The owner's
Worker detects this when its lock request is rejected, and its page continues
in memory. The browser copy is a cache of the log. So a page can export the
workspace as a `.kpz` and import it back, store a terms store outside every
project as a terms bundle, and sync a project's context through a folder it
was given.

A database file belongs to its driver. So code calls `storage.Exists`,
`storage.Remove`, `storage.Rename` and `storage.List` for a database file, and
never the file system. A SQLite file in the page's file system is read into
memory the first time a store opens its path. FTS5 word search uses
`unicode61` there, because the module has no ICU tokenizer.
`make test-stores-oneconn` runs the store suites natively, with every pool
limited to one connection and WAL off. `make test-wasm-stores` runs them under
`GOOS=js` over the browser driver. The
[WASM Engine ABI](../surfaces/wasm-engine-abi.md) note describes the
mechanics.

## Workspace location {#where-the-workspace-is-stored}

The data root is `host.DataDir()`, resolved in order:

```text
$KAPI_DATA_DIR            the whole path, used as given
$XDG_DATA_HOME/kapi       on every platform, when the variable is set
macOS                     ~/Library/Application Support/kapi
Linux and the rest        ~/.local/share/kapi
Windows                   %LocalAppData%\kapi
```

Inside a `go test` binary, the data root is a directory for that process under
the system temporary directory, unless `$KAPI_DATA_DIR` sets a root. The first
resolution in a test binary removes the roots of test binaries that have
exited. Each root's name is its process id. On macOS, process ids wrap at
99999. So kapi also removes a root that was last written before the current
holder of its process id started. A package whose `TestMain` runs through
`devenvtest.Main(m, host.RemoveTestDataDir)` removes its own root when its
tests finish. A released binary is not a test binary. For this reason, every
in-repo surface that launches one sets `$KAPI_DATA_DIR` as part of the
isolation contract.

A development build does not open the data of a published one at the platform's
default place (the
[rule](/contribute/architecture/context/context-store-and-graph#where-the-workspace-lives)).
`core/dataroot/devbuild.go` contains the rule, and `version.IsDevBuild`
determines which builds it applies to: no version, `dev`, `git describe` output
with commits after the tag or `-dirty`, a bare commit id, and the version
`0.0.0` that a release workflow uses when it publishes nothing. Releases,
release candidates and published snapshots are not development builds.

- The mark is the file `development-build` in the data root. The data is a
  `workspaces/`, `checkouts/` or `drafts/` directory. Installed plugins and
  lock files do not count as data.
- `dataroot.AdmitBuild(path)` runs before a store is opened or a state
  directory is created: in `LocalBackend.open`, `project.EnsureLayout` and
  `dataroot.EnsureCheckoutDir`. It also sets and removes the mark.
- `dataroot.CheckBuild()` runs the same test and writes nothing. Project
  resolution calls it, so a command stops before it starts on a project.
- `KAPI_ALLOW_DEV_BUILD=1` (or `true`, `yes`) allows a development build. The
  processes that kapi starts inherit it. It leaves the data without a mark.
- A kapi older than this rule does not remove the mark. A workspace that a
  development build created and only such a kapi used afterwards stays open to
  development builds.

## Related {#related}

- [The context store and graph](/contribute/architecture/context/context-store-and-graph):
  the decision this note implements.
- [Block state and the decision record](/contribute/architecture/context/block-state-and-decisions):
  the ledger in the context pool.
- [Note: Context graph](context-graph.md): the graph copy in `workspace.db`.

---
sidebar_position: 4
title: "Workspace storage"
description: The files a workspace keeps, the tables each pool holds, the backend, the projector and the operation format, the block history and the workspace home, sharing through a remote, the three settings every pool is opened with, what the contention harness measured, the browser build and where the workspace is stored.
architecture: ../../architecture/context/context-store-and-graph.md
keywords: [workspace, context store, projection, SQLite, ATTACH, WAL, advisory lock, write gate, contention, read-only, implementation note, neokapi]
---

# Workspace storage

Implements [the context store and graph](../../architecture/context/context-store-and-graph.md).

The files a workspace keeps, the tables in each pool, and how kapi opens and
queries them.

## The files {#the-files}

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
is `projects`. A project's file is `FileNameFor(key) + ".db"`: the key verbatim
when it is already a safe file name (1 to 64 characters of `a-z`, `0-9`, `-`
and `_`), so a directory listing reads as the projects it holds, and otherwise a
sanitized prefix of at most 32 bytes followed by the first eight bytes of the
key's SHA-256 in hex. An empty key files under `unidentified.db`.

A recipe that states neither an `id:` nor a `name:` takes
`workspace.KeyForCheckout(normalizedRoot)`: `at_` followed by the first ten
bytes of `SHA-256` over the slash-separated normalized checkout path, in
lowercase unpadded base32.

The projection stays in the checkout at the checkout's `work/store.db`
(`project.Layout.StorePath()`).

## The tables each pool holds {#the-tables-each-pool-holds}

| Tables | Subsystem | Pool |
| --- | --- | --- |
| block cache, overlays | `core/blockstore` | projection |
| `store_meta` | `core/projectdb` | projection |
| `tb_*` | `terms/` | context |
| `tm_*` | `memory/` | context |
| `voice_*` | `voice/` | context |
| `unit_decision`, `unit_view`, `document`, `document_adoption`, `checkout`, `state_meta` | `core/state` | context |
| `block_history`, `block_history_op` | `core/history` | context |
| `edition_head`, `edition_subject_head`, `document_head` | `core/workhome` | context |
| `projector_cursor` | `core/projector` | context |
| `graph_nodes`, `graph_edges` | `host/storage/graph` | workspace |
| `workspace_projects`, `workspace_checkouts` | `core/workspace` | workspace |
| `workspace_ops` (arrival `seq`, operation `id`, optional content `address`, optional `subject`) | `core/workspace` | workspace |
| `workspace_blobs` (`sha256:` digest, size, gzip-compressed bytes) | `core/workspace` | workspace |
| `workspace_rules` | `core/workspace` | workspace |
| `workspace_agent_sessions` | `core/workspace` | workspace |

Each subsystem migrates its own schema under its own ledger table
(`storage.Migrate(db, "<subsystem>", …)`), so a subsystem evolves without
replaying anyone else's migrations, whichever pool it binds to. The rules and
sessions schemas migrate lazily on first use, so a workspace whose projects
widened nothing pays nothing for the table.

`core/projectdb` opens both project pools and hands each subsystem its handle.
Callers name a capability rather than a file: `Blocks()` and
`BlocksAutocommit()` come from the projection, and `Memory()`, `Terms()`,
`Voice()`, `Work()`, `History()`, `Heads()` and `Raw()` from the context
store.

## The backend {#the-backend}

`core/workspace.Backend` is where a workspace's authoritative copy is held:

| Method | What it answers |
| --- | --- |
| `Describe` | which backend this is, where the workspace is, whether it can be written |
| `Registry` | the workspace-wide database: registry, graph, operation log, widened rules, agent sessions |
| `Project` | one project's context store, created on first use |
| `HasProject` | whether a project's context store exists, without creating it |
| `Forget` | drop one project's context store |
| `Record` | append operations, minting an id for each one received without an id; an id or content address the log holds is not written twice |
| `RecordIf` | `Record`, appending only while each named subject's last operation is still at the position the writer read (`ErrHeadMoved` otherwise) |
| `SubjectHead` | the local position of the last operation on one subject of one project |
| `Since` | read operations back from a local arrival position |
| `Select` | read one project's operations, or one kind's, from a position |
| `PutBlob`, `Blob` | keep the bytes an operation names under the digest of those bytes, up to 64 MiB each |
| `Head` | the arrival position of the last operation, recorded here or merged in |
| `Close` | release every handle the backend owns |

`Registry` and `Project` answer with handles the backend owns: a caller reads
and writes through one and closes the backend, never a handle. One adapter
ships, `workspace.LocalBackend`. `core/workspace/workspacetest.RunConformance`
is the suite every adapter passes: one table of behaviours, driven against
whatever backend a factory hands back.

## Projects register on first use {#projects-register-on-first-use}

Opening a project records it in `workspace.db`: its key, the display name the
recipe carries, the checkout paths it has been seen at on this machine, and
when it was last active. Re-opening replaces the display name, adds the
checkout to the list, and moves the last-active time forward; a registration
that has not changed writes nothing, so the log's revision holds for unchanged
context.

Checkout paths are hints, machine-local and normalized through
`host.NormalizeCheckoutPath`, so a directory reached through a symlinked parent
and the same directory reached directly are one entry. A surface listing
projects offers them to open; a checkout that has moved stays in the list
until the project is opened somewhere else.

The project's settings (`projectdb.DB.Setting`) are team choices that are
neither content nor governance, such as the saved filters a team shares. They
sit in the context store.

## The projector {#the-projector}

`core/projector` is the only writer of `tb_*`, `tm_*`, `voice_profiles`,
`voice_profile_versions`, `unit_decision`, `document_adoption`,
`block_history`, `block_history_op`, `edition_head`, `edition_subject_head`,
`document_head` and `workspace_rules`
([the context store and graph](../../architecture/context/context-store-and-graph.md#the-stores-are-projections-of-the-log)).
A write is two transactions under one in-process mutex per context store: the
operation into `workspace_ops` (and its steps into `workspace_blobs` when they
pass 32 KiB), then the store calls, then the cursor. The mutex is keyed by the
context pool, so two projectors over one store in one process take turns; a
second process on the same store applies what the first recorded on its next
write, from the cursor.

A step stores content-memory entries in the `.memory.json` bundle's entry form
(`memory/kmb`), concepts and relations as the terms store's own JSON, and voice
profiles as `core/profile.VoiceProfile`. A step is applied with the store call
that made it, so `Bulk` steps go through `BulkAddWithStream` and single writes
through `AddWithStream`. A run of 32 or more single writes, in one batch or in
consecutive operations during a rebuild, goes through `ReplayWithStream`: the
same rows as `AddWithStream`, one transaction, and the two FTS5 tables rebuilt
once afterwards.

A ledger entry is one `decision.record` operation, addressed
`decision:<project>:<entry id>`; runs of them, which an import produces by the
thousand, are applied in one transaction by `state.ApplyEntries`, live and in a
rebuild.

A document adoption is one `document.adopt` operation whose step carries a
`state.Adoption` (key, path, digest, the content hash of each block, and
`prev`, the id of the adoption the key held), addressed `adopt:<project>:`
followed by its id, `state.AdoptionID`: the hex SHA-256 over the key, the path,
the digest and `prev` joined by NUL. The digest is `sha256:` followed by the
SHA-256 over the content hashes joined by newlines. `state.ApplyAdoptions`
keeps one `document_adoption` row per key: the id, path, digest and content of
the adoption with the latest moment (ties broken by the greater digest, then
the greater path, then the greater id) and the earliest moment as `first_at`,
so the rows are the same whatever order the operations are applied in. The
next adoption of the key names the row's id as its `prev`, which is what makes
a return to an earlier path or content an adoption of its own.

An applied edit is one `content.edit` operation per document. Its payload is the
`projector.Edit` itself rather than a list of steps:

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

`runs_before` and `runs_after` name blobs holding `model.CanonicalRunsJSON` of
the edition, the bytes `model.RunsRevision` is computed over; a tool's edit
leaves them and `change_set` out, and carries on each derived edition's
transition a `producer`, the `model.Origin` the producing tool stamped
(provider, model, profile and governing context fingerprint), which a file of
strings keeps nowhere else, and on every transition the `tool` that changed
the edition where the record names one. `ops` lists the kinds of the
operations that changed the edition, in the order they applied. An observed
edit (actor `{"kind": "external"}`, origin `observed`) keeps revisions and
hashes only and names no operation. A tool's edit keeps no runs, except that a
write to the workspace home keeps `runs_after` whoever made it (below). Under a declared
redaction policy, `host.App.EditRecorder` redacts the runs and the note with
the project's rules before they are stored, each run sequence as the source of
a block named `edit:<doc>#<block>@<edition>:<revision>` so the project vault
keeps its originals under the content they came from, and leaves `change_set`
out; a policy with the `entities` detector keeps no runs and no note. `blobs`
lists every blob the payload names,
because `workspace.BlobRefs` reads a payload's top-level `blob` and `blobs` and
nothing deeper, and those are the blobs a push writes and a pull fetches. An
edit whose JSON passes 32 KiB moves into a blob, and the payload becomes
`{"blob": …, "blobs": […]}` with the same list. The operation's address is
`edit:<project>:` followed by the hex SHA-256 over the project, the document
key, the actor and, for each transition, its block, key, edition, revisions,
basis and the address of the operation that last left the edition at the
`before` revision (`history.Store.Reached`). `Projector.RecordEdits` looks
those addresses up after catching up, under the projector's lock, one
`(block, edition, before)` at a time through the `block_history_reached` index,
and records every edit it is given in one write to the log and one catch-up;
`RecordEdit` is the same call for one edit. Within one call, an edit that
extends an earlier one in the call names that edit's address instead.

The projector writes one `block_history` row per transition, with the operation
id and the operation's own instant, so a rebuild writes the same rows:

| Column | Holds |
| --- | --- |
| `doc`, `block`, `edition`, `op` | the primary key, in the order the per-edition reads walk it: the document key, the block as read, the edition key, the operation |
| `key` | the durable key reconciliation assigned, where there is one |
| `before`, `after`, `basis` | edition revisions, `absent` for an edition created or removed |
| `content_hash`, `context_hash` | the block's identity signals after the change |
| `actor`, `actor_name`, `session` | `person`, `agent`, `tool`, or `external` for a change made outside kapi that a read observed |
| `origin` | `apply`, `ksed`, `mcp`, `browser`, `desktop`, `extract`, `context`, `flow:<name>`, `merge`, `pull` or `observed` |
| `producer` | the producing tool's `model.Origin` as JSON, empty when the transition carries none |
| `ops` | the kinds of the operations that changed the edition, comma-separated, empty when none explains it |
| `tool` | the tool in a flow that changed the edition, where the record names one |
| `at` | the operation's instant, RFC 3339 with nanoseconds in UTC |

A write to the workspace home is a `content.edit` with `"home": "workspace"`
and up to four more fields: `edition` (the edition the write changed, in its
text form), `base` (the operation the edition's head was at when the write was
staged, empty for the first), `cause` (the divergent operation a rebase
carries over) and `release` (true for a delivery's release of the whole
edition). Each of its transitions also carries the edition's `status`, its
`origin` and, for a producer's draft, a `stamp` (`{"key", "provider",
"config", "source", "runs"}`: the block-store overlay key, the reuse fields of
the overlay the producer serves the draft from, and the overlay's runs where a
later step of the flow changed the draft). Its transitions carry `ops` and
`tool` as any edit's do: a change set's kinds, a producer's draft as
`set_content` or `replace_text` (`change.EditionKind`, the kind `change.Diff`
would send) with the tool the flow names, and a release as `remove_edition`.
A rebase carries the transitions of the write it carries over, with their
kinds and tool. Under a declared redaction policy
the runs and the note are redacted as the recorder redacts them, under the
same vault names, the change set is left out, and `workhome.Home` puts the
originals back from the project vault where it reads a row; a policy that
detects entities rejects the write. The operation's `subject` column
holds `<doc key>@<edition>`, and the address adds `workspace`, the edition, the
base and the cause to what it covers, so two machines that rebase one write
onto one head record one operation. `workhome.Home` and the projector append
it with `LocalBackend.RecordIf`: the same IMMEDIATE transaction as `Record`,
which first reads `COALESCE(MAX(seq), 0)` over `(project, subject)` through the
partial index `idx_workspace_ops_subject` and appends nothing when it differs
from the head the writer read (`workspace.HeadMovedError`). The writer reads
that head with `SubjectHead` before the projector catches up.

The projector folds those operations into two tables:

| Table | Key | Holds |
| --- | --- | --- |
| `edition_head` | `doc`, `edition`, `block` | `rev`; `runs`, the canonical run JSON inline when it is at most 16 KiB; `blob`, the address of the blob holding it; `status`; `origin` as JSON; `basis`; `stamp`; `op`, the write that left the row |
| `edition_subject_head` | `doc`, `edition` | `path`, where the document was at the head; `op`, the operation the head is at; `last`, the largest operation id folded; `divergent`, a JSON list of `{op, blocks: [{block, before, after}], release}` for the writes that did not advance the head and that nothing has settled since |

A write whose `base` equals `edition_subject_head.op` advances the head: each
block it changed is written to `edition_head`, or deleted for an `after` of
`absent`. A `cause` removes that write from `divergent`, a `release` empties
`divergent`, and a person's or an agent's write removes the blocks it wrote
from every write in `divergent`, dropping a write left with none. Any other
write is appended to `divergent`. A write whose id sorts before `last` arrived out of order
(merged in from another log), so the projector selects every operation on the
subject (`OpQuery.Subject`), folds them again in id order (`workhome.Fold`)
and replaces the subject's rows (`workhome.Store.Replace`). The runs of a
foreign write are read from its blob as it is folded, so a rebuild writes the
rows the live writes left. Neither table keeps a log position: a checkpoint
carries both, and a position read from another machine's log would mean
nothing here.

A write to a document the workspace home keeps whole (a KPZ's source opened
for editing) is a `content.edit` with `"home": "workspace"`, no `edition`, and
a `document` field: `{"format", "blob"}`, the format that reads the document
and the address of the blob holding its bytes after the write, which `blobs`
lists too. `base` is the operation the document's head was at, `doc_before` and
`doc_after` are its revisions (`sha256:` over the bytes), and the transitions
are the editions the change set changed, as a write to a file records them; the
write that opens a document carries none. A person's or an agent's write also
lists in `document.decided` the blocks it wrote or kept, each `{block,
edition}` with `edition` empty for the document's own. A rebase or a discard of
a divergent write names that write in `cause`, records the head's bytes again,
and lists in `document.contested` the blocks the rebase left for a person,
none for a discard or a rebase that carried every block over. The `subject`
column holds `document:<doc key>`, and the address adds `workspace`,
`document`, the base, both revisions, the format and the blob, and for a write
with a cause, the cause and the contested blocks. The projector folds those
operations into a third table:

| Table | Key | Holds |
| --- | --- | --- |
| `document_head` | `key` | `path`, the reference the head was written through; `rev`; `format`; `blob`; `op`, the operation the head is at; `last`, the largest operation id folded; `divergent`, a JSON list of `{op, before, after, contested}` for the writes that did not advance the head, `contested` listing the blocks a rebase left |

A write with a `cause` leaves the head where it is: it drops the divergent
write it names when it lists nothing contested, and otherwise sets that
write's `contested`. Any other write whose `base` equals `op` advances the
head, and one with another base is appended to `divergent`. A person's or an
agent's write that advances the head removes the blocks it decided from every
`contested` list and drops a write left with none; a divergent write nobody has
rebased stays until its rebase or discard. A write received out of order
folds the document again from every operation on its subject
(`workhome.FoldDocument`, `Store.ReplaceDocument`).

The projector also writes one `block_history_op` row per operation: its id
(the primary key), its content address (unique) and its document, so the
address is stored once per operation rather than on each of its rows. An
operation received for an address another operation holds takes its place,
the other's rows and its `block_history_op` row removed first: that is the
operation a merge kept in place of a held one with the same address (the older
id, `workspace.LocalBackend.Record`), and the rows it leaves are the rows a
rebuild from the merged log writes.

Runs of consecutive `content.edit` operations are written in one transaction,
live and in a rebuild, with one prepared statement. A row received for a
key the table holds is written again with the new values, so the same
operation applied twice writes the same rows. Operation ids sort by time, so "most recent" is
`ORDER BY op DESC`, and SQLite's `MAX()` with bare columns gives the latest row
per block for `history.Store.Priors` in one statement. `history.Store.Latest`
reads the latest row of each edition of a document, one primary-key seek per
edition. Where the latest row did not leave the revision an edition holds (a
branch switch brought back another), `history.Store.Wrote` finds the row that
did, a recorded write before an observed one, which is how coverage, a
decision, the review context and a push find the write behind a translation;
the staleness gate reads the source alone and takes the latest row. A second
index, `(doc, op)`, serves the reads of a whole document, and a third,
`block_history_reached` on `(doc, block, edition, after, op)`, the address
lookups of a recording, the `Wrote` lookups and an observing read's check of
the revisions it found.

`Rebuild` deletes every row of the projection tables, skipping the FTS5 shadow
tables (emptying the virtual table empties them), resets their `sqlite_sequence`
entries so autoincrement ids repeat, narrows every rule whose origin is the
project, and replays the project's operations in id order. When a checkpoint
stands it loads the checkpoint's tables first and replays only the operations
the log received after it. A checkpoint's tables are JSON Lines, one object per
row with each cell tagged by its SQLite type (`{"i": 1}`, `{"s": "x"}`,
`{"b": "<base64>"}`), and carry the `rowid` of every table whose rows are not
numbered by an INTEGER PRIMARY KEY. A table whose lines pass 1 MiB is cut, at
line boundaries, into parts of at most 16 MiB, each stored as a blob and named
in the checkpoint's manifest (`kpz.CheckpointMark.Parts`, table and blob, in
load order) and in the `checkpoint.write` payload's `blobs`. A table that only
grows is cut at the same lines each time, so successive checkpoints share its
earlier parts. `workspace.Applier.CheckpointMark` reports the parts, and
`workspace.Sync` writes them to `blobs/` before the checkpoint on a push and
fetches them before installing it on a first pull. A rebuild that cannot load
a checkpoint empties the tables again, replays the whole log and reports the
checkpoint under `Failed`; one that meets operations of a kind in
`projector.RetiredKinds` counts them under `Retired`.

### Recording, forgetting and rebuilding {#recording-forgetting-and-rebuilding}

A write records an operation carrying the rows it puts or removes, with every
timestamp the store would take from the clock filled in from the operation's
instant, and a write that would leave the store as it is records nothing. An
operation larger than 32 KiB keeps its steps in a blob it names; a batch of
entries or concepts is split so each blob stays well inside the 64 MiB bound. A
pass that writes many rows (an import, a convergence run's absorbed record)
collects them into one batch, recorded as one operation per store.

Applying a `voice.write` step writes each profile it contains. A profile the
store lacks is created, and a profile it holds is updated when its content
differs, with the replaced version archived. A writer that records into the
project's log without a checkout of its own, such as a shared server, builds
the operation with `projector.VoiceWrite`. That writer cannot know which
profiles a checkout holds, so the same operation applies to a checkout that
never held the profile and to one holding an older version, and removing a
profile the checkout lacks is not an error. The profile's id is its name as
`profile.Slug` spells it. The writer records the operation beside the
`context.edit` that names the change; the history reads the context operation,
and the store applies the `voice.write`.

`Workspace.Forget` records a `project.forget` operation when it removes a
project's context store, and a store that has applied nothing starts after the
project's latest one, so a project registered again begins with an empty
context. A rebuild starts there too. The operations before the removal stay in
the log for history and count as not held: the log records one again when it is
received again, a pull counts it as new, and a push leaves out everything
before the removal. The removal also clears what the workspace recorded about
the project's remotes, so a project imported or pulled again after a reset gets
its context back.

On a log one machine wrote, a rebuild leaves the rows the writes left; the
voice store stamps an edit and the version it archives from the clock, so those
two columns are the exception. A log written before an operation kind was
retired still holds operations of that kind, because the project resets data
rather than migrating it. A rebuild leaves them out and counts them
(`RebuildReport.Retired`, from `projector.RetiredKinds`): `unit.record`, the
ledger's entries before they were `decision.record`, is one, and
`kapi store import` reads those decisions in again from the shards.

A checkpoint (`Projector.Checkpoint`, behind `kapi store rebuild
--checkpoint`) writes every projection table as it stands, with the project's
widened rules, into a `.kpz` of kind `kapi-checkpoint`, stores it as a blob and
records a `checkpoint.write` operation naming it and the last operation it
includes. A checkpoint that cannot be loaded costs a replay of the whole log,
and the rebuild reports it.

`App.Projector` in host hands out `projector.Terms`, `projector.Memory` and
`projector.Voice`, which answer reads from the projection and record every
write. Code that only reads takes a view (`projector.TermsView`, `MemoryView`,
`VoiceView`) whose writes are refused. `make check-projection-writes`
type-checks the Apache modules and fails on a store write, or a store handed to
an interface that can write it, anywhere outside the projector,
`history.Store.Put` and the workspace home's `workhome.Store.Apply` and
`Replace` among them. A write method reached through a type that embeds the
store counts as a direct call. The guard also reads the store packages: an
exported method that writes the database must be in its list of writes or in
its list of writes the log does not project (a search-index rebuild, the
workspace's project registry). The few functions that open a store a person
named on the command line are listed with the reason.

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
| a convergence pass of edits: 400 `content.edit` operations, 75 200 hash-only transitions, a document at a time | 22.2 MB carried by the operations and their blobs; 2.0 s (0.027 ms a transition), under a machine load average of about 18 |
| the same pass recorded in one `RecordEdits` call, over a history holding the first | 1.8 s |
| after both passes | `workspace.db` 17.7 MB, the context store 85.8 MB (150 400 `block_history` rows) |
| rebuild of the 800 edits | 2.2 s |
| checkpoint after both passes / rebuild from it | 4.3 s, a 0.2 MB file and 6 parts / 4.1 s |
| a gated pass's drafts kept in the workspace home: 400 writes, 75 200 drafts with their runs, basis and stamp | 62.5 MB carried; 15 to 26 s (0.20 to 0.35 ms a draft), one blob insert per draft, under a load average of 6 to 9 |
| every draft made again / the same drafts again, as a steady pass | 18 to 23 s / 1.3 s, nothing recorded |
| after the two passes that write | `workspace.db` 82.2 MB, the context store 126 MB |
| reading every kept edition / rebuild of the 800 writes / releasing every edition | 0.5 s / 8.2 to 8.6 s / 3.5 to 3.6 s |

The projector adds about a millisecond to a single write. The tail under 16
writers belongs to the content memory's row-by-row FTS5 maintenance described
below, which the direct writes show just the same.

## Edits and the block history {#edits-and-the-block-history}

The operation format and the `block_history` columns are under
[the projector](#the-projector). This section covers who records an edit and
how the history is read.

`core/change` defines the hook an applier of change sets calls once the homes
committed (`change.Recorder`), and `host.App.EditRecorder` is the project's
recorder: it records every document of a change set through one
`Projector.RecordEdits` call. Every flow the host runs records each document it
writes through the same recorder, as one `content.edit` with the actor
`tool:<flow>`. Its transitions carry each translation's basis, the kind of
operation the run's change to the edition comes to (as `change.Diff` would send
it), the tool that made it (the tool's stamp, or the run's only tool, leaving
out the counter a convergence pass adds), and, as the row's producer, the stamp
the producing tool left (provider, model and governing context fingerprint).
The basis is the source the run read before it ran, so a source edited while
the run worked reads as drift. A run that reproduces a person's or an agent's
wording records nothing over their write. `kapi pull` records a venue's
translation with a basis only where the venue's record states it was made from
the source the checkout holds (`host.WithStatedBases`); any other pulled
translation is recorded with none. Kapi Desktop, `kapi apply`, ksed, the MCP
edit tools and the browser engine edit content through the change service, so
their edits reach the same recorder under their own origins.

`history.Store.Wrote` answers who wrote the content an edition holds: the
change that left the edition at that revision, a recorded write before an
observed one. `LastWrite` and `Latest` read the most recent change to one
edition or to every edition of a document in one pass, and `Edition` and
`Document` read the changes back, most recent first. A read of the change
service that shows at most a page of blocks calls `LastWrite` for each edition
it shows; a longer read calls `Latest` once. Either way a read calls `Wrote`
only for an edition whose most recent change did not leave the revision it
holds, which happens after a branch switch.

An edit made outside kapi records nothing when it happens. The change service
shows each block it reads to its observer (`change.Observer`), and the host's
(`host/changes_observe.go`) compares every edition with the changes the history
records for it. An edition whose revision no recorded change left is recorded
as one hash-only `content.edit` for the document, with the actor `external` and
the origin `observed`, starting from the revision the history last recorded. A
revision an earlier change left is explained, so a checkout of another branch
records nothing. The read checks the history when it ends
(`history.Store.Reached`), so a writer in another process that recorded its own
change while the read ran explains it. An edition the history has never
recorded is left alone. A flow's read of the document it has just committed is
left unobserved (`change.Unobserved`), and so is every read of a run that
prints its change set instead of writing it.

A project that declares redaction keeps no withheld value in a record: the
recorder redacts the runs it keeps and the note with the project's rules, the
originals going to the project vault, and leaves the change set out. A policy
that detects entities needs a read's entity annotations, which a record's runs
do not carry, so under one a record keeps revisions and hashes only, and the
workspace home keeps no edition at all: a change to a translation with no file
is refused, and a gated run leaves its held-back drafts in the producer's
cache.

When two logs that recorded one edit under different ids merge, the log keeps
the older id, and its rows take the place of the ones the newer id projected
(`block_history_op`). The identity evidence on every transition is what lets
history re-attach after a reorder: reconciliation against the history's priors
(`history.Store.Priors`, `reconcile.Blocks`) finds a recorded block among
siblings whose positions moved.

The block history is part of the workspace log, so a checkout reads another
machine's history with `kapi context sync`. Until it pulls, a translation whose
source was edited before the clone's first pass is not graded stale there.
`kapi up` and `kapi status` say so in one line (`host.HistoryNotPulledNote`)
when the project names a backend, translations exist on disk and the history
records nothing.

## The workspace home {#the-workspace-home}

The operation fields and the three head tables are under
[the projector](#the-projector). This section covers the behaviour.

Each write to an edition with no file is one `content.edit` that carries the
result: the runs, status and origin of each block's edition it leaves, the
basis it was made from, the block's identity signals, and the stamp its
producer serves a draft again by. The operation names its subject, the
document's key and the edition, and the writer appends it with
`workspace.Backend.RecordIf`. The projector's lock is per process, so this
check is what makes two processes writing one edition (Kapi Desktop and an
agent's MCP server) take turns. The head a writer expects is read from the log
(`SubjectHead`), never from a projection, because a position is local to one
log. A head that moves after a change set settled, and before its commit,
refuses the change set `doc_changed` with nothing landed.

A write advances the head when it was staged on the head it finds there;
otherwise it is **divergent** and changes nothing. Two machines that wrote one
edition from one head therefore reach the same head after their logs merge,
whichever log received which write first. A pull then **rebases**
(`Projector.RebaseWorkspace`): a divergent write each of whose blocks still
holds the revision it started from is applied onto the head as a new
`content.edit` naming it as its cause, addressed so that two machines rebasing
one write onto one head make one operation. A divergent write that changed a
block the head has moved since is a **conflict**, which `kapi status` names and
Kapi Desktop shows with both wordings. A person's or an agent's write that
advances the head settles the conflict for every block it writes. Keeping the
wording the head holds is such a write too: a `set_content` that leaves a
contested block as it stands is recorded (`change.ContestedSession`). A
delivery's release of the whole edition settles every conflict on it.

The file home reaches the workspace home through a keeper
(`filehome.Keeper`): under `on-converge` a translation whose file does not
exist is stored in the workspace home, so a change set never delivers a file
the ship gate withholds; under `manual` it is written to its file, unless the
workspace still keeps a draft of it. Once the edition's file exists, the file
is its home, and a gated run keeps no draft of a translation whose file exists.

Every delivery (`kapi merge`, or `kapi up` for a locale that cleared its gate)
writes the file from what the workspace keeps, with the basis each draft was
made from, then releases what it read there with a `content.edit` that removes
each block. The release expects the head the delivery read, so an edit that
lands in between is delivered by reading again. A run that delivers a locale
first replaces the drafts the workspace kept from an earlier run with its own.

A translation's file can also appear by another path: a person writes it,
`kapi pull` or a checkout brings it, or a recipe switched to `manual` has its
pass write it. The end of every run **settles** such an edition: the workspace
releases each block the file already holds and each draft a tool made, and
keeps the wording a person or an agent wrote that the file does not hold.
`kapi status` lists that wording as a conflict, and `kapi merge` writes it into
the file. A person deciding it in Kapi Desktop writes the chosen wording into
the file, and the workspace then releases its copy (`host.ReleaseKeptWording`).

Whole documents (a native document opened for editing that has no file of its
own, such as a source a `.kpz` carries) fold by the same rule into
`document_head`. A change reads the document at its head through its format,
applies the operations, writes it through the same format, and commits by a
conditional record of the new bytes (`workhome.Documents`).

Deleting the checkout's `work/` loses no kept draft: the next `kapi up` writes
the overlays a producer serves them from back into the block store from the
stamps the workspace home keeps, and the pass calls no provider for them. A
draft a person or an agent edited since is restored from the latest draft a
producer wrote for it, which the log keeps. Deleting the redaction vault loses
the withheld values, in kept drafts too.

## Sharing through a remote {#sharing-through-a-remote}

A recipe's `context.backend` names where a project's context is shared:
`local`, the default, keeps it in this machine's workspace, and a hosted venue
the recipe connects to keeps it otherwise. The block takes no other key, and
`project.ContextBackend.Validate` refuses any other kind with the values it
takes. `kapi context sync` pulls, settles a merge when
`--merged` names one, and pushes (`host.App.SyncProjectContext`);
`kapi context sync --status` reports the backend and the last known distance
without contacting it. Every shared backend is a `workspace.Remote` holding the
same layout:

| Path | Holds |
| --- | --- |
| `log/<writer>/<first-op-id>.jsonl` | the operations one workspace pushed, one JSON object a line, in id order |
| `blobs/<sha256>` | the payloads those operations name |
| `checkpoints/<op-id>.kpz` | the projections as of one operation (`kpz.KindCheckpoint`) |

A remote that governs what it holds (`RemoteDescriptor.Governed`, a hosted
venue) also lists `judged/<writer>/<op-id>.json`
(`workspace.RemoteJudgedDir`): judgement objects, each naming the governed
operations the venue admitted. No other remote holds them and no push writes
them. A pull reads the ones it has not read (`workspace_sync_judgements`) and
records the operations they mark (`workspace_sync_admitted`). A governed
operation of a fetched segment that no marker names is kept as a suggestion:
the pull records, beside the segment, a verdict naming it
(`<segment>#unadmitted` in `workspace_sync_segments`), notes the verdict as
one the remote holds so no push sends it, and gives it an id just after the
newest operation it names. The projector says which kinds are governed
(`workspace.JudgedKinds`); a pull from a governing remote through an applier
that cannot say is refused. A venue older than the markers refuses the
directory; its remote answers `workspace.ErrNoJudgements`, and the pull applies
the venue's verdicts and no markers.

`<writer>` is an id each workspace mints once (`Workspace.WriterID`), so a
machine only adds files under its own name and no lock is taken. A remote owes
three things, stated by `workspacetest.RunRemoteConformance`: list a directory,
read an object, and create an object that is not there (a second create of the
same bytes is nothing; of other bytes, `ErrObjectExists`).

| Adapter | Create-only write | Access |
| --- | --- | --- |
| `host/venue/contextremote` | the venue's context object routes, which create an object once and refuse other bytes under a name the venue holds | the sign-in `kapi auth login` keeps, or a token in CI |
| `FileRemote` | a temporary file linked into place; tests use it, and the browser engine's folder remote keeps its layout | the filesystem's |
| `MemoryRemote` | a map, packed into a transfer file | none |
| the browser engine's folder remote (`kapiSyncContext`) | the `FileRemote` layout in a folder the page holds, each file written under a dot-name and moved into place | the folder the person granted the page |

`workspace.Sync` moves one project's operations. A **pull** lists `log/`, reads
the segments this workspace has not seen, merges their operations into the log
by id (`workspace.Merge`) and hands them to the projector: a catch-up when every
merged operation sorts after the ones applied, a rebuild in id order when one
sorts before. A **push** writes the operations the remote is not known to hold
as new segments, with the blobs they name, and a checkpoint once the remote has
gained `CheckpointEvery` operations since its last. An operation names its
blobs in its payload's top-level `blob` field and `blobs` list
(`workspace.BlobRefs`). A first pull into a log that holds nothing of the
project starts from the newest checkpoint whose segment list covers every
operation up to it, and still merges every segment. The kinds
`projector.LocalKinds` lists never leave the machine: `project.register`,
`project.forget` and checkpoints. A rule a person widened to the whole
workspace is a `rules.write` operation recorded under the project where it was
set, synced with it.

What the workspace records about a remote is kept in `workspace.db`, keyed by
the project and the remote: the operation ids the remote holds, the segments
read and whether they are merged, and the last contact. The sync line every
context answer and `kapi status` carry (`N to push, M to pull`) is counted from
it without reaching the remote. The push count splits the context operations
(`context.*` kinds) from the store writes beside them, and a remote never
contacted reports no pull count. A remote that cannot be reached is
`ErrRemoteUnreachable`, and the CLI exits with status 5.

A **transfer file** is the same layout in one `.kpz` (`kpz.KindContext`):
`kapi store export` pushes the project into a `MemoryRemote` and packs it, and
`kapi store import <file>.kpz` unpacks one and pulls from it.

## Joining across the two files {#joining-across-the-two-files}

`projectdb.DB.Join` runs a function on one connection with both files visible:
the projection as `main` and the context store attached as `context`
(`projectdb.ContextSchema`).

```sql
SELECT DISTINCT bt.block_hash
FROM block_texts bt
JOIN context.tb_terms t ON instr(bt.text_lower, t.text_lower) > 0
WHERE t.concept_id = ?
```

The connection carries `PRAGMA query_only=ON` for the length of the call and
detaches on the way out, so the pooled connection goes back as it came. A join
reads. A write spanning both pools is two transactions, which is why the
decision ledger and the content memory sit in the same pool: the pairing that
must be atomic is a decision and the wording the content memory learns from it.

## The three settings every pool is opened with {#the-three-settings-every-pool-is-opened-with}

`storage.ProjectOptions()` is `ImmediateTx`, `SerializeWrites` and
`CrossProcessWrites` together:

- **`BEGIN IMMEDIATE`** on every transaction. A deferred transaction that reads
  before it writes must upgrade its lock, and SQLite rejects a contended upgrade
  immediately, without consulting `busy_timeout`. Taking the write lock up front
  puts the wait somewhere the busy handler applies.
- **An in-process FIFO permit** (`core/storage.writeGate`) every write holds for
  its whole life. SQLite's busy backoff has no memory of who has waited longest:
  measured at dogfood scale, a drip of small unit-state writes completed 32 of
  2650 attempts against a saturating content-memory writer. The permit prevents this writer starvation.
- **A cross-process advisory lock** on `<database>.lock`, a separate file beside
  the database, taken inside the permit and released by the same `Commit` or
  `Rollback`. It is `flock` on Unix and `LockFileEx` on Windows, and a no-op on
  a build with neither. The separate file avoids interference with SQLite's locks on the database.

`core/storage/write.go` applies both: `ExecContext`, `Exec`, `BeginTx` and
`Begin` shadow the promoted `*sql.DB` methods and take the gate and then the
lock. Reads stay promoted and are never gated: under WAL a reader neither blocks
a writer nor waits for one.

Permits and locks are per file. A long block-store transaction locks only the
projection, allowing review decisions to be written concurrently to the context
store.

Two consequences at the call site:

- A block-store session from `Blocks()` is one transaction over a whole
  purge-and-refill, so it holds the projection's permit from `Begin` to
  `Commit`. A write to the same pool issued from the goroutine holding one is a
  deadlock, reported rather than hung: `storage.ErrWriteGateReentrant`.
- A second kapi process on the same project waits on the cross-process lock
  rather than in SQLite's backoff, for both pools. It tries the lock again
  after a pause that starts at 1 ms and doubles up to 50 ms, and stops waiting
  as soon as its context is done.

## What the contention harness measured {#what-the-contention-harness-measured}

`scripts/contention-harness -mode=workspace` runs the shape the split creates:
16 agent-shaped writer processes, each in a checkout of its own, writing small
transactions into one shared context store; one desktop-shaped reader polling it
for change; and one CLI-shaped run holding a purge-and-refill transaction over
its own projection. Eighteen operating-system processes, because an in-process
permit can only order writers that share a handle.

Bar: zero failed writes across every stream, and p99 under 50 ms for the small
writes an observation and a decision make.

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

The measured projection transactions took 75–93 ms, while agent decision writes
met the p99 target. Content-memory promotion and projection writes are reported
separately from the latency gate for small context writes.

**Content-memory writes have additional indexing costs.**
`memory.Add` maintains the FTS5 tables row by row, and it grows with the corpus:
on this store, with a single writer and nobody else on the file, it costs 32 ms
at the median and 47 ms at the 99th percentile. The sixteen-process run above
measures 33 ms and 89 ms, so contention adds about a millisecond to the median.
Holding that write to a 50 ms bar would measure FTS5 rather than the workspace.
A converge worker with entries in hand should use `BulkAddWithStream`, which is
one transaction for the batch; at the decision rate (`-memory-every=1`) the
store saturates and the tail goes with it.

**Cross-process locking reduces tail latency.** With
the in-process permit alone, sixteen agents recorded zero failed writes but a
66 ms p99 and a 778 ms maximum on a write whose median was 0.45 ms. The tail was
`busy_timeout` rather than the work: a writer that loses the race sleeps a fixed
step of the backoff ladder (1, 2, 5, 10, 15 and 20 ms, then 25 ms three times, 50 ms twice and 100 ms) and
wakes to try again, so a lock that freed a millisecond later stays untaken for
the rest of the step. Waiting on the cross-process lock instead took that p99
to 21 ms and the maximum to 57 ms on the same configuration.

## Reading from a write-restricted sandbox {#reading-from-a-write-restricted-sandbox}

A check may run where it can read the workspace and not write it: a restricted
sandbox, a read-only mount, a workspace owned by another account. Under WAL that
is a write, because SQLite creates the write-ahead log's shared-memory index
beside the database on the first connection.

`storage.OpenReadOnly` answers it in two steps. It first opens the database
where it is, with the journal-mode switch skipped and every connection carrying
`PRAGMA query_only=ON`. If SQLite still cannot open it, the database and its log
are copied to a writable temporary directory and the copy is opened, and the
copy is deleted when the handle closes. The workspace then reports itself
read-only, serves reads, and rejects a write with `workspace.ErrReadOnly`,
so no write is lost where the caller cannot see it.

## A synchronized folder is refused {#a-synchronized-folder-is-refused}

`workspace.CloudSyncedDir` matches a workspace root a path segment at a time,
case-insensitively, against the folder names iCloud Drive, Dropbox, OneDrive and
Google Drive use. A prefix match has to end at a space, a hyphen or an
underscore, so `OneDrive - Contoso` matches and `OneDriveProjects` does not. The
message names the folder, the product and the way out, which is to set
`KAPI_DATA_DIR` to a directory outside it.

SQLite keeps a database, a write-ahead log and a shared-memory index consistent
with each other through byte-range locks the operating system enforces. A sync
client copies each of the three whenever it detects a change, takes no lock,
and replaces a file under an open handle when a second machine writes. The
result is a database whose log describes a state the main file is not in,
reported as corruption long after the copy. The cost of the rule is a false
positive on a directory that merely carries one of those names.

## Adoption out of the embedded layout {#adoption-out-of-the-embedded-layout}

`projectdb.Open` checks whether the context store holds any user table at all
before it binds the subsystems, because binding creates those tables. A workspace
supplied with an empty context store and a projection that still carries context
tables is adopted.

Every context row moves, because nothing reproduces one: the terms, the content
memory, the voice profiles and every record in the decision ledger are read out
of the old store and recorded in the new one. The old store's own migration runs
first, so a project that predates the ledger has its rows carried into one before
they are read.

What is dropped afterwards is computed rather than listed. An empty projection is
built in memory, its tables are what a projection is entitled to hold, and every
other table in the file belonged to a subsystem that has moved out. Virtual
tables are dropped first, since they take their shadow tables with them. The
whole pass is best-effort: a project that cannot be adopted keeps both copies and
works from the context store, which `kapi store import` fills from the
checkout's own files.

## Locales, presence and drift {#locales-presence-and-drift}

Every subsystem keys its rows by the canonical BCP-47 locale beside the text:
the content memory's variants, the terms store's terms, the block cache's
`targets/<locale>` overlays and its `block_texts` rows. The stores apply
`locale.Normalize` on every write, read and list, so a producer writing
`targets/nb_NO` and a reader asking for `targets/nb-NO` address one overlay.
Rows a store wrote before it normalized locales are keyed by whatever spelling
the recipe used then; `projectdb.NonCanonicalLocales` reports them across both
pools with the pool each row is in, and `kapi status` and `kapi up` print the
report once with the remedy for that pool. The projection is derived, so
deleting the database and running `kapi up` derives every row again. The
context store is a projection of the log, and the stores normalize as they
write, so `kapi store rebuild` writes its rows again under the canonical
spelling.

An empty subsystem inside an existing database behaves exactly as an absent
store does: the terminology gate enforces nothing on a project whose terms
tables are empty, `kapi up --plan` never creates state, and `kapi pack`
carries only non-empty parts. `projectdb.DB.DetectStoreDrift` reads "store
missing" as *the block cache holds no blocks*.

## The browser build {#the-browser-build}

`core/storage` has a driver for every build, and the browser's
(`core/storage/driver_js.go`) runs the SQL on the official SQLite WebAssembly
build, reached through a bridge the page installs before the engine starts. The
workspace, its operation log, the projector, the content memory, the terms
store, the voice store, the decision ledger, the context graph and the block
cache are the native code there, a lab's writes are operations in the log, and
the projector is their one writer. The workspace sits under the engine's data
root, `/.kapi-data`.

The driver declares what it gives a store in a profile
(`storage.DriverProfile`): one connection per file, no WAL and no lock another
process honours. The engine runs in a dedicated Worker, where the databases and
the engine's files are in the origin private file system (SQLite's
`opfs-sahpool` VFS) and survive a reload. One tab holds them; a page that
cannot (another tab holds them, or the browser lacks the API) keeps them in
memory, and the profile reports durability accordingly. A tab takes the
workspace over by stealing the Web Lock that names its owner; the owner's
Worker learns of it when its lock request is rejected, and its page carries on
in memory. The browser copy is a cache of the log, so a page exports the
workspace as a `.kpz` and imports it back, stores a terms store outside every
project as a terms bundle, and syncs a project's context through a folder it
was given.

A database file belongs to its driver, so code calls `storage.Exists`,
`storage.Remove`, `storage.Rename` and `storage.List` for one, never the file
system. A SQLite file the page's file system holds is read into memory the
first time a store opens its path. FTS5 word search uses `unicode61` there, the
module having no ICU tokenizer. `make test-stores-oneconn` runs the store suites
natively with every pool held to one connection and WAL off, and
`make test-wasm-stores` runs them under `GOOS=js` over the browser driver. The
[WASM Engine ABI](../surfaces/wasm-engine-abi.md) note has the mechanics.

## Where the workspace is stored {#where-the-workspace-is-stored}

The data root is `host.DataDir()`, resolved in order:

```text
$KAPI_DATA_DIR            the whole path, used as given
$XDG_DATA_HOME/kapi       on every platform, when the variable is set
macOS                     ~/Library/Application Support/kapi
Linux and the rest        ~/.local/share/kapi
Windows                   %LocalAppData%\kapi
```

Inside a `go test` binary, unless `$KAPI_DATA_DIR` names a root outright, the
answer is a directory of that process's own under the system temporary
directory. The first resolution in a test binary removes the roots of test
binaries that are no longer running. A root is named by its process id, and on
macOS, where ids wrap at 99999, a root last written before the process now
holding its id started is removed as well. A package whose `TestMain` runs
through `devenvtest.Main(m, host.RemoveTestDataDir)` removes its own root when
its tests finish. A released binary is not a test binary, which is why every
in-repo surface that launches one sets `$KAPI_DATA_DIR` as part of the
isolation contract.

## Related {#related}

- [The context store and graph](/contribute/architecture/context/context-store-and-graph):
  the decision this note implements.
- [Block state and the decision record](/contribute/architecture/context/block-state-and-decisions):
  the ledger in the context pool.
- [Note: Context graph](context-graph.md): the graph copy in `workspace.db`.

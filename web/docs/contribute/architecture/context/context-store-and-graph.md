---
id: context-store-and-graph
sidebar_position: 3
title: "The context store and graph"
description: "Architecture decision: the context graph (blocks, collections, points, governance bindings, terms, decisions, memory entries, prior versions and operations, with their relations) is the logical model. It is stored in typed stores: a projection per checkout, a context store per project in a workspace outside every checkout, and an operation log of which every authored store is a projection. A generic graph copy in the workspace serves traversals."
keywords: [context graph, workspace, context store, store.db, graph_nodes, graph_edges, operation log, projector, project registry, projection, backend, neokapi, architecture decision]
---

import { PipelineDiagram, RelationGraphDiagram } from "@neokapi/docs-shared";

# The context store and graph

## Summary {#summary}

neokapi is the context graph for content. The **logical model** is a graph of
things and their relations:

- a block belongs to a collection and can appear at several points;
- a governance binding applies at a point;
- a block uses a term;
- a decision approves a block's translation;
- a memory entry recycles into a block;
- a prior version is a block's earlier approved translation;
- an operation records each change to any of them.

The graph is stored in **typed stores**. Each subsystem owns its store:

- the **projection**, in the checkout's state directory (`work/store.db`): the
  block cache, the overlays a flow wrote and the extraction stamps. All of it
  is derived from the working tree.
- the **context store**, one database per project in a **workspace** outside
  every checkout: the terms, the voice profiles, the content memory, the
  decision ledger, the document adoptions, the block history, the workspace
  home and the project's settings. All of it is authored.
- the **workspace database**, beside them: the project registry, the
  **operation log** and a generic **graph copy** (`graph_nodes`,
  `graph_edges`) that serves traversals across stores and projects.

Every authored store is a projection of the operation log. `core/projector` is
its only writer. `kapi store rebuild` replays the log into the same rows.

## Context {#context}

Context is relational. Retrieval ([Context retrieval](retrieval.md)),
governance ([Coordinates and governance](coordinates-and-governance.md)) and
the freshness gate ([Freshness and the composite ref](freshness.md)) all
traverse relations between stores. None of them reads one store alone. A
typical query is: *which blocks use this term, in which collection, at which
point, and which of them are approved?*

The data has two lifetimes. Parsed blocks belong to one working tree and can
be rebuilt from it. Authored context must survive the deletion of a checkout
and stay consistent across clones and worktrees. Separate databases give the
two lifetimes independent storage and independent write locks.

## Decision {#decision}

### The logical model {#the-context-graph-is-the-logical-model}

<RelationGraphDiagram
  nodes={[
    { id: "operation", label: "operation", sub: "operation log", col: 0, row: 1.5 },
    { id: "decision", label: "decision", sub: "decision ledger", col: 1, row: 0, accent: true },
    { id: "prior", label: "prior version", sub: "content memory", col: 1, row: 1 },
    { id: "memory", label: "memory entry", sub: "content memory", col: 1, row: 2 },
    { id: "term", label: "term", sub: "terms store", col: 1, row: 3, accent: true },
    { id: "block", label: "block", sub: "block cache", col: 2, row: 1.5, accent: true },
    { id: "collection", label: "collection", sub: "project manifest", col: 3, row: 0.5, accent: true },
    { id: "binding", label: "governance binding", sub: "project manifest: voice, terms", col: 3, row: 2.5 },
    { id: "point", label: "point", sub: "resolved from `kapi.yaml`", col: 4, row: 1.5, accent: true },
  ]}
  edges={[
    { from: "operation", to: "decision", label: "records", dashed: true },
    { from: "operation", to: "memory", dashed: true },
    { from: "operation", to: "term", dashed: true },
    { from: "decision", to: "block", label: "approves" },
    { from: "prior", to: "block", label: "earlier translation", dashed: true },
    { from: "memory", to: "block", label: "recycles into", dashed: true },
    { from: "block", to: "term", label: "uses" },
    { from: "block", to: "collection", label: "in" },
    { from: "block", to: "point", label: "placed at", dashed: true },
    { from: "collection", to: "point", label: "is at" },
    { from: "binding", to: "point", label: "binds at", dashed: true },
  ]}
  legend={{ accent: "a node in the graph copy", dashed: "a relation that is not in the graph copy" }}
  caption="The context graph. Each thing is stored in a typed store. The generic graph copy contains the accented nodes and the solid relations."
/>

| Thing | Stored in | Owning AD | In the graph copy as |
| --- | --- | --- | --- |
| block | block cache (projection) | [The content model](../foundations/content-model.md), [Identity](../foundations/identity.md) | `block` node, keyed by content key |
| collection | project manifest | [The project model](project-model.md) | `collection` node |
| point | resolved from the project manifest's axes | [Coordinates and governance](coordinates-and-governance.md) | `coordinate` node (the profile and channel pair) |
| governance binding | project manifest: voice profile, terms, windows | [Coordinates and governance](coordinates-and-governance.md) | the window on a collection's `governed_by` edge |
| term | terms store | [Terms](terms.md) | `concept` node, `uses_term` edge |
| decision | decision ledger | [Block state and the decision record](block-state-and-decisions.md) | `unit_state` node, `blesses` edge |
| memory entry | content memory | [Content memory](content-memory.md) | none |
| prior version | the project's record with the content memory; on a server, the memory's version chain | [Content memory](content-memory.md) | none |
| operation | operation log | [Context operations](context-operations.md) | none |

The graph copy connects a block to a collection and the collection to a
coordinate. A traversal can therefore report the collection's point. A
selector can place the block at additional or different points. Drafting
and review resolve those placements from `kapi.yaml` and the block itself
([Coordinates and governance](coordinates-and-governance.md#resolution-layers-down-to-the-block)).

Each typed store has the schema its subsystem needs: the content memory's
match indexes, the terms store's concept model, and the ledger's
content-addressed entries. Together, those stores implement the graph model.
Every surface that returns information about context
([Context retrieval](retrieval.md)) expresses its result in the graph's terms:
things, relations, and the points where they are.

Span facts (a quotation's language, a legal passage, a product name) are
overlays on a block's runs ([the content model](../foundations/content-model.md)).
They are properties of the words. They are never nodes of the graph, and a
span never has a point of its own.

### Two pools and a workspace {#two-pools-and-a-workspace}

The **projection** stays with the checkout because a long extraction rewrites
large parts of it. A second checkout of the same project keeps its own
projection. Deleting it costs a re-extraction and nothing else.

The **context store** belongs to the project in the user account's default
workspace. Two checkouts with the same `kapi.yaml` `id` share terms, content
memory and decisions. Each checkout keeps its own view of the decision
ledger. This lets you review a translation on one branch without assuming
that another branch has the same source text.

The project manifest's `name` serves as the project key when there is no `id`. Two
unrelated projects with the same name would then share a store. Give each
a distinct `id`, as `kapi init` does. When both fields are absent, the host
uses the normalized checkout path, so the context stays specific to that
checkout. The project's key in this workspace is independent of where you
[share it](#sharing-through-a-backend-and-a-remote).

A database per project has these effects:

- each subsystem's schema needs no project columns;
- write contention and corruption stay inside one project;
- export, copy and deletion are file-level operations.

Data that spans projects is in `workspace.db`: the registry, the operation log
and the graph copy, whose node ids include the project.

One package opens both pools and gives each subsystem its handle. A caller
therefore requests a capability, without a file path. A query that spans both
files is one read-only query
([the join](../../implementation/context/workspace-storage.md#joining-across-the-two-files)).
The block cache indexes each block by its document, by the unit key of its
decision, and by its source revisions. With these indexes, the map grades a
project's decisions in one such query. A write that spans both files is two
transactions. For this reason the decision ledger and the content memory,
whose pairing must be atomic, share a pool.

`projectdb.Open` without a workspace option keeps every table in the
checkout's `work/store.db`. This is the **embedded layout**. The host supplies
the workspace location from `host.DataDir()`. The framework has no default, so
a framework test cannot reach a real workspace.

The file layout, the table list and the adoption out of the embedded layout
are in [Note: Workspace storage](../../implementation/context/workspace-storage.md).

### Stores as projections of the log {#the-stores-are-projections-of-the-log}

<PipelineDiagram
  channelLabel=""
  stages={[
    { label: "write", sub: "terms, memory, voice, rules, decision, edit", role: "io" },
    { label: "operation log", sub: "workspace.db", role: "annotate" },
    { label: "projector", sub: "core/projector", role: "tool" },
    { label: "typed stores", sub: "context store", role: "translate" },
    { label: "graph copy", sub: "on each run", role: "qa" },
  ]}
  caption="Every authored write is first an operation. The projector applies operations to the typed stores in log order. The graph copy is built from the stores and the block cache."
/>

A write to the terms, the content memory, the voice profiles, the widened
rules, the decision ledger or the project's settings records an operation
that contains the rows it writes (`terms.write`, `memory.write`,
`voice.write`, `rules.write`, `decision.record`, `settings.write`). The write
then applies every operation the store has not yet applied and moves the
store's cursor. The next write applies any write made by another process or
merged in from another machine. A document adoption is a `document.adopt`
operation, and an applied edit is a `content.edit` operation.

`Projector.Rebuild`, behind `kapi store rebuild`, empties the projection
tables. It then replays the project's operations in id order, from the newest
valid checkpoint. A checkpoint becomes invalid when a merge adds an operation
that sorts before the checkpoint's last operation. A rebuild skips retired
operation kinds and reports how many it skipped.

Callers borrow read views from the projector. The project owns the stores
for the lifetime of those views. A caller that authors context needs the
projector's writer so that replay can reproduce its change. Rebuilding a
search index needs write access too, but changes no authored data and
creates no operation.

A server keeps its terms store as a projection of its projects' logs. A
write is recorded as the same operation and is appended only through
admission. The rows are the result of folding the operations that the server
evaluated and admitted. A row that no admitted operation produced is dropped and
is never recorded on the server's account. The server records its voice profile
writes the same way and resolves governance by folding the log
([Context operations](context-operations.md#surfaces)). Under its own writer
name, the server writes only the closed set of system writes. No push may write
under that name ([Context operations](context-operations.md#system-writes)).

The operation format, checkpoints, the voice and forget semantics and the
measured costs are in
[Note: Workspace storage](../../implementation/context/workspace-storage.md#the-projector).

### Edits as content.edit operations {#edits-are-recorded-as-content-edit}

Text is stored in its home: the file in a checkout. The log records what
happened to it. An applied edit is one `content.edit` operation per document.
The projector writes it into the **block history** (`core/history`). For each
edition, the history stores:

- the revisions before and after;
- the basis that a derived edition was made from;
- the block's identity signals;
- the kinds of operation and the tool;
- the actor (person, agent, tool or `external`) and the surface.

Every flow records the documents it writes through `host.App.EditRecorder`,
with the actor `tool:<flow>` and the producer's stamp
([the change contract](../engine/the-change-contract.md#flows)). The block
history therefore stores the loop's basis. Coverage, the review context and
the staleness gate ([Freshness and the composite ref](freshness.md)) read it
there.

Records are keyed by revisions. A revision is valid on every branch where the
content matches, so a branch switch moves no record. When an edit was made
outside kapi, the next read through the change service or the next `kapi up`
detects it. kapi records it as one `content.edit` with the actor `external` and
without the wording. The record has the hash of the source that is beside a
translation then. A translation that has no change on record is no edit. A run
keeps the hashes of the two as a **first record** in the checkout's projection
([Block state and decisions](block-state-and-decisions.md#the-ledger-holds-decisions-addressed-by-content)),
so a project with thousands of finished translations adds nothing to the log. An
operation is addressed by its content. One edit recorded twice, by a retry or
by two machines, is therefore one operation.

A person's or an agent's edit keeps the runs around each change. A tool's edit
keeps only revisions and hashes, because the file contains the text. Under
declared redaction ([Redaction and clearance](redaction.md)), a record keeps
no withheld value.

A fresh clone has the translations but none of their history until it pulls
from the project's backend. `kapi up` and `kapi status` report this. The
recording rules, the observer and the addressing are in
[Note: Workspace storage](../../implementation/context/workspace-storage.md#edits-and-the-block-history).

### The workspace home {#the-workspace-home}

Under `defaults.materialize: on-converge`, a locale's files are written only
when the locale passes its ship gate. Until then, its drafts and the edits
that people and agents make to them are stored in the **workspace home**
(`core/workhome`). These are `content.edit` operations that contain the
result. The projector folds them into per-edition heads. A writer appends with
a conditional record (`workspace.Backend.RecordIf`) against the subject's
head, so two processes that write one edition take turns. When writes from two
machines diverge from one head, a pull rebases them if their blocks do not
overlap. If the blocks overlap, the pull reports a conflict
([Kapi Desktop](../surfaces/kapi-desktop.md)).

A delivery (`kapi merge`, or `kapi up` for a locale that passed its gate)
writes the files from the workspace home and releases what it read. The
workspace home also stores whole documents that have no file of their own,
such as a source inside a `.kpz`.

A withheld locale can have a file already, which lacks the newest translations.
The place of a translation is therefore determined for each block:

- The file, when it has a current translation of the block. A translation
  without any record counts as current.
- The workspace home, when it has a translation of the block and the file has
  none, or one that is outdated or was rejected. A tool's draft takes the place
  of an outdated translation that a person or an agent wrote only when a person
  asked for that draft.

Each block has one place at a time. Every reader joins the two places, so
coverage, the checks, review, `kapi inspect` and Kapi Desktop have the same
translation of a block. For an outdated translation, review shows the new one,
with the one in the file as the earlier version. A change is written to the
place of the block. A delivery writes the file before it releases anything. If
a run stops between the two, both places have the block, the file is its place,
and the next run releases the other copy.

Folding, rebasing, settling and delivery are in
[Note: Workspace storage](../../implementation/context/workspace-storage.md#the-workspace-home).

### Sharing through a backend and a remote {#sharing-through-a-backend-and-a-remote}

`core/workspace.Backend` stores a workspace's authoritative copy. One adapter
ships: `workspace.LocalBackend`, the directory of SQLite files.
`workspacetest.RunConformance` defines the behaviour every adapter must
implement.

A local project keeps context in this machine's workspace. For a connected
project, the host takes the server backend from `server.url`. The
[project model](project-model.md#converging-somewhere-else) covers the
rule.

A shared backend is a `workspace.Remote` with one layout: append-only
operation segments under each writer's own name, the blobs they reference,
and checkpoints. A workspace writes each project under a writer id of its own
on each remote (`Workspace.WriterID`). A remote must support three operations (list, read,
create-only write), so no lock is needed. A remote can also list only the names created since a position it
returned earlier. Such a listing can repeat a name and never omits a new one,
so a pull with nothing new stays small as the log grows. `kapi context sync`
pulls, merges by operation id and pushes. For a project on a server,
`kapi pull`, `kapi push` and `kapi up` do the same beside the content
([Push and pull](../server/push-and-pull.md#shared-context)). A transfer file
(`kapi store export`, `kapi store import`) uses the same layout in one `.kpz`.

A push leaves out a **received** operation (`workspace.Op.Received`): one that
records what the project's server sent, such as a decision read from its
ledger or a translation a pull wrote. The flag is set when the operation is
recorded and stays with it in the log that recorded it. A segment never
contains it, and the operation replays into the stores like any other.

The authority to approve a change depends on the source of those objects.
The policy of a governing server determines which writes it admits. When you
import a transfer file, the receiving workspace evaluates the operations by
their recorded actors under its own policy. It must replay those operations
because installing the sender's projection would bypass that evaluation.

The remote layout, the adapters and the sync bookkeeping are in
[Note: Workspace storage](../../implementation/context/workspace-storage.md#sharing-through-a-remote).

### Server governance {#hosted-venue-governance}

A server has no checkout, so it reads the project manifest's governance from the
project's log. A `governance.write` operation contains the project manifest's
governance part as one versioned document (`project.EncodeGovernance`). Beside
it are the project settings that `kapi.yaml` owns: the `converge:` policy, the
`translate_after` level and the term rules. The document is `kapi.yaml` without
the parts that govern nothing: flows, plugins and their requirements, gates,
the preset, the context backend and platform keys. It contains the profiles
with their channels and windows, the defaults, the typed axes and places, and
every collection and content item with its bindings and constraints. A field
added to any of them is transferred with no change to the wire format.

The operation records the governance it was written over. Its `Base` is the
id of the `governance.write` that was the head when its author read it, so
successive writes form a chain. Admission appends a write only over the
current head ([Context operations](./context-operations.md#governance-writes)).
The server's governance document and the project's `kapi.yaml` settings are
projections of the newest admitted write. The server writes both in the
transaction that accepts it (`projector.GovernanceAsOf`). No other writer
changes either.

kapi sends a `governance.write` with a push when the project manifest's governance
changed since the checkout last matched the server, and the server's governance
did not change ([Context operations](./context-operations.md#governance-writes)).
The operation goes in the push's ledger part, beside every operation the server
does not have. The server decodes the document into a `KapiProject`
(`project.DecodeGovernance`). It resolves through `ResolveGovernanceFor`,
`TraceGovernance` and `CoordinatesAt`, the same resolver a checkout runs. Its
checks, drafts and navigation results therefore resolve a point in the same
way as a checkout of the same `kapi.yaml`. For a project whose log contains no
admitted governance write, the server resolves each collection at the point its
push recorded and traces nothing.

### The graph copy {#the-graph-copy-answers-traversals}

`graph_nodes` and `graph_edges` are a property graph in `workspace.db`:
labelled nodes, and labelled edges with optional time bounds.
`core/contextgraph` owns the vocabulary (the labels, the scope tuple, the id
scheme and the constructors). `host.MaterializeContextGraphInDB` writes the
copy during each `kapi up` run, after extraction commits. Its inputs are the
block cache, the terms store, the decision ledger and `kapi.yaml`. It is a
derived copy: each pass clears and rebuilds its own project's subgraph. The
`uses_term` edges depend on both the blocks and the terms, so a change to
either rebuilds them. A `kapi terms` edit, a rule kept in review, an import or
a pull appears on the next read without an extraction
([keeping the copy current](../../implementation/context/context-graph.md#keeping-the-copy-current)).

Node ids include their scope
([node identity](../../implementation/context/context-graph.md#node-identity)).
**Vocabulary nodes** (concepts, coordinates) omit the instance dimensions, so
one concept is one node regardless of how many projects use it. **Instance
nodes** (blocks, collections, unit states) include the project and stream.
Their local part is durable (a block's content key, or a unit state's
document, block and edition), so a re-parse rewrites the same rows. Projects
are related only through the vocabulary they share.

The query shapes are written once against narrow read interfaces. The local
store and the hosted store both implement them. One table of expected results
runs against each
([query shapes](../../implementation/context/context-graph.md#query-shapes)).
A term's usage count is read from the `uses_term` edges, so every surface
that reports it shows the same number, as of the last extraction.

Storage keeps both the typed stores and the generic copy. It is an open
question whether the copy stays or the traversals read the typed stores
directly. Navigation ([Context retrieval](retrieval.md#navigating-the-graph))
is specified against the logical model, so it works with either outcome.

The labels, the id scheme, the term-occurrence index and the queries are in
[Note: Context graph](../../implementation/context/context-graph.md).

### Access: no daemon, ordered writes, unblocked reads {#access-no-daemon-ordered-writes-unblocked-reads}

Every process (the CLI, an agent's MCP server, the desktop) opens the
databases directly. No background process is required. Each pool uses an
immediate transaction, an in-process FIFO permit and a cross-process advisory
lock, per file. An extraction that has locked the projection therefore leaves the
context store free for decisions. Reads use neither lock, because under WAL a
reader never blocks a writer or waits for one.

If a workspace cannot be written (a restricted sandbox, a read-only mount),
it opens read-only and rejects writes with `workspace.ErrReadOnly`. A
workspace inside a folder managed by a desktop sync client is rejected at
open. The sync client copies the database and its log without the locks that
keep them consistent.

The browser build runs the same stores on SQLite WebAssembly, with one
connection per file. No store depends on a reader running beside a writer.

The settings, the measurements and the browser driver are in
[Note: Workspace storage](../../implementation/context/workspace-storage.md#the-three-settings-every-pool-is-opened-with).

### Deleting derived data {#kapiwork-is-free-to-delete}

The parse cache, the extraction batches, the overlays and `store.db` are
rebuilt from the content files. A withheld locale's drafts are stored in the
workspace home, so deleting the checkout's `work/` loses none of them. The first
records of the translations made outside kapi are made again from the files as they
are, so a block that was marked because of one can lose its mark. Data
that no source can reproduce is stored beside `work/`: the redaction vault and
a server's sync state.

Deleting `<DataDir>/workspaces/` removes the authored context of every project
that no backend stores. First push each project, or write it to a transfer
file.

Every subsystem keys its rows by the canonical BCP-47 locale. An empty
subsystem behaves like an absent store.

### Workspace location {#where-the-workspace-lives}

The data root is `host.DataDir()`: `$KAPI_DATA_DIR`, otherwise
`$XDG_DATA_HOME/kapi`, otherwise the platform's application-data directory.
Inside a `go test` binary, it is a per-process directory under the system
temporary directory, so no test reaches a developer's context. The resolution
order is in
[Note: Workspace storage](../../implementation/context/workspace-storage.md#where-the-workspace-is-stored).

**A development build does not open your workspace.** A development build is
one whose version was never published: it has no version, or it has a version
from between two releases. It can migrate a store to a schema that no released
kapi reads, so the platform's default place is reserved for published builds
once one of them has used it.

- Data at the default place is a person's, unless the data root contains the
  development mark. A development build that finds data and no mark stops
  before it opens, migrates or writes any of it. The error gives the two ways
  to go on: another data root, or the setting that allows the build.
- Where there is no data yet, a development build sets the mark first and then
  creates the workspace. Later development builds open it again, so a CI
  runner or a fresh clone works without any setting.
- A published build removes the mark when it uses the data. The workspace is a
  person's from then on.
- The setting is an environment variable. No project manifest and no
  configuration file can turn it on, so opening somebody else's project never
  does.
- A data root that a variable sets to another directory is open to every
  build.

The rule applies to every process that opens the workspace: the CLI, the
daemons and plugins it starts, the MCP server and Kapi Desktop. It is in the
framework, on the path every one of them opens the workspace through. Commands
that use no workspace are not affected.

A default directory of its own for development builds would need no mark. But
the build would then run with an empty workspace beside your real
configuration and sign-in, without an error, and a published plugin that a
development build starts would use a different workspace from the process that
started it.

## Consequences {#consequences}

- **Clones and worktrees share authored context.** A second checkout of a
  project with an `id:` opens with its terms, voice profiles, content memory
  and decisions, and extracts its own projection. Switching branches moves no
  authored context.
- **The log is the record.** Every authored row can be rebuilt from it. A
  second machine receives the context by merging the log. A transfer file is
  the log in one file.
- **A cross-store query is one join. A cross-project query is one
  traversal.** Term coverage per collection, the blocks behind a point and the
  projects that use a concept need no store to reference another.
- **One transaction covers a decision and the wording the content memory stores
  from it**, because both are in the context pool.
- **Project manifests are portable.** You can move a checkout without rewriting a
  workspace or database path. A stable project id keeps it bound to the same
  context in that workspace.
- **A machine's context is one directory.** Backing up
  `<DataDir>/workspaces/default/` backs up every project's authored context.
- **Freshness depends on the input.** The copy reflects the last extraction
  of the files. A term change refreshes term links on the next graph read
  without re-extracting the files.

## See also {#see-also}

- [The project model](project-model.md): the layout that contains the
  projection.
- [Block state and the decision record](block-state-and-decisions.md):
  the decision ledger inside the context store.
- [Context retrieval](retrieval.md): the queries run against the
  graph, and navigation over it.
- [Context operations](context-operations.md): the operation log and
  the widened rules.
- [The project store](/kapi/project-store): the end-user view.

## Implementation notes {#implementation-notes}

- [Workspace storage](../../implementation/context/workspace-storage.md): files, tables, the projector, sync and the measurements.
- [Context graph](../../implementation/context/context-graph.md): the graph copy's vocabulary, identity, freshness and queries.

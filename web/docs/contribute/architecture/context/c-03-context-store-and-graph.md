---
id: c-03-context-store-and-graph
sidebar_position: 3
title: "C-03: The context store and graph"
description: "Architecture decision: the context graph (blocks, collections, points, governance bindings, terms, decisions, memory entries, prior versions and operations, with their relations) is the logical model. It is held in typed stores: a projection per checkout, a context store per project in a workspace outside every checkout, and an operation log every authored store is a projection of. A generic graph copy in the workspace answers traversals."
keywords: [context graph, workspace, context store, store.db, graph_nodes, graph_edges, operation log, projector, project registry, projection, backend, neokapi, architecture decision]
---

import { PipelineDiagram, RelationGraphDiagram } from "@neokapi/docs-shared";

# C-03: The context store and graph

## Summary {#summary}

neokapi is the context graph for content. The **logical model** is a graph of
things and their relations: a block sits in a collection and at a point, a
governance binding applies at a point, a block uses a term, a decision approves
a block's translation, a memory entry recycles into a block, a prior version is
a block's earlier approved answer, and an operation records each change to any
of them.

The graph is held in **typed stores**, each owned by its subsystem:

- the **projection**, in the checkout's state directory (`work/store.db`): the
  block cache, the overlays a flow wrote and the extraction stamps, all derived
  from the working tree;
- the **context store**, one database per project in a **workspace** outside
  every checkout: the terms, the voice profiles, the content memory, the
  decision ledger, the document adoptions, the block history, the workspace
  home and the project's settings, all authored;
- the **workspace database**, beside them: the project registry, the
  **operation log** and a generic **graph copy** (`graph_nodes`,
  `graph_edges`) that answers traversals across stores and projects.

Every authored store is a projection of the operation log. `core/projector` is
its only writer, and `kapi store rebuild` replays the log into the same rows.

## Context {#context}

Context is relational. Retrieval ([C-06](c-06-retrieval.md)), governance
([C-02](c-02-coordinates-and-governance.md)) and the freshness gate
([C-05](c-05-freshness.md)) all traverse relations between stores rather than
reading one store in isolation: *which blocks use this term, in which
collection, at which point, and which of them are approved?*

The data has two lifetimes. Parsed blocks belong to one working tree and can
be rebuilt from it. Authored context must survive the deletion of a checkout
and hold across clones and worktrees. Separate databases give the two
independent lifetimes and independent write locks.

## Decision {#decision}

### The context graph is the logical model {#the-context-graph-is-the-logical-model}

<RelationGraphDiagram
  nodes={[
    { id: "operation", label: "operation", sub: "operation log", col: 0, row: 1.5 },
    { id: "decision", label: "decision", sub: "decision ledger", col: 1, row: 0, accent: true },
    { id: "prior", label: "prior version", sub: "content memory", col: 1, row: 1 },
    { id: "memory", label: "memory entry", sub: "content memory", col: 1, row: 2 },
    { id: "term", label: "term", sub: "terms store", col: 1, row: 3, accent: true },
    { id: "block", label: "block", sub: "block cache", col: 2, row: 1.5, accent: true },
    { id: "collection", label: "collection", sub: "recipe", col: 3, row: 0.5, accent: true },
    { id: "binding", label: "governance binding", sub: "recipe: voice, terms", col: 3, row: 2.5 },
    { id: "point", label: "point", sub: "resolved from the recipe", col: 4, row: 1.5, accent: true },
  ]}
  edges={[
    { from: "operation", to: "decision", label: "records", dashed: true },
    { from: "operation", to: "memory", dashed: true },
    { from: "operation", to: "term", dashed: true },
    { from: "decision", to: "block", label: "approves" },
    { from: "prior", to: "block", label: "earlier answer", dashed: true },
    { from: "memory", to: "block", label: "recycles into", dashed: true },
    { from: "term", to: "block", label: "used in" },
    { from: "block", to: "collection", label: "in" },
    { from: "block", to: "point", label: "sits at", dashed: true },
    { from: "collection", to: "point", label: "sits at" },
    { from: "binding", to: "point", label: "binds at", dashed: true },
  ]}
  legend={{ accent: "a node in the graph copy", dashed: "a relation the graph copy does not hold" }}
  caption="The context graph. Each thing is held in a typed store; the generic graph copy holds the accented nodes and the solid relations."
/>

| Thing | Held in | Owning AD | In the graph copy as |
| --- | --- | --- | --- |
| block | block cache (projection) | [F-02](../foundations/f-02-content-model.md), [F-03](../foundations/f-03-identity.md) | `block` node, keyed by content key |
| collection | recipe | [C-01](c-01-project-model.md) | `collection` node |
| point | resolved from the recipe's axes | [C-02](c-02-coordinates-and-governance.md) | `coordinate` node (the profile and channel pair) |
| governance binding | recipe: voice profile, terms, windows | [C-02](c-02-coordinates-and-governance.md) | the window on a collection's `governed_by` edge |
| term | terms store | [C-08](c-08-terms.md) | `concept` node, `uses_term` edge |
| decision | decision ledger | [C-04](c-04-block-state-and-decisions.md) | `unit_state` node, `blesses` edge |
| memory entry | content memory | [C-09](c-09-content-memory.md) | none |
| prior version | content memory's version chain | [C-09](c-09-content-memory.md) | none |
| operation | operation log | [C-11](c-11-context-operations.md) | none |

Today a block reaches its point through its collection: the graph copy's
`governed_by` edge runs from a collection to a coordinate, and a run resolves
governance per file and groups the files by what they resolve to
([C-02](c-02-coordinates-and-governance.md)).

A typed store keeps the schema its subsystem needs: the content memory's
match indexes, the terms store's concept model, the ledger's
content-addressed entries. The graph is the model those stores implement
together, and every surface that answers a question about context
([C-06](c-06-retrieval.md)) states its answer in the graph's terms: things,
relations and the points they sit at.

:::note[Decided, not yet built]
A block sits at its own points, one or several, resolved down to the block
from format signals and recipe selectors. Tracked in #4053.
:::

Span facts (a quotation's language, a legal passage, a product name) are
overlays on a block's runs ([F-02](../foundations/f-02-content-model.md)). They
are properties of the words and never nodes of the graph, and a span never
takes a point of its own.

### Two pools and a workspace {#two-pools-and-a-workspace}

The **projection** stays with the checkout because a long extraction rewrites
large parts of it, and a second checkout of the same project keeps its own.
Deleting it costs a re-extraction and nothing else.

The **context store** sits in the workspace, at
`<DataDir>/workspaces/default/projects/<key>.db`, beside `workspace.db`. Every
machine account has one implicit default workspace, and a recipe carries no
binding to it. A project is keyed by `KapiProject.Identity()`: the recipe's
`id:`, or its `name:` where it has none. Two checkouts of a project with an
`id:` (a second clone, a git worktree) therefore reach one context store, and
each keeps its own view of the decision ledger. `kapi init` mints an `id:`.

A database per project keeps each subsystem's schema free of project columns,
confines write contention and corruption to one project, and makes export,
copy and deletion file-level operations. What spans projects (the registry, the
operation log and the graph copy, whose node ids carry the project) is in
`workspace.db`.

`core/projectdb` opens both pools and hands each subsystem its handle, so a
caller names a capability (`Blocks()`, `Memory()`, `Terms()`, `Work()`,
`History()`) rather than a file. `projectdb.DB.Join` attaches the context store
beside the projection on one read-only connection, so a question spanning both
files is one query. The block cache indexes each block by its document, the
unit key a decision names it by and its source revisions, which is what lets
the map grade a project's decisions in one such query. A write spanning both is two transactions, which is why the
decision ledger and the content memory, whose pairing must be atomic, share a
pool.

`projectdb.Open` without a workspace option keeps every table in the
checkout's `work/store.db`, the **embedded layout**. The host supplies the
workspace location from `host.DataDir()`, and the framework holds no default,
so a framework test cannot reach a real workspace.

The file layout, the table list and the adoption out of the embedded layout are
in [Note: Workspace storage](../../implementation/context/workspace-storage.md).

### The stores are projections of the log {#the-stores-are-projections-of-the-log}

<PipelineDiagram
  channelLabel=""
  stages={[
    { label: "write", sub: "terms, memory, voice, rules, decision, edit", role: "io" },
    { label: "operation log", sub: "workspace.db", role: "annotate" },
    { label: "projector", sub: "core/projector", role: "tool" },
    { label: "typed stores", sub: "context store", role: "translate" },
    { label: "graph copy", sub: "on convergence", role: "qa" },
  ]}
  caption="Every authored write is an operation first. The projector applies operations to the typed stores in log order; the graph copy is materialized from the stores and the block cache."
/>

A write to the terms, the content memory, the voice profiles, the widened
rules, the decision ledger or the project's settings records an operation
carrying the rows it writes (`terms.write`, `memory.write`, `voice.write`,
`rules.write`, `decision.record`, `settings.write`), then applies every operation the store has not yet seen and
moves the store's cursor. A write another process made, or one merged in from
another machine, is applied by the next write. A document adoption is a
`document.adopt` operation and an applied edit a `content.edit`.

`Projector.Rebuild`, behind `kapi store rebuild`, empties the projection tables
and replays the project's operations in id order, from the newest checkpoint
that still stands. A checkpoint stops standing when a merge brings in an
operation that sorts before its last one. A rebuild skips operation kinds that
have been retired and reports how many it skipped.

Callers reach the stores through the projector, which hands out writable
stores and read-only views. `make check-projection-writes` fails on a store
write anywhere outside the projector.

A hosted venue keeps its terms store as a projection of its projects' logs: a
write is recorded as the same operation, appended only through admission, and
the rows are what the admitted, judged operations fold to. A row no admitted
operation accounts for is dropped, never recorded on the venue's account. It
records its voice profile writes the same way and resolves governance by
folding the log ([C-11](c-11-context-operations.md#surfaces)). The venue
writes under its own writer name only the closed set of system writes, and no
push may write under that name
([C-11](c-11-context-operations.md#system-writes)).

The operation format, checkpoints, the voice and forget semantics and the
measured costs are in
[Note: Workspace storage](../../implementation/context/workspace-storage.md#the-projector).

### Edits are recorded as content.edit {#edits-are-recorded-as-content-edit}

Text lives in its home: the file in a checkout. What happened to it lives in
the log. An applied edit is one `content.edit` operation per document, which the
projector writes into the **block history** (`core/history`): per edition, the
revisions before and after, the basis a derived edition was made from, the
block's identity signals, the kinds of operation and the tool, the actor
(person, agent, tool or `external`) and the surface. Every flow records the
documents it writes through `host.App.EditRecorder` with the actor
`tool:<flow>` and the producer's stamp ([E-09](../engine/e-09-the-change-contract.md#flows)),
so the block history is where the loop's basis is stored. Coverage, the review
context and the staleness gate ([C-05](c-05-freshness.md)) read it there.

Records are keyed by revisions, which hold on every branch where the content
matches, so a branch switch moves no record. An edit made outside kapi is found
by the next read through the change service and recorded as one hash-only
`content.edit` with the actor `external`. An operation is addressed by its
content, so one edit recorded twice, by a retry or by two machines, is one
operation.

A person's or an agent's edit keeps the runs around each change; a tool's edit
keeps revisions and hashes, because the file holds the text. Under declared
redaction ([C-10](c-10-redaction.md)) a record keeps no withheld value.

A fresh clone holds the translations and none of their history until it pulls
from the project's backend; `kapi up` and `kapi status` say so. The recording
rules, the observer and the addressing are in
[Note: Workspace storage](../../implementation/context/workspace-storage.md#edits-and-the-block-history).

### The workspace home keeps the editions that have no file {#the-workspace-home}

Under `defaults.materialize: on-converge` a locale's files appear only when it
clears its ship gate. Until then its drafts, and the edits people and agents
make to them, live in the **workspace home** (`core/workhome`): `content.edit`
operations that carry the result, folded by the projector into per-edition
heads. A writer appends with a conditional record
(`workspace.Backend.RecordIf`) against the subject's head, so two processes
writing one edition take turns. Writes from two machines that diverge from one
head are rebased on pull where their blocks do not overlap, and reported as a
conflict where they do ([S-02](../surfaces/s-02-kapi-desktop.md)).

A delivery (`kapi merge`, or `kapi up` for a locale that cleared its gate)
writes the files from the workspace home and releases what it read. Once an
edition's file exists, the file is its home and the workspace keeps no second
copy. The workspace home also keeps whole documents that have no file of their
own, such as a source a `.kpz` carries.

Folding, rebasing, settling and delivery are in
[Note: Workspace storage](../../implementation/context/workspace-storage.md#the-workspace-home).

### Sharing through a backend and a remote {#sharing-through-a-backend-and-a-remote}

`core/workspace.Backend` is where a workspace's authoritative copy is held;
one adapter ships, `workspace.LocalBackend`, the directory of SQLite files.
`workspacetest.RunConformance` states what every adapter owes.

A recipe's `context.backend` names where a project's context is shared:
`local`, the default, keeps it in this machine's workspace, and a hosted venue
the recipe connects to keeps it otherwise. The `context:` block takes that one
key; the venue's own block names the project. A shared backend is a
`workspace.Remote` with one layout: append-only operation segments under each writer's own name, the
blobs they name, and checkpoints. A remote owes three things (list, read,
create-only write), so no lock is taken. `kapi context sync` pulls, merges by
operation id and pushes. A transfer file (`kapi store export`, `kapi store
import`) is the same layout in one `.kpz`.

The remote layout, the adapters and the sync bookkeeping are in
[Note: Workspace storage](../../implementation/context/workspace-storage.md#sharing-through-a-remote).

### A hosted venue holds the recipe's governance {#hosted-venue-governance}

A hosted venue holds no checkout, so it learns the recipe's governance from
the project's log. A `governance.write` operation carries the recipe's
governance part as one versioned document (`project.EncodeGovernance`) and the
recipe-owned project settings beside it: the converge policy, the
`translate_after` level and the term rules. The document is the recipe minus
what governs nothing: flows, plugins and their requirements, gates, the
preset, the context backend and platform keys. It holds the profiles with
their channels and windows, the defaults, the typed axes and places, and every
collection and content item with its bindings and constraints. A field added
to any of them travels with no change to the wire.

The operation names the governance it was written over (`Base`, the id of the
`governance.write` that was the head when its author read it), so successive
writes form a chain. Admission appends one only over the current head
([C-11](./c-11-context-operations.md#governance-writes)). The venue's
governance document and the project's recipe settings are projections of the
newest admitted write: the venue writes both in the transaction that admits it
(`projector.GovernanceAsOf`). No other writer touches either.

kapi sends a `governance.write` with a push when the recipe's governance
changed since the checkout last agreed with the venue and the venue's did not
([C-11](./c-11-context-operations.md#governance-writes)), in the push's ledger
part beside every operation the venue lacks. The venue decodes the document into a
`KapiProject` (`project.DecodeGovernance`) and resolves through
`ResolveGovernanceFor`, `TraceGovernance` and `CoordinatesAt`, the resolver a
checkout runs. Its checks, drafts and navigation answers therefore resolve a
point as a checkout of the same recipe does. A project whose log holds no
admitted governance write resolves each collection at the point its push
recorded and traces nothing.

### The graph copy answers traversals {#the-graph-copy-answers-traversals}

`graph_nodes` and `graph_edges` are a property graph in `workspace.db`:
labelled nodes and labelled, optionally time-bounded edges.
`core/contextgraph` owns the vocabulary (the labels, the scope tuple, the id
scheme and the constructors). `host.MaterializeContextGraphInDB` writes it on
the convergence path, after extraction commits, from the block cache, the terms
store, the decision ledger and the recipe. It is a derived copy: each pass
clears and rebuilds its own project's subgraph. The `uses_term` edges depend on
both the blocks and the terms, so a change to either rebuilds them. The server
rebuilds a project's subgraph after each push that changes its content, and
rebuilds every project of a workspace after the workspace's terms change.
Locally, each pass stamps the terms store's fingerprint in `store_meta`. A
navigation read or a context search compares the store against the stamp
first, and rebuilds the subgraph when they differ
(`host.App.RefreshContextGraph`). A `kapi terms` edit, a rule kept in review,
an import or a pull is then reflected on the next read without an extraction.

Node ids carry their scope (`<label>:<workspace>/<project>/<stream>:<local>`).
**Vocabulary nodes** (concepts, coordinates) drop the instance dimensions, so
one concept is one node however many projects use it. **Instance nodes**
(blocks, collections, unit states) carry the project and stream, and their
local part is durable (a block's content key, a unit state's document, block
and edition), so a re-parse rewrites the same rows. Projects relate only
through the vocabulary they share.

The query shapes are written once in `core/contextgraph/query.go` against two
narrow read interfaces that the local store and the hosted store both satisfy,
and `core/contextgraph/graphtest` runs one table of expected answers against
each. A term's usage count is read from the `uses_term` edges, so every
surface that reports it gives one number, as of the last extraction.

Storage keeps both the typed stores and the generic copy today. Whether the
copy stays, or the traversals read the typed stores directly, is an open
question. Navigation ([C-06](c-06-retrieval.md#navigating-the-graph)) is
specified against the logical model so that either answer serves it.

The labels, the id scheme, the term-occurrence index and the queries are in
[Note: Context graph](../../implementation/context/context-graph.md).

### Access: no daemon, ordered writes, unblocked reads {#access-no-daemon-ordered-writes-unblocked-reads}

Every process (the CLI, an agent's MCP server, the desktop) opens the
databases directly; nothing has to be running. Every pool is opened with an
immediate transaction, an in-process FIFO permit and a cross-process advisory
lock, per file, so an extraction holding the projection leaves the context
store free for decisions. Reads take neither, because under WAL a reader
neither blocks a writer nor waits for one.

A workspace that cannot be written (a restricted sandbox, a read-only mount)
opens read-only and rejects writes with `workspace.ErrReadOnly`. A workspace
inside a folder a desktop sync client keeps is refused at open, because the
client copies the database and its log without the locks that keep them
consistent.

The browser build runs the same stores on SQLite WebAssembly with one
connection per file, so no store depends on a reader running beside a writer.

The settings, the measurements and the browser driver are in
[Note: Workspace storage](../../implementation/context/workspace-storage.md#the-three-settings-every-pool-is-opened-with).

### Deleting derived data {#kapiwork-is-free-to-delete}

The parse cache, the extraction batches, the overlays and `store.db` are
rebuilt from the content files. A held-back locale's drafts are kept in the
workspace home, so deleting the checkout's `work/` loses none of them. What no
source reproduces sits beside `work/`: the redaction vault and a venue's sync
state.

Deleting `<DataDir>/workspaces/` removes the authored context of every project
no backend holds. Push each project, or write it to a transfer file, first.

Every subsystem keys its rows by the canonical BCP-47 locale, and an empty
subsystem behaves as an absent store.

### Where the workspace is stored {#where-the-workspace-lives}

The data root is `host.DataDir()`: `$KAPI_DATA_DIR`, else
`$XDG_DATA_HOME/kapi`, else the platform's application-data directory. Inside a
`go test` binary it is a directory of the process's own under the system
temporary directory, so no test reaches a developer's context. The resolution
order is in
[Note: Workspace storage](../../implementation/context/workspace-storage.md#where-the-workspace-is-stored).

## Consequences {#consequences}

- **Clones and worktrees share authored context.** A second checkout of a
  project with an `id:` opens with its terms, voice profiles, content memory
  and decisions, and extracts its own projection. Switching branches moves no
  authored context.
- **The log is the record.** Every authored row can be rebuilt from it, a
  second machine receives the context by merging it, and a transfer file is the
  log in one file.
- **Cross-store questions are one join, cross-project questions one
  traversal.** Term coverage per collection, the blocks behind a point and the
  projects that use a concept need no store to know about another.
- **One transaction covers a decision and the wording the content memory
  learns from it**, because both are in the context pool.
- **Store paths are not a user surface.** The recipe binds context by name and
  names no database or workspace. Standalone stores keep their own selectors
  (`--termstore`, `--memory`).
- **A machine's context is one directory.** Backing up
  `<DataDir>/workspaces/default/` backs up every project's authored context.
- **The graph copy is as fresh as the last extraction**, and every surface that
  reads a count from it says so.

## See also {#see-also}

- [C-01: The project model](c-01-project-model.md): the layout the projection
  sits in.
- [C-04: Block state and the decision record](c-04-block-state-and-decisions.md):
  the decision ledger inside the context store.
- [C-06: Context retrieval](c-06-retrieval.md): the questions asked of the
  graph, and navigation over it.
- [C-11: Context operations](c-11-context-operations.md): the operation log and
  the widened rules.
- [Note: Workspace storage](../../implementation/context/workspace-storage.md):
  files, tables, the projector, sync and the measurements.
- [Note: Context graph](../../implementation/context/context-graph.md): the
  graph copy's vocabulary, identity and queries.
- [The project store](/kapi/project-store): the end-user view.

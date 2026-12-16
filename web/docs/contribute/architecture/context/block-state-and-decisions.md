---
id: block-state-and-decisions
sidebar_position: 4
title: "Block state and the decision record"
description: "Architecture decision: a project's authored block state (approvals, rejections, review holds, notes) is an append-only, content-addressed decision ledger in core/state, a projection of the workspace's operation log. A decision is bound to the pairing it was made about, the revisions of the translation and of its source, so staleness is derived on every read; the .kapi/state/ shards carry one checkout's view as text."
keywords: [project state, decision ledger, core/state, review, approval, convergence, append-only, content-addressed, revision, basis, staleness, decision context, architecture decision, neokapi]
---

import { AxisLadderDiagram } from "@neokapi/docs-shared";

# Block state and the decision record

## Summary {#summary}

A kapi project has three kinds of information. The **recipe** is
configuration and the **files** are the deliverable. Between them is the
project's **work**, which is itself two kinds of thing:

- **Derived state**: parsed content, coverage, the rungs of the ladder that
  content alone determines. Deleting it and running again reproduces it.
- **Authored block state**: a person approving a translation, rejecting it,
  holding a block for review, assigning it, or writing a note about it. Nothing
  derives it, so it is kept.

The framework keeps authored block state in a **decision ledger**: append-only,
content-addressed, in the project's context store
([the context store and graph](context-store-and-graph.md)), and a projection of the workspace's
operation log. A decision is bound to the **pairing** it was made about, the
translation and the source it renders, so a decision stops applying the moment
either half changes, and applies again if the pairing returns. The shards under
`.kapi/state/` carry one checkout's view of the ledger as reviewable text.

The end-user view of the ladders, the gates and the review queue is
[Convergence](/kapi/convergence) and [the project store](/kapi/project-store).

## Context {#context}

Convergence grades every `(block, locale)` on a target ladder and every block
on a source ladder:

<AxisLadderDiagram
  rungs={[
    { grade: "derived", name: "draft", gloss: "a target exists, or a stale one" },
    { grade: "derived", name: "translated", gloss: "a target renders this source" },
    { grade: "authored", name: "established", gloss: "a person approved this pairing" },
  ]}
  caption="The target ladder. The lower rungs follow from content; the top rung is a decision. User surfaces show established as approved."
/>

The lower rungs follow from content: an absent target is below the ladder, a
present target is at least *translated*, and present source is *written*.
Whether a person reviewed *this exact translation* and let it stand is
something someone did, and it has to be stored. There is one such rung. Its
stored value is `established`; user surfaces show it as **approved**, because
*established* is also the status of a kept rule
([Context operations](context-operations.md)).

The source ladder gates the loop the way the target ladder gates shipping:
source below `defaults.translate_after` (*written* by default) is held rather
than translated ([Convergence, source first](/kapi/convergence#source-first)).

The content memory ([Content memory](content-memory.md)) is content-keyed leverage:
*have we ever translated this string?* Block state answers *does a person stand
behind this block's translation?* The two have different keys and lifecycles,
so the content memory never carries a review outcome. An approved pair may
also land in the content memory as leverage.

## Decision {#decision}

### Three kinds of state, three homes {#three-kinds-of-state-three-homes}

| Kind | Examples | Home | Authoritative |
| --- | --- | --- | --- |
| Derived | parsed blocks, coverage, rungs content determines, a producer's overlays | the checkout's `work/` | no: rebuilt |
| Authored block state | approvals, rejections, review holds, assignees, notes | the decision ledger in the context store | yes |
| A held-back locale's drafts | translations whose files a gate withholds | the workspace home in the context store ([the context store and graph](context-store-and-graph.md#the-workspace-home)) | yes, until a delivery writes the files |

A decision is durable in the ledger the moment it is recorded, and every
checkout of the project reads it there. A decision on a held-back draft binds
to the revision the workspace home holds, as one on a delivered translation
binds to the revision its file holds.

### The ledger holds decisions, addressed by content {#the-ledger-holds-decisions-addressed-by-content}

Each entry is a decision record with its actor, origin and moment. An entry
records a decision when it carries a review state, a rung above translated, a
review hold, an assignee, a note, or an agent's pre-review; the store refuses
any other. What a producer made, and from which
source, is in the block history ([the context store and graph](context-store-and-graph.md#edits-are-recorded-as-content-edit)).
A decision says that a person stands behind a pairing; the block history says
how the text in it came to be.

An entry's address is the SHA-256 of the record, the actor and the withdrawal
flag. Two parties that reach the same decision about the same pairing write
the same entry, so reading the shards in, pulling a venue's ledger twice or
replaying a feed leaves the ledger as it was. Updates and withdrawals are new
entries.

### The ledger is a projection of the operation log {#the-ledger-is-a-projection-of-the-operation-log}

In a workspace, every ledger write is a `decision.record` operation before it is
a row ([the context store and graph](context-store-and-graph.md#the-stores-are-projections-of-the-log)).
The ledger's `WorkStore` records through a journal the host binds to the op-log
projector, and the operation's address carries the entry's own,
so one decision recorded on two machines whose logs merge is one operation.
`kapi store rebuild` rebuilds the ledger with the other stores, and a second
machine receives the decisions by merging the log. Each checkout's view of the
ledger is a reading of that checkout's files and stays out of the log.

### Document keys are recorded in the log {#document-keys-are-recorded-in-the-log}

A decision is filed under its document's key, so every checkout must give a
document the same key. Each document a checkout resolves is a `document.adopt`
operation: the key, the path it was read at, and the content it held there. A
checkout reading a document for the first time takes the key the project
already uses, matched by path or by content, before it mints one. A file that
moves keeps its decisions, and a fresh checkout names a renamed document
correctly before its first extraction. The matching rules are in
[Note: Decision ledger](../../implementation/context/decision-ledger.md#adopting-document-keys).

### Block state is block-keyed and bound to its pairing {#unit-state-is-unit-keyed-and-bound-to-the-pairing-it-blessed}

State is keyed by the **block**: `(document, block identity, variant)`, where
the variant is an edition key, the locale plus any further
qualification. The document is part of the key because a block id is unique
inside its document and nowhere wider: prose readers name blocks by position,
so every page of a collection has an `h` and a `p`. The document is its durable
key, and the path serves only where the project holds no key.

A decision is about a **pairing**, this rendering of this source, so each record
carries both halves, computed by one definition every party uses:

- `revision`: the revision of the translation it blesses, which covers inline
  codes and their attributes;
- `basis`: the revision of the source wording it blessed that translation for;
- `targetHash` and `contentHash`: the content hashes of the two halves, which
  an entry recorded before revisions carries alone.

A lookup returns the decision for the source and translation a checkout holds. Different translations of a block have separate entries, and
checkouts with identical source and translation share one decision whatever
their branch. Each checkout keeps a derived view of its current pairings; a
branch switch rebuilds the view and leaves the ledger as it is.

A record is **stale** when either half differs from what the project holds.
Staleness is **derived on every read and never stored**: a decision is history,
and what a source edit changes is whether the record still describes the
project. Coverage, the review queue, the ship gate and the convergence plan
demote on read, so a restored source converges back onto the decision on record
with no re-review. A stale block tallies at `draft` and withholds its scope
from shipping whether or not a ship gate applies.

A record with no basis carries no information about its source, so it is
**unknown** rather than stale: it keeps its rung, and `kapi status` counts it.
The grading rules, the source revisions accepted under each reader's key and
the three ship states are in
[Note: Decision ledger](../../implementation/context/decision-ledger.md#the-two-halves-of-the-pairing).

### Stale and rejected blocks are work {#stale-and-rejected-blocks-are-work}

A stale block is pending work on any scope: the fan-out treats it as it treats
a missing translation, and `kapi up --plan` prices it. A loop can draft but
never decide, so the re-draft leaves the block in the review worklist and its
scope withheld until a person reviews the new pairing. Each venue records what
it last drafted against (locally the content memory absorbs the re-draft; a
server keeps a draft mark beside the decision), so a decided block is re-drafted
once per source change and the run converges.

**A rejection is work whatever the basis shows.** A reviewer who turns down a
translation of the current source moves neither half of the pairing, so the
verdict is read beside the basis: a rejected block is owed one draft since the
rejection. A pass that reproduces the refused wording leaves the block held
rather than delivered.

**Only an approval re-stamps the basis.** Approving binds the source the
reviewer saw and the governing fingerprint in force, so the block reads current
on both axes. A rejection or a withdrawal preserves the basis the last approval
or the producing run recorded.

The counts are published by what each block waits on: stale awaiting a draft,
stale awaiting review, and rejected awaiting a draft. The counters, the plan's
pricing and the record absorber's rule for a pairing the record contradicts are
in [Note: Decision ledger](../../implementation/context/decision-ledger.md#stale-and-rejected-blocks-as-work).

### What governed the decision {#what-governed-the-decision}

A record also carries `governingFingerprint`: the fingerprint of the voice
guidance, the term rules, the surface guidance and the slot limits
([Coordinates and governance](coordinates-and-governance.md#what-governance-binds)) that apply
at the block's governance point for its locale ([Freshness and the composite ref](freshness.md)).
Every translation producer stamps the same value on a target's origin, computed
by one function (`GovernanceContext`), so a decision and a
produced target are compared against one definition of the context.

A decision resolves the context where the decider is deciding and records it
beside the verdict; the same verdict on the same pairing under a moved context
is a new decision. The fingerprint is independent of the block's `contextHash`,
which identifies *which block* this is. Most delivered formats hold strings and
nothing else, so the record is the durable carrier of what governed a
translation.

### Decision context {#decision-context}

Every decision has an instant, and every change to the context before it is an
operation in the log. The **decision context** of a record is the context that
applied at the decision's block and locale at that instant, reconstructed by
folding the operation log up to the decision as the projector folds it, beside
what applies now. It answers *what did the reviewer see* and *what has changed
since*, and the fingerprint the record carries checks the reconstruction. It is
one of the navigation questions of [Context retrieval](retrieval.md#navigating-the-graph).

### Who decides {#who-decides}

Every decision is a `decide` operation sent to the change service
([the change contract](../engine/the-change-contract.md)), from the CLI, the desktop, MCP
or a venue. An agent never records one: the service refuses a `decide` other
than `prereview` from an agent as `not_permitted`. An agent's pre-review is an
advisory score and findings, bound to the translation
it judged so an edit invalidates it, and it never moves a block on the ladder.

Every write passes through one function, the ledger's `Policy`, which receives the
pairing, the actor, the origin and what applies there. The default records
everything, so a single-person project's decisions are the person's. An actor
class with narrower rights is a change in that one function, which is why actor
and origin ride on every entry.

### A venue is authoritative for what it accepts {#a-venue-is-authoritative-for-what-it-accepts}

A connected venue enforces its own review policy. A push sends the record
whole; the venue keeps what it accepts and reports what it refused, and the
project records the venue's answer with the venue as the entry's origin. Both
ends then compute the same record, so the decisions component of the freshness
ref ([Freshness and the composite ref](freshness.md)) agrees again and the next push has nothing to
send. A venue identifies a pairing by revision alone. The details are in
[Note: Decision ledger](../../implementation/context/decision-ledger.md#a-venue-answers-a-pushed-record).

### The shards are a view; the log is the record {#the-shards-are-a-view-the-log-is-the-record}

A recorded decision is durable at once, with no publish step. The shards
under `.kapi/state/` hold one line per block, one shard per document, so an
approval is a one-line diff and unrelated documents never conflict. They carry
one checkout's view, written back when an import, a pull or a content-memory
bundle records decisions into it. `kapi store import` reads them into the
ledger. `kapi store export` writes the log, so it carries every decision
whichever checkout recorded it. Getting the record out of kapi's layout is
exchange (`kapi merge`, XLIFF `state`, the `.kpz` bilingual profile).

### Why a project keeps its own record {#why-a-project-keeps-its-own-record-whatever-else-exists}

A hosted layer can coordinate review around the record: concurrent reviewers,
assignment, queues. The project's own record keeps properties a live service
cannot:

- **kapi runs on its own.** A plain kapi project converges with no service.
- **The record belongs to the change that caused it.** Source drift happens in
  a pull request, and the state change belongs in that diff, where a reviewer
  sees that an edit invalidated twelve approvals.
- **A checkout at a past commit converges identically**, with state versioned
  beside the source.
- **Redaction holds.** Content withheld from a destination
  ([Redaction and clearance](redaction.md)) never round-trips through it for block state.

The ledger, a checkout's view and the convergence model (the ladder types and
rung helpers) are framework packages, so every surface agrees on the rungs. The orchestration that reads files stays with its IO.

## Consequences {#consequences}

- **A decision cannot silently outlive the text it approved.** Block-keying
  plus the pairing is what makes it so, and the graph's `blesses` edge carries
  the same pairing, so *which decision covers this block, at which basis* is a
  lookup and a traversal.
- **Edits and decisions are two records**: the block history and the ledger.
- **Worktrees and clones share decisions** through the context store and the
  log.
- **Approvals flow through one verb**: a `decide` operation, bound to the
  revision the person read. The desktop and the CLI share the path.
- **Coverage derives from the ledger plus the target files**, never from
  content-memory properties.
- **Exchange and packages carry state**, so a hand-off keeps it.
- **Storage locations are independent of governance bindings.** The shards'
  location is fixed by the project layout and the ledger's database by the
  workspace.

## See also {#see-also}

- [The context store and graph](context-store-and-graph.md): the
  store the ledger sits in, and the `blesses` edge.
- [Freshness and the composite ref](freshness.md): the governing
  basis and the staleness gate.
- [Content memory](content-memory.md): the recycle corpus.
- [Bilingual Format Interop](../multilingual/bilingual-interop.md):
  the exchange that carries state across a hand-off.

## Implementation notes {#implementation-notes}

- [Decision ledger](../../implementation/context/decision-ledger.md): addressing, adoption, grading, counts and the venue protocol.

---
id: freshness
sidebar_position: 5
title: "Freshness and the composite ref"
description: "Architecture decision: one composite ref per stream, a monotonic content position plus three governance identity hashes, answers how far what is held here sits from what is held there, on every axis at once, with compare-and-swap per component."
keywords: [freshness, composite ref, divergence, compare-and-swap, staleness, governance, neokapi, architecture decision]
---

# Freshness and the composite ref

## Summary {#summary}

For one synchronized stream, a **ref** answers how far what is held here sits
from what is held there, on every axis at once, in one place:

```
ref(stream) = { content: position, context: hash, terms: hash, decisions: hash }
```

The four components are values of two kinds. **Content** is a
monotonic position: ahead and behind are meaningful, and an interrupted transfer
resumes from it. **Context**, **terms** and **decisions** are identity hashes,
compared for equality and for nothing else.

Two unequal hashes carry no ordering, so a ref never claims one side is newer. It
reports that governance moved and leaves the reconciliation to a caller who can
ask a person.

## Context {#context}

Governance and content move for different reasons and at different rates.
Content changes continuously as work lands. The governing context, the terminology
and the recorded decisions change only when a person makes a decision. Carrying both on
one monotonic cursor conflates them: ordinary content traffic then looks like a
governance change, and a writer nowhere near the governance gets a conflict it
cannot act on.

Separately, an answer that reads a project's context is a snapshot of a graph
other processes move, and a caller holds one for the length of a task. Without a
freshness value there is no way for that caller to learn that what it read has
since changed. The failure is silent, and the wording it settles on is only as
good as the context it read at the start.

## Decision {#decision}

### One ref, four components, one comparison {#one-ref-four-components-one-comparison}

A ref has four components: one position and three identity hashes
([the struct](../../implementation/context/checkout-state.md#the-freshness-ref-and-its-cache)).

- **`content`** is the position in the stream's ordered change feed. Advancing
  moves it forward and does nothing when the offered cursor does not lead the one
  held. Monotonicity is a property the transfer depends on rather than a
  defensive check, because a position is what a resumable transfer resumes
  from, and a caller taking its position from a response that carries none hands
  over a nought meaning *no position in this answer*, never *rewind to the
  beginning*.
- **`context`** identifies the governing context: which collections exist, the
  point each occupies, and the voice profile governing it.
- **`terms`** identifies the governed terminology that applies.
- **`decisions`** identifies the decisions this checkout holds: every record
  that carries a review state, an established rung, a unit held for review, an
  assignee or a note. The source is the checkout's own view of the ledger, so a
  decision recorded in another checkout of the project and one recorded here both
  count ([Block state and the decision record](block-state-and-decisions.md)). A record that holds only what was
  produced for a unit, its target and the source it was written for, is left
  out. A producer writes one for every unit it drafts, and a run on the venue
  writes thousands between a client's pull and its push, none of them a decision
  that client missed.

Comparison is `ref.Compare(local, remote)`, which returns a divergence with one
result per component:

| Status | Meaning |
| --- | --- |
| `unknown` | one side makes no claim; no comparison is possible |
| `current` | both sides hold the same value |
| `behind` / `ahead` | the position trails or leads |
| `moved` | two identities differ, and that is all a hash can say |

The divergence names the governance components that moved and never
includes the position: the position moves in the ordinary course of content
traffic, and calling that *moved governance* is exactly the conflation this
design ends. It reports current when nothing diverged, treating
`unknown` as *a question neither side asked* rather than as a difference.

The **zero ref makes no claim about anything** (position nought and three empty
identities), which is what a side that has never synchronized holds. An empty
identity compares as `unknown` rather than as different, so a missing ref costs
one round trip and never a wrong answer.

### There is one definition of each hash {#there-is-one-definition-of-each-hash}

Two functions, and only two:

- **`ref.Fold(map[string]string)`** folds a set of named identity hashes into one
  component hash: the names in sorted order, each written with its hash, through
  SHA-256.
- **`ref.Identity(fields ...string)`** hashes an ordered list of fields into the
  identity of one member of such a set: the fields in the given order,
  NUL-separated, through SHA-256. The separator is what stops a member whose
  fields are `("ab", "c")` from hashing identically to one whose fields are
  `("a", "bc")`, which would let a rename in one field pass as no change at all.

Both sides of a protocol fold with these, over their own view of the same set,
and compare the results. A second fold with a different byte layout would
silently make two correct sides disagree forever, so there is not one.

**Voice has no component of its own.** A voice profile is part of the governance at a
point, so it folds into the `context` identity along with the collections and
their coordinates. Where a surface needs to attribute a moved fingerprint, it
does so by looking at what changed: a moved profile identity or revision points
at `context`, otherwise at `terms`.

### Compare-and-swap, per component {#compare-and-swap-per-component}

A writer asserts only the component it owns: the component, the value it
expects and the value found, and a mismatch is a conflict. Ordinary content
traffic, which moves nothing but the position, therefore cannot
manufacture a governance conflict for a writer that is nowhere near it. The same
holds inside the decisions component: a push asserts it only when the records it
carries include a decision, and records that say only what was produced merge by
record time. The
conflict renders as the instruction it implies: the component that moved, the
value expected, the value found, and the fact that no retry of the same write
will resolve it.

An **empty expectation asserts nothing and always succeeds**. That is what keeps
the mechanism additive: a client that predates the ref sends no assertion and
writes exactly as it always did, while a client that sends one is protected
against the writer it could not see. The framework supplies the primitive; the
protocol that carries refs between two sides is where the assertion is enforced.

### The observed ref is stored on disk, not sent on the wire {#the-observed-ref-lives-on-disk-not-on-the-wire}

A ref cache holds a project's refs at `sync/refs.json` in the checkout's state
directory: for each stream, the position this project has consumed and the governance identities
its last contact established.

The file is **destination-keyed and disposable**. Everything in it is true of one
destination and of no other, so a cache belonging to a different one is discarded
rather than reconciled. A position is a place in one change feed and a
governance identity is one scope's state, so carrying either across a re-point
would answer a question about the new destination with a fact about the old one.
A file this side cannot read is a file this side re-fetches, and it is not
versioned or repaired. It sits outside the checkout's `work/`, so deleting the derived
cache leaves the position a checkout consumed in place.

The position is bound to the project store that consumed it. The two files sit
in the same disposable directory and are deleted independently, and what a pull
consumes lands in the store: target files on disk, and the decisions the venue's
ledger carried, recorded in the project's own ledger
([Block state and the decision record](block-state-and-decisions.md)). A position outliving the store it
consumed into would claim this project holds content it holds nowhere, so the cache
records the store's instance identity beside the positions and drops every
position when that identity changes. The
replay costs one pass over the change feed: it rewrites the same target files,
and a decision the ledger already holds is held once, whatever route it came
by. The governance
identities stay, since they identify the project's record and what the venue
published rather than anything the projection holds.

The decision ledger is sent beside the position, not as part of it. A venue
serves its ledger in full with every page of changes, so a pull records what the
venue holds whatever the position is.

Two readers, kept apart. The destination-keyed reader is what everything that
**writes** goes through. `LoadObserved` reads the cache for **reporting**,
whatever destination wrote it. It serves a caller that reports what the project
last observed and does not need the destination
the recipe binds. No write depends on what `LoadObserved` returns: a report that
names the wrong destination is a report to correct, while a write against the
wrong destination is a position in one change feed applied to another.

Putting the ref on disk rather than fetching it per question has two
consequences, both intended:

- **A retrieval costs no round trip.** It is a read path a caller hits repeatedly
  inside a single thought; phoning a service on each one would trade a note
  nobody waits for against latency on every question asked. Refreshing the cache
  belongs to the transport, at the cadence it already runs at.
- **The staleness baseline is per process and advances on every read.** A first
  answer reports nothing (nothing has moved since a read that had not happened
  yet), and a change is reported once, to the answer that first spans it, rather
  than on every answer from then on. A note repeated forever is a note a caller
  learns to skip.

### Three consumers, one comparison {#three-consumers-one-comparison}

The comparison is made once, in the framework, and rendered by each surface:

| Surface | What it does with the ref |
| --- | --- |
| `kapi status` | the **governance axis** of the report: the ref this project observed against the one its venue publishes now. The content axis is the coverage grid beside it. |
| Retrieval answers | a **staleness note** on the answer, naming the governance components that moved since this process last read. Silent for a project that has never observed governance: taking a position with no identities as a baseline would be taking silence for a fact. |
| `kapi check` | the **staleness gate**, in the default gate set and in `--ship`. A convergence records each target it wrote as the flow's `content.edit`, with the producer's origin as the transition's producer in the block history ([the context store and graph](context-store-and-graph.md#edits-are-recorded-as-content-edit)), and the gate compares a decision's **governing basis**, or for an undecided target the producer's stamp the flow's last write carries, against the context that applies at the file's governance point. The same resolver gives a decision the fingerprint it records as `governingFingerprint` ([Block state and the decision record](block-state-and-decisions.md)), so a decision and a produced target are judged against one definition of the context that applies. |

Two properties of the gate matter. It runs at the file's governance point, so a
per-file `channel:` override ([Coordinates and governance](coordinates-and-governance.md)) is
honoured rather than averaged away. And an **unstamped target is reported as
information and never failed**: a target produced before anything stamped
fingerprints is not evidence of staleness, and failing on it would make the gate
useless on exactly the projects that most need to adopt it.

The governing basis is what an **approval** on the record vouches for, and the
producer's own stamp everywhere else. A reviewer approving under the context in
force is the project saying this wording stands under it, made about the answer
more recently than the run that drafted it, so the unit clears the gate without
being reproduced. A rejection vouches for nothing and reads through to the stamp
the run left, which is how a turned-down re-draft stays behind the context. This
is the same rule the source basis follows ([Block state and the decision record](block-state-and-decisions.md)):
one verdict re-stamps both halves, and it is the approval.

Reporting and enforcing are separate roles. The status report and the retrieval
note **report and never resolve**: what a moved context means for work already
written is a judgement, and neither is in a position to make it. The gate is the
enforcing half, and it fails a target rather than guessing what should replace
it.

Venues contribute their published refs to the framework's shared comparison.
Keeping this comparison in one place prevents inconsistent results when a
component is added.

### Impact: freshness before a change {#impact-freshness-before-a-change}

The comparison above runs after a change: it reports that governance moved.
**Impact** runs the same resolution before a change is made. For a proposed
change, it resolves the governing context of every collection, per target
language, twice: once over what the venue holds, and once over an in-memory
copy with the change applied. Both resolutions fold through the function the
producers stamp with and the staleness gate compares against, so the
fingerprint impact predicts is the one the gate computes after the change.

The answer lists the collections whose point, voice or fingerprint changes, with
their blocks. It counts the approvals whose governing basis matches the
fingerprint now and not the one after, which would fail the staleness gate. It
counts the approvals already stale and the ones that carry no basis, which the
gate reports and never fails. Re-drafting what would go stale is priced as
`kapi up --plan` prices pending work. The ledger is counted in one grouped
query by file, language and basis. Nothing is recorded, and the recipe file is
left as it was.

Three kinds of change are evaluated:

| Change | Applied to | Venues |
| --- | --- | --- |
| move a collection to another point | the recipe's copy | local |
| bind another voice where a profile, or `defaults.voice`, binds one | the recipe's copy | local |
| add a term rule (term, replacement, the profile it holds under, the language) | the term rules in memory, after the ones in force | local and server |

The server holds no recipe, so it answers a move or a voice change as not
evaluable and says why. A constraint change is a fourth kind, reserved until
constraints bind at points (#4054); every venue answers it as not evaluable.
Impact is one of the navigation questions of
[Context retrieval](retrieval.md#navigating-the-graph).

### Streams {#streams}

A ref belongs to a stream ([streams and previews](../server/streams-and-previews.md)), and the default stream is `"main"`, spelled in the
framework because the framework cannot reach the recipe vocabulary that also
spells it, with the two asserted equal where both are in scope. A project that
binds no venue has one stream and no ref, which is the ordinary local case: there
is nothing to be behind.

## Consequences {#consequences}

- Governance changes are observable without a round trip or a monotonic cursor.
- A writer can protect a governance write without blocking on content traffic,
  and a client that does not know about refs is not broken by them.
- A caller receives a notice when context it retrieved earlier has changed.
- Adding a component is a change in exactly two places, the struct and the
  comparison, because nothing else re-implements either.

## See also {#see-also}

- [Coordinates and governance](coordinates-and-governance.md): the
  governance point the staleness gate resolves at.
- [Block state and the decision record](block-state-and-decisions.md):
  the ledger and the checkout view the `decisions` component folds.
- [Context retrieval](retrieval.md): the answers that carry a
  staleness note.
- [Terms](terms.md): the terminology the `terms` component
  identifies.

## Implementation notes {#implementation-notes}

- [Checkout state](../../implementation/context/checkout-state.md#the-freshness-ref-and-its-cache): the ref struct, its cache and where the gate is in the code.

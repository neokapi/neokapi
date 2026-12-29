---
id: freshness
sidebar_position: 5
title: "Freshness and the composite ref"
description: "Architecture decision: each stream has one composite ref, made of a monotonic content position and three governance identity hashes. It measures how far the local copy is from the remote copy, on every axis at once, with compare-and-swap per component."
keywords: [freshness, composite ref, divergence, compare-and-swap, staleness, governance, neokapi, architecture decision]
---

# Freshness and the composite ref

## Summary {#summary}

For one synchronized stream, a **ref** measures how far the local copy is from
the remote copy, on every axis at once, in one place:

```
ref(stream) = { content: position, context: hash, terms: hash, decisions: hash }
```

The four components are values of two kinds. **Content** is a monotonic
position. Ahead and behind are meaningful for it, and an interrupted transfer
resumes from it. **Context**, **terms** and **decisions** are identity hashes.
They are compared for equality only.

Two unequal hashes have no order, so a ref never reports that one side is
newer. It reports that governance changed. A caller that can involve a person
handles the reconciliation.

## Context {#context}

Governance and content change for different reasons and at different rates.
Content changes continuously as work is merged. The governing context, the
terminology and the recorded decisions change only when a person makes a
decision. If one monotonic cursor tracked both, the two would be mixed up.
Ordinary content traffic would then look like a governance change, and a
writer unrelated to the governance would get a conflict that it cannot
resolve.

A second problem: a query result that reads a project's context is a snapshot
of a graph that other processes change. A caller keeps one result for the
length of a task. Without a freshness value, that caller cannot find out that
the data it read has changed since. The failure is silent, and the wording the
caller produces is only as good as the context it read at the start.

## Decision {#decision}

### The ref and its comparison {#one-ref-four-components-one-comparison}

A ref has four components: one position and three identity hashes
([the struct](../../implementation/context/checkout-state.md#the-freshness-ref-and-its-cache)).

- **`content`** is the position in the stream's ordered change feed. An
  advance moves it forward. If the new cursor is not ahead of the stored one,
  the advance does nothing. The transfer depends on this monotonicity: a
  resumable transfer resumes from the position. If a response contains no
  position, the caller passes on zero. Zero means *no position in this
  response*. It never means *rewind to the beginning*.
- **`context`** identifies the governing context: which collections the stream
  declares, the point of each, and the voice profile that governs it. A stream
  made from another also has the collections of that one. They are not part of
  its own identity, so a change on main never blocks a push to a branch.
- **`terms`** identifies the governed terminology that applies.
- **`decisions`** identifies the decisions this checkout has. These are all
  records with a review state, an established rung, a review hold,
  an assignee or a note. The source is the checkout's own view of the ledger.
  A decision recorded in another checkout of the project and one recorded
  here therefore both count
  ([Block state and the decision record](block-state-and-decisions.md)).
  A record that contains only the output for a unit (its target and the
  source it was written for) is left out. A producer writes one such record
  for every unit it drafts. A run on the server writes thousands of them
  between a client's pull and its push, and none of them is a decision that
  the client missed.

`ref.Compare(local, remote)` compares two refs. It returns a divergence with
one result per component:

| Status | Meaning |
| --- | --- |
| `unknown` | one side has no value; no comparison is possible |
| `current` | both sides have the same value |
| `behind` / `ahead` | the position trails or leads |
| `moved` | two identities differ; a hash shows no more than that |

The divergence lists the governance components that changed. It never
includes the position. The position changes in the normal course of content
traffic, and reporting that as a governance change would bring back the
mix-up this design prevents. The divergence is current when nothing
diverged. It treats `unknown` as a missing value, and not as a difference.

The **zero ref contains no information**. It has position zero and three
empty identities. A side that has never synchronized has the zero ref. An
empty identity compares as `unknown`, not as different. A missing ref
therefore costs one round trip and never produces a wrong result.

### Hash functions {#there-is-one-definition-of-each-hash}

There are exactly two functions:

- **`ref.Fold(map[string]string)`** combines a set of named identity hashes
  into one component hash. It writes the names in sorted order, each with its
  hash, and hashes the result with SHA-256.
- **`ref.Identity(fields ...string)`** hashes an ordered list of fields into
  the identity of one member of such a set. It writes the fields in the given
  order, separated by NUL, and hashes the result with SHA-256. The separator
  prevents a member with fields `("ab", "c")` from having the same hash as a
  member with fields `("a", "bc")`. Without it, a rename in one field could
  look like no change at all.

Both sides of a protocol use these functions over their own view of the same
set, and compare the results. A second fold function with a different byte
layout would make two correct sides disagree permanently and without any
error. For that reason there is only one.

**Voice has no component of its own.** A voice profile is part of the
governance at a point. It is therefore folded into the `context` identity
together with the collections and their coordinates. When a surface reports why
a fingerprint changed, it compares the parts. A changed profile
identity or revision means `context`. Any other change means `terms`.

### Compare-and-swap per component {#compare-and-swap-per-component}

A writer asserts only the component it owns. The assertion contains the
component and the expected value. If the stored value differs, the write is a
conflict. Ordinary content traffic changes only the position, so it cannot
cause a governance conflict for an unrelated writer. The same rule applies
inside the decisions component. A push asserts it only when the records in
the push include a decision. Records that contain only output are merged by
record time. A conflict is shown as an instruction. It states the component
that changed, the expected value, the found value, and that retrying the same
write will not resolve it.

An **empty expectation asserts nothing and always succeeds**. This keeps the
mechanism additive. A client built before refs existed sends no assertion and
writes as it always did. A client that sends an assertion is protected against
the writes of others that it has not read. The framework provides the primitive.
The protocol that sends refs between two sides enforces the assertion.

### Storage of the observed ref {#the-observed-ref-lives-on-disk-not-on-the-wire}

The checkout stores the server URL and project it contacted. For each
stream it keeps three kinds of information.

- The **content cursor** records how far the checkout consumed the change
  feed.
- The **ledger position** records how far it read the server's decisions.
  Only the server interprets this position. After a restore, the server can
  return a lower value.
- The **governance identities** describe what the server published. The
  decisions identity shows whether decisions changed. It does not show which
  rows the server must send next.

A [live pull](../server/push-and-pull.md#the-pull) saves progress after it
writes the translations and records the decisions, or keeps the work for
the next pull. Restarting from the beginning of the content feed also
requests the whole ledger. If a page supplies no ledger position, the next
pull reads the whole ledger again. Repeated delivery leaves a decision the
checkout already has in place.

The [cache](../../implementation/context/checkout-state.md#resuming-a-live-pull)
is disposable. A different destination invalidates all its observations.
Replacing the checkout's project store invalidates the two consumed
positions for every stream. A new store could otherwise skip decisions
that only the previous store had received. Governance identities survive a
store replacement because they describe the same destination. A forced
pull resets the two positions for the selected stream alone.

There are two separate readers. Every component that **writes** uses the
destination-keyed reader. `LoadObserved` reads the cache for **reporting**,
whatever destination wrote it. It is for a caller that reports what the
project last observed and does not need the destination bound in `kapi.yaml`.
No write depends on the result of `LoadObserved`. A report with the wrong
destination can be corrected. A write against the wrong destination would
apply a position from one change feed to another.

The ref is stored on disk and is not fetched for each query. This has two
intended consequences:

- **A retrieval needs no round trip.** A caller uses this read path many times
  within one task. A network call for each read would add latency to every
  query, only to produce a note that nobody waits for. The transport refreshes
  the cache at the interval it already runs at.
- **The staleness baseline is per process, and every read updates it.** The
  first result reports nothing, because there is no earlier read to compare
  with. A change is reported once, in the first result after the change. It is
  not repeated in every later result, because people and agents learn to ignore
  a note that never goes away.

### Consumers {#three-consumers-one-comparison}

The framework makes the comparison once. Each surface displays the result:

| Surface | What it does with the ref |
| --- | --- |
| `kapi status` | the **governance axis** of the report: the ref this project observed, compared with the ref its server publishes now. The content axis is the coverage grid beside it. |
| Retrieval results | a **staleness note** on the result, listing the governance components that changed since this process last read. No note for a project that has never observed governance, because a position with no identities is not a valid baseline. |
| `kapi check` | the **staleness gate**, in the default gate set and in `--ship`. A run records each target it wrote as the flow's `content.edit`, with the producer's origin as the transition's producer in the block history ([the context store and graph](context-store-and-graph.md#edits-are-recorded-as-content-edit)). The gate takes a decision's **governing basis**, or, for an undecided target, the producer's stamp from the flow's last write. It compares that value with the context that applies at the file's governance point. The same resolver computes the fingerprint that a decision records as `governingFingerprint` ([Block state and the decision record](block-state-and-decisions.md)). A decision and a produced target are therefore checked against one definition of the applicable context. |

Two properties of the gate matter. First, it runs at the file's governance
point, so a per-file `channel:` override
([Coordinates and governance](coordinates-and-governance.md)) is applied and
not averaged away. Second, an **unstamped target is reported as information
and never fails**. A target produced before fingerprints were stamped is not
evidence of staleness. If the gate failed on such targets, it would be
useless on the projects that most need to adopt it.

The governing basis is the fingerprint recorded with an **approval**. Without
an approval, it is the producer's own stamp. When a reviewer approves under
the current context, the project accepts the wording under that context. The
approval is more recent than the run that drafted the text, so the unit
passes the gate without being produced again. A rejection records no basis.
The gate then reads the stamp from the run, so a rejected re-draft stays
behind the context. The source basis follows the same rule
([Block state and the decision record](block-state-and-decisions.md)): an
approval re-stamps both halves.

Reporting and enforcing are separate roles. The status report and the
retrieval note **report and never resolve**. What a changed context means for
work already written requires judgement, and neither component can make that
judgement. The gate enforces. It fails a target and does not try to guess its
replacement.

Servers add their published refs to the framework's shared comparison. With
the comparison in one place, results stay consistent when a component is
added.

### The part of a voice for one language {#the-voice-of-a-language}

A voice profile can have an override for the language of a translation
([Voice profiles](voice-profiles.md#patterns-of-a-language)). The context of a
target includes the override of its own locale and no other, so a change to the
German part of a voice changes the fingerprint of the German translations only.

A target's origin contains the locale that its voice was resolved for
(`Origin.VoiceLocale`). A target without this field was made by a version that
did not apply the override. Its stamp is compared with the context as that
version computed it, so the target stays current, and a run reuses it with the
stamp it has. A target with the field is compared with the full context. When
the override is added or changed later, such a target becomes stale like any
other. An approval and a version in the content memory have no such field, so
the gate accepts both contexts for them.

### Words that a region takes from its language {#words-of-the-language}

A term of `fr` applies in `fr-CA` while the concept has no term for `fr-CA`
([Regions of a language](terms.md#regions)). A context therefore has two
fingerprints at such a point. One covers every rule, and a new draft is stamped
with it. The other leaves out the rules with a word of a language beneath the
source or the target. The gate accepts either one, and so do impact analysis and
the reuse of a stored draft.

A translation that was made or approved before such a word applied is then
current. The terms gate reports the missing word, and a person decides what to
do. A new term recorded for `fr-CA` itself changes both fingerprints, so the
translations of the texts it applies to are stale.

### Impact analysis {#impact-freshness-before-a-change}

The comparison above runs after a change and reports that governance changed.
**Impact** runs the same resolution before a change is made. For a proposed
change, it resolves the governing context of every collection, per target
language, twice. It resolves once over the server's current data and once over
an in-memory copy with the change applied. Both resolutions use the same fold
function that producers stamp with and that the staleness gate compares
against. The fingerprint that impact predicts is therefore the one the gate
computes after the change.

The result lists the collections whose point, voice or fingerprint changes,
with their blocks. It counts the approvals whose governing basis matches the
current fingerprint and not the future one. These would fail the staleness
gate. It also counts the approvals that are already stale and the ones with
no basis. The gate reports these and never fails them. The cost of
re-drafting what would become stale is estimated in the same way that
`kapi up --plan` estimates pending work. One grouped query counts the ledger
by file, language and basis. Nothing is recorded, and `kapi.yaml` is not
changed.

Impact can preview a collection move, a voice binding or a new term rule.
For example, before preferring a different German term, you can see how
many current approvals would become stale under the new rule. A rule can
apply to one profile or target language.

A checkout evaluates all three changes against its `kapi.yaml`. A hosted
project can do the same when it has a governance document and an
operation log. Without those inputs, the server can still evaluate a term
rule against the stores it has. A move or a voice change then returns
a reason why it cannot be evaluated.

Current constraints contribute to a point's governing fingerprint.
Previewing a change to a constraint itself is unsupported. An
[impact result](../../implementation/context/context-graph.md#navigation-over-the-graph)
distinguishes an unsupported change from one that would affect no approvals.

### Streams {#streams}

A ref belongs to a stream
([streams and previews](../server/streams-and-previews.md)). The default
stream is `"main"`. The framework defines this value itself, because it cannot
import the `kapi.yaml` vocabulary that also defines it. Where both are in scope, a
check asserts that they are equal. A project with no server has one stream and
no ref. This is the ordinary local case: there is nothing to be behind.

## Consequences {#consequences}

- Governance changes are visible without a round trip or a monotonic cursor.
- A writer can protect a governance write without being blocked by content
  traffic. A client that does not support refs keeps working.
- A caller receives a notice when context it retrieved earlier has changed.
- Adding a component requires changes in exactly two places, the struct and
  the comparison, because no other code re-implements either.

## See also {#see-also}

- [Coordinates and governance](coordinates-and-governance.md): the
  governance point where the staleness gate resolves.
- [Block state and the decision record](block-state-and-decisions.md):
  the ledger and the checkout view that the `decisions` component folds.
- [Context retrieval](retrieval.md): the results that include a
  staleness note.
- [Terms](terms.md): the terminology that the `terms` component
  identifies.

## Implementation notes {#implementation-notes}

- [Checkout state](../../implementation/context/checkout-state.md#the-freshness-ref-and-its-cache): the ref struct, its cache and the location of the gate in the code.

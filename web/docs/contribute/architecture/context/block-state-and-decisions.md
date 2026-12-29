---
id: block-state-and-decisions
sidebar_position: 4
title: "Block state and the decision record"
description: "Architecture decision: a project's authored block state (approvals, rejections, review holds, notes) is stored in an append-only, content-addressed decision ledger in core/state, a projection of the workspace's operation log. Each decision is bound to its pairing: the revisions of the translation and of its source. Staleness is derived on every read. The .kapi/state/ shards store one checkout's view as text."
keywords: [project state, decision ledger, core/state, review, approval, update loop, append-only, content-addressed, revision, basis, staleness, decision context, architecture decision, neokapi]
---

import { AxisLadderDiagram } from "@neokapi/docs-shared";

# Block state and the decision record

## Summary {#summary}

A kapi project has three kinds of information. The **project manifest** is
configuration and the **files** are the deliverable. Between them is the
project's **work**, which has two parts:

- **Derived state**: parsed content, coverage, and the ladder rungs that
  follow from content alone. If you delete it and run again, kapi reproduces
  it.
- **Authored block state**: a person approves a translation, rejects it,
  holds a block for review, assigns it, or writes a note about it. No process
  can derive this, so kapi stores it.

The framework stores authored block state in a **decision ledger**. The ledger
is append-only and content-addressed. It is in the project's context store
([the context store and graph](context-store-and-graph.md)) and is a
projection of the workspace's operation log. A decision is bound to the
**pairing** it was made about: the translation and the source it renders. A
decision stops applying as soon as either half changes. It applies again if
the pairing returns. The shards under `.kapi/state/` store one checkout's view
of the ledger as reviewable text.

The end-user view of the ladders, the gates and the review queue is in
[The kapi loop](/kapi/convergence) and [the project store](/kapi/project-store).

## Context {#context}

The update loop grades every `(block, locale)` on a target ladder and every block
on a source ladder:

<AxisLadderDiagram
  rungs={[
    { grade: "derived", name: "draft", gloss: "a target exists, or a stale one" },
    { grade: "derived", name: "translated", gloss: "a target renders this source" },
    { grade: "authored", name: "established", gloss: "a person approved this pairing" },
  ]}
  caption="The target ladder. The lower rungs follow from content. The top rung is a decision. User surfaces show established as approved."
/>

The lower rungs follow from content. An absent target is below the ladder, and
so is the original text that a written file contains where a run had no
translation. The original text counts as a translation when a decision or a
tool's stamp is recorded for it, when a term keeps it, when the target is a
variety of the source language, or when one file contains every language. Any
other present target is at least
*translated*. Present source is *written*. A person
reviewing *this exact translation* and accepting it is an action, and kapi has
to store it. One rung records this. Its stored value is `established`. User
surfaces show it as **approved**, because *established* is also the status of
a kept rule ([Context operations](context-operations.md)).

The source ladder gates the loop in the same way that the target ladder gates
shipping. Source below `defaults.translate_after` (*written* by default) is
blocked and not translated
([The kapi loop, source first](/kapi/convergence#source-first)). A source with a
finding that fails is blocked at every level but `none`: the source checks, and the
word rules and the voice at the block's place, on a checkout as on the server. A
finding on the source counts on the source alone and not on its translations. A
source whose rules cannot be read is blocked until they can.

The content memory ([Content memory](content-memory.md)) is keyed by content.
It records whether a string has been translated before. Block state records
whether a person has approved this block's translation. The two have different
keys and lifecycles, so the content memory never stores a review outcome. An
approved pair may also be added to the content memory for reuse.

## Decision {#decision}

### State kinds and storage locations {#three-kinds-of-state-three-homes}

| Kind | Examples | Home | Authoritative |
| --- | --- | --- | --- |
| Derived | parsed blocks, coverage, rungs content determines, a producer's overlays | the checkout's `work/` | no: rebuilt |
| Authored block state | approvals, rejections, review holds, assignees, notes | the decision ledger in the context store | yes |
| A withheld locale's drafts | translations whose files a gate withholds | the workspace home in the context store ([the context store and graph](context-store-and-graph.md#the-workspace-home)) | yes, until a delivery writes the files |

A decision is durable in the ledger as soon as it is recorded. Every checkout
of the project reads it from there. A decision on a withheld draft is bound
to the revision stored in the workspace home. A decision on a delivered
translation is bound to the revision stored in its file. One language of a
document can have blocks of both kinds, and the
[place of each block](context-store-and-graph.md#the-workspace-home) determines
which revision a decision names.

### Ledger entries and content addressing {#the-ledger-holds-decisions-addressed-by-content}

Each entry is a decision record with its actor, origin and moment. An entry
counts as a decision when it contains a review state, a rung above translated,
a review hold, an assignee, a note, or an agent's pre-review. The store
rejects any other entry. The block history records what a producer made and
from which source
([the context store and graph](context-store-and-graph.md#edits-are-recorded-as-content-edit)).
A decision records that a person accepts a pairing. The block history records
how the text in it was produced.

An entry's address is the SHA-256 of the record, the actor and the withdrawal
flag. Two parties that make the same decision about the same pairing write the
same entry. Reading the shards in, pulling a server's ledger twice, or
replaying a feed therefore leaves the ledger unchanged. Updates and
withdrawals are new entries.

### Ledger as a projection of the operation log {#the-ledger-is-a-projection-of-the-operation-log}

In a workspace, every ledger write is first a `decision.record` operation and
then a row
([the context store and graph](context-store-and-graph.md#the-stores-are-projections-of-the-log)).
The ledger's `WorkStore` writes through a journal that the host binds to the
op-log projector. The operation's address includes the entry's own address,
so one decision recorded on two machines whose logs merge is one operation.
`kapi store rebuild` rebuilds the ledger with the other stores. A second
machine receives the decisions by merging the log. Each checkout's view of the
ledger is read from that checkout's files and stays out of the log.

A decision that a pull reads from a server's ledger (origin `venue`) is also a
`decision.record` operation, so a rebuild replays it. The operation is
recorded as received, and no push sends it. The same applies to the other
writes a pull makes from what the server sent: the translations it writes to
files and the terms it copies. The server already has them, and a push sends
only what was decided and written in the checkout. A pusher who may not decide
can push content after a pull of a project whose ledger contains decisions.

### Document keys in the log {#document-keys-are-recorded-in-the-log}

A decision is filed under its document's key, so every checkout must give a
document the same key. Each document that a checkout resolves is recorded as a
`document.adopt` operation. The operation contains the key, the path the
document was read at, and its content at that path. When a checkout reads a
document for the first time, it reuses the key the project already has for
it, matched by path or by content. It creates a new key only when no match
exists. A file that moves keeps its decisions. A fresh checkout assigns the
correct key to a renamed document before its first extraction. The matching
rules are in
[Note: Decision ledger](../../implementation/context/decision-ledger.md#adopting-document-keys).

### Block keys and pairing binding {#unit-state-is-unit-keyed-and-bound-to-the-pairing-it-blessed}

State is keyed by the **block**: `(document, block identity, variant)`. The
variant is an edition key: the locale plus any further qualification. The
document is part of the key because a block id is unique only inside its
document. Prose readers assign block ids by position, so every page of a
collection has an `h` and a `p`. The document key is durable. The path is used
only when the project has no key for the document.

A decision is about a **pairing**: this rendering of this source. Each record
therefore stores both halves. One definition, shared by every party, computes
them:

- `revision`: the revision of the approved translation, which covers inline
  codes and their attributes;
- `basis`: the revision of the source wording that the translation was
  approved for;
- `targetHash` and `contentHash`: the content hashes of the two halves. An
  entry recorded before revisions existed has only these.

A lookup returns the decision for the source and translation in a checkout.
Different translations of a block have separate entries. Checkouts with
identical source and translation share one decision, on any branch. Each
checkout keeps a derived view of its current pairings. A branch switch
rebuilds the view and leaves the ledger unchanged.

A record is **stale** when either half differs from the project's current
content. Staleness is **derived on every read and never stored**. A decision
is history. A source edit changes only whether the record still matches the
project. Coverage, the review queue, the ship gate and the plan of the update loop
demote a stale record when they read it. A restored source therefore matches
the recorded decision again, with no new review. A stale block counts as
`draft` and keeps its scope from shipping, whether or not a ship gate applies.
A block that already has a translation of the current source counts as
`translated`: only the decision on the translation before it is stale. It
keeps its scope from shipping in the same way until a person decides again.

A translation without a decision is graded by the write that left it. A
translation that somebody edited outside kapi has no basis. It is stale once its
block has another source than the one a read found beside the edit. When kapi
finds the edit after the source changed, nothing on record shows which of the two
came first, so the translation is not stale. The edit stays in the file all the
same, except where no record shows which block it belongs to.

A translation can also have nothing on record, because somebody made it before
the project used kapi, or beside it. When a run first reads such a translation, the
checkout keeps a **first record**: the block, the source beside the translation,
and the translation, each by its hash
([the context store and graph](context-store-and-graph.md#edits-are-recorded-as-content-edit)).
The next reads compare the file with it:

| Compared with the first record | Result |
| --- | --- |
| The same source and translation | Nothing |
| Another translation | The next run makes a new first record from the file |
| Another source beside the same translation | The block waits for a person |

The third case is a **mark**, and not a stale record. Nothing shows that the
translation was made from the earlier source, only that it was beside it. The
block keeps its rung and withholds nothing. `kapi status` counts it, review
shows the earlier source beside the present one, and `kapi check --ship` reports it
without failing. The content memory gets no pair for it.

- A first run marks nothing, however many translations the project has.
- A run that recycles the same words leaves a translation the work of whoever made
  it. Only a run that wrote other words is the author of a translation. In a
  checkout without the record of that run, its draft has the status of any other
  translation without a record, and waits for a person too.
- A copy of the source is no translation. A run writes one into the file for a block
  that it has no translation for, and a file from before kapi can have one. Its first
  record shows the source it is a copy of, so a run drafts the block also when the
  source changed since. In a variety of the source language, such as British English
  for American English, the copy is a translation, and the third case applies.
- A pair that only the place in the file shows gets no first record.
- A first record is no operation of the log, so another checkout does not have it.

**The rule applies to each flow.** A step that drafts, with a model or a machine
translation engine, leaves a translation that a person approved or that somebody
made, also in a flow that has no recycle step or lets the drafting step translate
every block. The guards of a recycled translation apply: one that lost a
placeholder or breaks a term rule is drafted again. A step that changes
translations for another purpose, such as a script, gets these like any other. A
drafting tool that runs alone on a file (`kapi exec translate`) translates every
block.

A record with no basis has no information about its source. It is therefore
**unknown** and not stale. It keeps its rung, and `kapi status` counts it.

A record can also have no translation, neither its revision nor its hash. An
approval of this kind approves nothing. A rejection of this kind withholds the
translation that is there until somebody writes another one or decides again.

The grading rules, the source revisions accepted under each reader's key and the
three ship states are in
[Note: Decision ledger](../../implementation/context/decision-ledger.md#the-two-halves-of-the-pairing).

### Decisions that follow their text {#a-decision-stays-with-its-text}

When the format gives a block no key, the name of the block comes from its
position. A paragraph added at the top of a page therefore renames every block
below it. A decision stays with the text it was made about:

- kapi matches the records of a document with its blocks for the whole
  document at once, by source and translation together, inline codes included.
  Each record goes to one block at most. Equal pairs are matched by their order
  in the document.
- The match only finds the block that a record is about. The record is then
  graded against that block, so a text whose source or translation changed is
  stale there. A rejection follows its text in the same way as an approval.
- **A read records nothing.** `kapi status` and `kapi check` derive the match.
  A run, a push, a pull, a new decision and a new translation of an equal text file
  the records under the new names. Each keeps its person, its time and its verdict.
- Equal texts with equal translations can have different verdicts. Their order
  in the document distinguishes them, and the texts that occur once show where
  each group of equal texts is. A paragraph added above a group changes nothing.
- When the number of blocks with equal text in one place changes, there is no way to tell
  which of them was added or deleted. If all of them had the same verdict, it
  applies to as many blocks as had it, and one more block has none. If the
  verdicts differ, or only some of the blocks had one, none applies. kapi lists
  each of these decisions, and the blocks wait for a reviewer.
- When one of the equal texts is written anew, its decision stays in the ledger, and
  the text counts as not reviewed. The decision never passes to a text that still has
  the old words, and putting the old words back doesn't bring it back by itself.
- The server matches equal texts by the same rule when it receives a push, when
  it reads a file itself and when it writes a translation into a repository. The
  number of approvals of a text never grows, and no verdict turns into another
  one.
- A record never takes the place of a decision on another text. The new name of a
  text can be the old name of an equal text with the same translation. When the
  checkout has both texts, each keeps its own decision, with its person and time.
  When it doesn't have the other text any more, the decision under that name can
  be about either text. If the two verdicts are the same, it applies.
  If they differ, the text has no verdict and waits for a reviewer, and kapi
  reports the decision it lost.
- A decision applies to its own text in every checkout, whatever name the text
  has there. kapi files it where the earlier decision on that text is. When the
  name has a decision on an equal text, kapi files the new one beside it.
- Two decisions on the same words and translation can be about one text or about
  two equal ones, and sometimes the records do not show which. If the verdicts
  are the same, both texts have it. If they differ, neither applies in the other
  checkout. The text waits for a reviewer there, and the next run reports the
  decision it lost. An approval never takes the place of a rejection in this
  way.
- All of this applies to the checkouts of one workspace. People on two
  machines can decide on equal texts with the same translation before either
  machine has the other's context. When the logs come together, a decision
  applies to the text that has its key, which can be the other equal text, and
  the later decision wins.
- A text also loses its decision when the workspace doesn't have it any more.
  The next run reports it.
- A translation that kapi writes leaves the verdicts of equal texts on their texts.
  When somebody types one into the translated file, only its place shows which
  text it belongs to. If the equal texts then move and their verdicts differ,
  none applies, and kapi reports them.
- A later rejection or withdrawal also reaches the names a decision had
  before, so it also applies in a checkout that still uses an old name. The same
  applies to a rejection that comes in with a snapshot under a name that has the
  decision.

A translated file has the shape its source had when kapi wrote it. Coverage,
checks and review pair its blocks with the source that each translation was
made from:

- A bilingual file states its source text itself.
- In a format where each text has a key of its own, such as a JSON catalog,
  a translation belongs to the text with the same key. The items of a list have
  no such key.
- Everywhere else the project's records state the source of each translation. A
  block without a record is paired by its position.

**A guessed pair never enters the content memory.** Where the source has more or
fewer blocks than the translated file and no record shows which translation
belongs to which text, the pair by position is good enough to show. The content
memory does not store it, and the run reports how many pairs it left out.

**A file in an earlier shape is written again.** A translated file can still
have a text that its source lost, or its texts in another order, while every
text of the source is translated and approved. `kapi up` writes such a file
again, `kapi status` lists it, and its scope is withheld until then.

The matching steps are in
[Note: Decision ledger](../../implementation/context/decision-ledger.md#following-a-text).

### Stale and rejected blocks as work {#stale-and-rejected-blocks-are-work}

A block is stale when its translation was made from a source that has changed
since: the source in the decision, or, for a translation without a decision, the
source in the record of its write. It makes no difference whether a run, a
person or an agent wrote it.

A stale block is pending work on any scope. The author of the translation
determines whose work it is:

| Author | Work for | What happens |
| --- | --- | --- |
| A run | The next run | The fan-out handles the block like a missing translation, and `kapi up --plan` includes it in the cost estimate |
| A person or an agent, through kapi or in the file | A person | The block stays marked. No run and no merge replaces the wording, whatever steps the flow has. The plan counts the block apart from the work of the run |
| Unknown: the translation has only a first record | A person | The same, and the scope can ship |

An approval does not make a run the author of an edit, or a person the author of
a draft. So an approved edit stays, and an approved draft is drafted again. An
approved translation without a record of its write counts as an edit, because the
record does not show that a run wrote it. The mark of an edit ends when somebody
writes another translation or approves this one for the present source, when
the earlier source is back, or when a person asks for a new draft. The draft that
a person asks for replaces the edit. An edit that a reviewer rejected is no longer
kept, and the next run drafts the block.

A block that waits for a person is no reason for a run to work on a language. In a
scope with no gate, the run then drafts nothing and the scope stays withheld.

A server follows the same rule. It reads the author from the record on the
translation. When a checkout sends the same wording back without a record, the
server keeps its own. A stale translation without a recorded author is drafted
again, because an imported file gives no author.

A loop writes drafts and never records a decision. After a re-draft, the block
stays in the review worklist and its scope stays withheld until a person reviews
the new pairing. Each side, local and remote, records what it last drafted
against. Locally, the content memory absorbs the re-draft. A server stores a
draft mark beside the decision. A decided block is therefore re-drafted once per
source change, and the run brings the project up to date.

**A rejection is work regardless of the basis.** A reviewer who rejects a
translation of the current source changes neither half of the pairing. kapi
therefore reads the verdict beside the basis: a rejected block needs one draft
after the rejection. Until then it is work for the run and not for a reviewer. If
a pass reproduces the rejected wording, the block is still not
delivered, and it waits for a reviewer again.

**Only an approval updates the basis.** An approval records the source the
reviewer saw and the governing fingerprint in force, so the block is current
on both axes. An approval of a stale translation therefore includes the revision
of the current source, and the change service rejects one without it
([The change contract](../engine/the-change-contract.md)). An approval of many
translations at once leaves the stale ones out. A rejection or a withdrawal keeps the basis that the last
approval or the producing run recorded. Where neither recorded one, a rejection
records the source that the reviewer saw.

The counts are grouped by what each block waits for: stale awaiting a draft,
stale awaiting a person (a new draft to review, which is also counted on its
own, or an edit to bring up to date),
and rejected awaiting a draft. The counters, the plan's
pricing and the record absorber's rule for a pairing that conflicts with the
record are in
[Note: Decision ledger](../../implementation/context/decision-ledger.md#stale-and-rejected-blocks-as-work).

### Governing fingerprint {#what-governed-the-decision}

A record also stores `governingFingerprint`. This is the fingerprint of the
voice guidance, the term rules, the surface guidance and the slot limits
([Coordinates and governance](coordinates-and-governance.md#what-governance-binds))
that apply at the block's governance point for its locale
([Freshness and the composite ref](freshness.md)). Every translation producer
stamps the same value on a target's origin. One function (`GovernanceContext`)
computes it, so decisions and produced targets are compared against one
definition of the context. An origin also contains the locale that the voice was
resolved for, because the voice can have a part for the target's language
([Freshness](freshness.md#the-voice-of-a-language)). The locale describes the
stamp. It is in no revision and in no content or transfer hash.

When a person records a decision, kapi resolves the context at that location
and stores it beside the verdict. The same verdict on the same pairing under a
changed context is a new decision. The fingerprint is independent of the
block's `contextHash`, which identifies *which block* this is. Most delivered
formats contain only strings, so the record is the durable store of the
governance that applied to a translation.

### Decision context {#decision-context}

Every decision has an instant, and every earlier change to the context is an
operation in the log. The **decision context** of a record is the context
that applied at the decision's block and locale at that instant. kapi
reconstructs it by folding the operation log up to the decision, in the same
way as the projector, and shows it beside the current context. It shows what
the reviewer saw and what has changed since. The fingerprint in the record
verifies the reconstruction. It is one of the navigation queries of
[Context retrieval](retrieval.md#navigating-the-graph).

### Decision actors {#who-decides}

Every decision is a `decide` operation sent to the change service
([the change contract](../engine/the-change-contract.md)) from the CLI, the
desktop, MCP or a server. An agent never records a decision. The service
rejects any `decide` from an agent other than `prereview`, with
`not_permitted`. An agent's pre-review is an advisory score with findings. It
is bound to the translation it evaluated, so an edit invalidates it. It never
moves a block on the ladder.

Every write goes through one function, the ledger's `Policy`. The function
receives the pairing, the actor, the origin and the context that applies
there. The default records everything, so in a single-person project every
decision belongs to that person. Restricting an actor class is a change to
that one function. For this reason, every entry stores the actor and the
origin.

### Server authority {#a-venue-is-authoritative-for-what-it-accepts}

A connected server enforces its own review policy. A push sends the whole
record. The server keeps the entries it accepts and reports the ones it
rejects. The project records the server's response, with the server as the
entry's origin. Both ends then compute the same record, so the decisions
component of the freshness ref ([Freshness and the composite ref](freshness.md))
matches again, and the next push has nothing to send. A server identifies a
pairing by revision only. The details are in
[Note: Decision ledger](../../implementation/context/decision-ledger.md#a-venue-answers-a-pushed-record).

### Shards and the log {#the-shards-are-a-view-the-log-is-the-record}

The project records a decision in its ledger as soon as someone makes it.
Checkouts in the same local workspace share that ledger. Each checkout
has its own view of the source and translation pairs in use.

A team can keep a snapshot of one view under `.kapi/state/`, with one file
per document and one line per block. Opening a checkout leaves those files
alone. Use `kapi store import` to bring a snapshot into the ledger. To move
the project's history between machines, use a context backend or a
`.kpz` file from `kapi store export`. See the
[decision ledger note](../../implementation/context/decision-ledger.md#the-shards)
for the read and write paths.

### Reasons for a project-local record {#why-a-project-keeps-its-own-record-whatever-else-exists}

A hosted layer can coordinate review around the record, with concurrent
reviewers, assignment and queues. The project's own record has properties
that a live service cannot provide:

- **kapi runs on its own.** A plain kapi project comes up to date with no service.
- **A reviewer can see which approvals still apply.** Changing the source
  can make an approval stale. Switching back to a matching pair lets the
  checkout use that approval again.
- **History survives a branch switch.** Checking out an old commit restores
  the files at that commit. The ledger still includes later decisions, even
  for a source and translation that appear in the old files.
- **Redaction stays intact.** Content withheld from a destination
  ([Redaction and clearance](redaction.md)) never passes through that
  destination for block state.

The ledger, a checkout's view and the update loop model (the ladder types and
rung helpers) are framework packages, so every surface computes the same
rungs. The orchestration that reads files stays with its IO code.

## Consequences {#consequences}

- **A decision cannot silently apply to changed text.** Block keys and pairing
  binding ensure this. The graph's `blesses` edge stores the same pairing, so
  finding the decision that covers a block, and its basis, is a lookup and a
  traversal.
- **Edits and decisions are two records**: the block history and the ledger.
- **Worktrees and clones share decisions** through the context store and the
  log.
- **Approvals use one operation**: a `decide` operation, bound to the revision
  the person read. The desktop and the CLI use the same path.
- **Coverage is derived from the ledger plus the target files**, never from
  content-memory properties.
- **Exchange formats and packages include state**, so a hand-off keeps it.
- **Storage locations are independent of governance bindings.** The project
  layout fixes the shards' location. The workspace fixes the ledger's
  database.

## See also {#see-also}

- [The context store and graph](context-store-and-graph.md): the
  store that contains the ledger, and the `blesses` edge.
- [Freshness and the composite ref](freshness.md): the governing
  basis and the staleness gate.
- [Content memory](content-memory.md): the recycle corpus.
- [Bilingual Format Interop](../multilingual/bilingual-interop.md):
  the exchange that moves state across a hand-off.

## Implementation notes {#implementation-notes}

- [Decision ledger](../../implementation/context/decision-ledger.md): addressing, adoption, grading, counts and the server protocol.

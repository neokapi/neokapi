---
id: context-operations
sidebar_position: 11
title: "Context operations"
description: "Architecture decision: every change to a project's context is an appended operation with an actor, a subject, evidence and the governance in force when it was made. Checks report suggestions and never fail on one. When a person keeps a suggestion, kapi writes the rule into the store that checks read."
keywords: [context operations, suggestion, note, review, keep, drop, withdraw, contested, reset, widen, narrow, attest, evidence, policy, actor, operation log, lifetime window, as-of fold, context atlas, architecture decision, neokapi]
---

import { CycleDiagram } from "@neokapi/docs-shared";

# Context operations

## Summary {#summary}

Every change to a project's context is an **operation**. An operation has an
actor, a kind, a subject, the evidence behind it, the governance in force when
it was made, and a timestamp. Operations are appended to the workspace's
operation log ([the context store and graph](context-store-and-graph.md)) and
are never edited. A status change is a new operation that references the
earlier one.

A suggested rule takes effect immediately as **advice**: checks report it and
never fail on it. A suggestion becomes **established** when a person keeps it.
It also becomes established when a person's signal supports it and no open
evidence contradicts it. An established rule fails a check unless it is marked
advisory. kapi writes it into a store that checks already read: the terms
store or the content memory.

One policy function, `contextop.PersonDecides`, sets which actor may record
which operation. An agent or a tool may observe, record a correction, and
withdraw its own suggestion in the session that recorded it. Only a person
keeps, edits, drops, imports, widens, attests or resets.

## Context {#context}

Projects accumulate context through observations and corrections made during
ordinary writing work. Agents can propose rules with evidence. People review
those proposals before checks enforce them.

<CycleDiagram
  steps={[
    { label: "Note", sub: "a fact or a term, with evidence" },
    { label: "Suggest", sub: "advice reported by checks" },
    { label: "Review", sub: "a person keeps the rule" },
    { label: "Enforce", sub: "kapi check" },
    { label: "Note a change", sub: "what a person rewrote" },
  ]}
  caption="Notes about consistent wording in the files, and changes a person made, become suggestions. A person keeps a suggestion in review before checks enforce it."
/>

A suggestion must not fail a build before review. Every operation must be
attributable and reversible. The design follows the unit-decision model of
[Block state and the decision record](block-state-and-decisions.md): an
append-only ledger, and one policy function for every writer.

## Decision {#decision}

### Operations {#an-operation-is-the-unit}

`contextop.Record` is one recorded change
([fields](../../implementation/context/context-operations.md#the-record)).
A reader can display the actor, subject, evidence and status without
opening a workspace or linking a database driver. The ledger owns
admission and derives status by replaying operations. A client cannot
establish a rule by supplying a status on a record.

The kinds persist as `context.<kind>` and fall into three groups.

- **Kinds with a subject.** `observe` records something noticed: a note in
  prose, or a term rule stated as the form to use and the forms to avoid. A
  term rule may state only one of the two: a word to write, or a word to avoid.
  `correct` records a change of wording at a location, and may include the
  rule it implies. `import` (a context file a person read in) and `edit` (a
  rule or a voice profile a person wrote directly) are established from the
  start.
- **Kinds that act on another operation.** `keep`, `drop`, `withdraw` and
  `widen` record the outcome for that operation. `reset` rewinds to a point
  in the log ([below](#a-reset-goes-back-to-an-earlier-point)). `signal`
  records evidence. `establish` records that settling established a
  suggestion ([below](#suggestions-settle-by-evidence)). `attest` records that
  a person read one item at one revision. It changes nothing in force. A
  server's separation-of-duties review reads it.
- **`check`** records one run of an assistant's hook checks. It stays on the
  machine that recorded it and changes no stored context
  ([Check runs](../../implementation/context/context-operations.md#check-runs)).

`contextop.Ledger` derives each subject's status by replaying the log in order:

| Status | What it means | Checks |
| --- | --- | --- |
| `suggested` | no operation has acted on it | report |
| `established` | a person kept, imported or wrote it, or a person's signal settled it | fail unless advisory |
| `contested` | it conflicts with another rule, listed in `ContestedBy` | report |
| `withdrawn` | its author withdrew it in the session that recorded it | silent |
| `dropped` | a person set it aside | silent |
| `reset` | a reset set it aside | silent |

A term rule is stated by its forms. `kapi context note --term Quickcast
--instead-of "Quick cast"` records the form to use and one form to avoid.
`contextop.AvoidedForms` derives the spacing, hyphen and capitalisation
variants, with no model
([details](../../implementation/context/context-operations.md#term-rules-from-an-observation)).

Suggestions also come from the files. `kapi context suggest`
(`host.App.SuggestFromFiles`) records what it finds, such as a word spelled
two ways, with no model. The first `kapi explain` in a project, and opening the
project in Kapi Desktop, run the same pass once (`host.App.FirstLook`). With
`--ai`, `host.App.DeeperLook` sends the content
to the connected model through `term-extract` and `voice-infer`. It records
the model's proposals with a tool actor. They appear in the same review as an
assistant's notes.

### Suggestions and kept rules in checks {#suggestions-report-kept-rules-fail-checks}

A suggestion or a contested rule enters checks as a suggested rule set
(`profile.TermRuleSet.Suggested`). The matcher reports every hit against it
with `Fails` false and sets `Suggested` on the finding. Such a finding has
zero weight in the score. `HitsToFindings` phrases the message as a
suggestion: *Suggested rule about "utilise", not yet established*. Checks for
suggested rules run separately from the `terms` analyzer. Suggestions are
therefore also reported in a project with no voice profile and no terms store.
After a person keeps a rule, checks apply the rule's own advisory setting.

### Settling suggestions by evidence {#suggestions-settle-by-evidence}

`contextop.settle` runs inside the fold and reads each suggestion's evidence
from the log. Two kinds of evidence are **person signals**: a correction
toward the rule, and the change reaching the default branch. Two kinds add
only **standing**: another session recording the rule, and the preferred form
appearing in the content. Three kinds count **against** the rule: a
correction away from it, a withdrawal, and content changing to a rejected form
([Settling](../../implementation/context/context-operations.md#settling)).

Evidence refers to a file by its path in the project. The log is shared, and an
absolute path means something on one machine alone. kapi accepts either form of
a path, records the path in the project, and rejects a file outside it.

Evidence that quotes a file also contains the block with the quote, so a
surface can show the sentence in its document. The block is recorded when the
operation is, as `Evidence.Unit`, and a push shares it with the rest of the log.
When several blocks of the file contain the quote, no block is recorded, because
kapi cannot detect which one was meant. A surface then shows that the place is
unknown.

A suggestion with a person signal and no evidence against it is established.
With evidence against it, or a rival rule, it is contested. Without a person
signal it stays a suggestion. Time alone settles nothing. Evidence counts only
where the suggestion applies. A correction in the help pages therefore leaves
the suggestion for the legal terms unchanged.

`Ledger.Settle` records an `establish` for each suggestion that the log
supports. The `establish` is content-addressed, so two machines that settle
one log record one operation. The fold reads the evidence again on every
read. If the evidence for an `establish` stops being valid, the `establish`
stops applying, in whatever order two logs were merged. Surfaces show
`Record.Standing` as counts, never as a score.

### Contested rules {#disagreements-are-contested-until-a-person-chooses}

Two rules conflict when both can apply at the same point and instant, and
either of these is true:

- they share a form to avoid and prescribe different forms to use;
- one avoids the form the other prescribes.

A rename that ends on the day its replacement begins is therefore two rules
in sequence.

- Two suggestions about one word are both contested, each listing the other.
  Neither can be kept until a person chooses one (`kapi context review
  --choose`, `host.App.ChooseContextSide`).
- When a suggestion contradicts an established rule, the rule contests the
  suggestion, and the rule stays established.
- A person's correction that reverses an established rule contests it. The
  rule is removed from the terms store. It reports and does not fail until a
  person keeps it again or drops the correction. A person's own edit therefore
  never fails their build.

### Review {#review-is-where-a-person-decides}

`host.App.DecideContextReview` takes one round of decisions. It records the
choice first, then the drops, then the keeps. A keep therefore never conflicts
with a rival that the same round drops. Two commands call it. `kapi rules`
presents each suggestion in turn and shows the effect of keeping it. Its
`narrow` subcommand limits a kept rule to the point of a collection or folder
(`host.App.NarrowRule`). `kapi context review` records the same decisions with
flags, and adds widening and lifetime windows
([Review](../../implementation/context/context-operations.md#review)).

A single decision has no undo. To change a decision about a rule, a person
records a new decision beside the one it replaces.

### What a person is asked {#what-a-person-is-asked}

The log contains every suggestion as it was recorded, and a person is asked
about fewer. `rulesview.WaitingIn` reads the questions from the folded log.
Every surface on which suggestions are listed, counted or answered uses it, so
their numbers agree.

- Records in which one author states the same thing for the same place are one
  question. It takes the id of the first record, and the id of any of them finds
  it. One decision settles all of them: it targets the first, and a `drop` of
  each of the others has the first in `because`.
- A suggestion of a rule that is already established for the same place is no
  question.
- For a suggested `edit` of a voice profile, the question is whether to accept
  the change. The question contains the profile and every field the change
  alters, whole, with its current value and its value after the change.
  Accepting it writes the profile. An edit with no field left to change is no
  question: the profile has the values already, or a later write replaced it.
- A record of where context came from, such as an `import`, is no question. A
  pull by a release before 1.5 recorded the arrival of terms as a plain note.
  The fold reads such a note as the `import` record it represents.

A question about an English word to avoid also offers the other forms of the
word that the rule does not list, each with the matching form of the word to
write. The engine makes the offer with the question, so it is the same on every
surface. These rules apply to it:

- A keep adds only the forms that the person was shown. A client sends them with
  the decision, and the writer adds those it would offer itself. A decision
  without them, such as one from an older client, keeps the word alone.
- On the command line, `kapi rules --keep <id>` adds the forms that are offered
  when it runs, and prints them. They can differ from an earlier list, because a
  text or a term changed since.
- A person can leave out a form or all of them. The rule is then marked exact,
  and no surface offers a form for it again.
- A name to keep gets no other forms. A question that avoids such a name or writes
  it offers none.
- A form is offered once, with the longest word it belongs to. A form that is a
  word of another rule or a term of the project is not offered.
- A suggestion can list a word and a regular form of it, such as *client* and
  *clients*, or the plural alone. The question is then about the word, and the form
  is part of the offer. Otherwise a fix would write *guest* for *clients*. A form
  that the author listed stays in the rule unless the answer leaves it out.
- An agent cannot accept a form. Whoever records a suggestion reads which forms
  the person is asked about.
- An accepted form is a listed word like any other: it can fail a check, and a
  fix replaces it. A form that nobody accepted does neither.

Accepting a change to a voice profile takes the revision that was shown. The
question includes a `revision` over the profile as it is now, the profile as the
change leaves it, and the records the decision settles. A decision that accepts
the change states that revision, and one that states another is rejected with
"the question changed, read it again". A decision that sets the change aside
takes no revision.

A voice profile on a server belongs to every project of the workspace. A
decision about an edit of it is therefore recorded in the log of each project,
in one transaction with the write of the profile. The logs of two projects contain
the same suggestion when its operation has the same id and the same content.
A question shows a voice's present values to members who may read the voice.

### Writing kept rules through the existing appliers {#keeping-writes-through-the-existing-appliers}

`kapi apply` is the one write command. Its asset operations write the terms
store or the content memory ([Terms](terms.md), [Content memory](content-memory.md)).
Keeping a rule builds the same change-set entry and runs the same applier.
Retrieval, checks, drafting, the governing fingerprint and every machine that
pulls therefore read the rule through one code path.

- Keeping a word rule writes a concept. The concept is marked advisory when
  the rule is advisory. A word to write is stored as a preferred term, and a
  word to avoid as a forbidden one.
- Dropping a word rule deletes that term and leaves the concept's other terms.
- Dropping a voice-profile `edit` restores the profile, if no later write has
  changed it.
- `kapi apply` records an established `edit` for each operation a person
  applies.
- An agent's or a tool's term is recorded as an `edit` that admission keeps
  as a suggestion. The store is not changed until a person keeps it.
- The subject also includes the term's status and language when they are not the
  usual ones, and keeping the suggestion writes both. Every place where you can
  keep a suggestion shows them, in one sentence that all of them share
  (`rulesview.Sentence`). A person therefore keeps exactly what they read.
- `replaces` and `do_not_translate` change a whole concept, and the card of a
  suggestion does not show that concept. An agent's or a tool's entry with
  either one is rejected, and a person applies it.
- An entry that cannot be applied is rejected, and nothing is recorded. An
  example is a `replaces` with a term that the project does not have, or one
  that would change whether the other terms of that concept fail a check.
- A check reads a term rule in another language than the project is written in
  from the terms store only, where each term has its language beside it. Such a
  rule cannot be widened to the workspace.
- An agent's or a tool's content-memory or `kapi.yaml` entry is rejected, because
  neither has a suggestion form.

Every surface that shows where a rule applies uses one function
(`rulesview.Places`). The result depends on the place of each source file, and a
file can have a place of its own inside its collection. The result lists the
collections the rule applies to as a whole. Where a rule applies to some files
of a collection, it lists those files.

A note contains no rule, so keeping one writes to no store. Every retrieval
result and rules file whose point the note covers lists it under
**Established notes** ([Context retrieval](retrieval.md#rules-files)). A
note's widest scope is its project.

Every store write goes through the projector
([the context store and graph](context-store-and-graph.md#the-stores-are-projections-of-the-log)).
The log therefore contains each rule twice:

- the context operation with the decision, which folds into a status;
- the `terms.write`, `memory.write`, `voice.write` or `rules.write` operation
  that contains the rows, which replays into the store.

A call that changes a rule or a note refreshes the rules files when it ends.

### Answers given on a server {#an-answer-takes-effect-where-it-is-given}

A person answers a suggestion in a checkout or on a server. The rule is in
force as soon as the answer is, in both places.

- A checkout records the answer and then writes the term. A push sends both.
- A server writes the term itself, in the transaction that records the answer
  or approves a pushed one. It compares the rules in force before and after,
  and records one store write for each rule that came into force, changed or
  was taken out. The write records the rule as its cause and the member who
  answered as its author. Every checkout receives it with an ordinary pull.

Both sides derive the rows from the rule and the terms that are already there,
with one shared function. A rule that was kept in two places is therefore one
term. A push that brings a kept rule together with its store write adds nothing
to it, in whatever order the two are in the log, and the words keep the status
that their author gave them. If the push and its rule differ on a word, the
approval writes the version of the rule, and the reviewer sees that version.

Each project's log contains its own share of a term that several projects have.
An answer writes the term in each of these logs, so it needs the right to change
the term and to review rules in every one of those projects. If the member lacks
it in one of them, the whole answer is recorded as a suggestion.

A rule can have a lifetime that the terms store cannot record. Such a rule is
rejected when it is recorded, kept or approved, and the error message gives the
reason.

A server applies the answers of a log that contains no store write for them, once
per project and with the rights that the members who answered have today. It
leaves a rule alone if somebody has written its words since the answer. If an
answer cannot be applied, the rule becomes a suggestion again, and a verdict
records who gave the answer and why it lapsed (`workspace.GateLapse`):

- the member may no longer decide about the term, or has left;
- the answer came with an API token that lacks the permission to decide about
  it, or that is gone;
- the preferred word in the terms is the word that the rule avoids;
- the terms store cannot record the rule's dates.

After that, a rule is in force or it waits for a person.

### Importing a checkout's context files {#reading-a-checkouts-context-files-is-an-operation-too}

`kapi store import` is the only command that opens a context file in a
checkout ([the project model](project-model.md)). It records one established
`import` per file, with the file's path and the SHA-256 of its bytes as
evidence. It stores the parsed content in the log, so a second machine that
replays the log needs neither the file nor its bytes. The policy rejects an
import by an agent and prints the command for a person to run, because an
import applies the files for everyone working in the project. Skip stamps in
the workspace are keyed by the checkout path and the file's project-relative
path, so two checkouts never skip each other's files. `--force` reads the
files regardless. `host.App.ContextFilesUnread` uses file metadata to detect
context files beside an empty store, without reading them. `kapi check`
reports this as a configuration warning that includes the import command.

### Scope and widening {#scope-is-set-by-evidence-and-widened-deliberately}

An operation is scoped to the point where its evidence was found: the
coordinates that `ResolveGovernanceFor` resolves for the file
([Coordinates and governance](coordinates-and-governance.md)). A rule applies
where its scope covers the point being checked. A rule found in one product's
reference pages therefore does not apply to another product's tutorials. A
kept rule's concept is written to the terms store at that point. Checks,
retrieval and the translation tools read through one filter
(`terms.AtPointIn`). A retrieval result for a point also lists the rules that
apply elsewhere in the project but not at that point
([Context retrieval](retrieval.md#the-prose-is-the-task)).

A submission may narrow its point (`--point axis=value`) and can never widen
it. Only a person widens a rule, in review, to an axis, the project or the
workspace. A workspace rule is recorded under the project where it was
decided, and syncs with that project
([Scope](../../implementation/context/context-operations.md#scope)).

### Coverage on typed axes {#coverage-reads-the-projects-typed-axes}

The project's `axes:` block defines coverage on each axis
([Coordinates and governance](coordinates-and-governance.md#declared-axes-can-be-typed)).
`Scope.CoversIn(space, point)` is true when, on every axis in the scope, the
point's value is within the scope's value. A rule scoped to `market: nordics`
applies at `market: no` and not at `market: de`. A rule scoped to `age: 13-17`
applies at `14-16`. On a geo axis, the comparison uses the project's
gazetteer ([Places](places.md)). An untyped axis compares by equality.

Every filter at a point uses the same space, and so does the fold.
`Ledger.WithAxes` gives each record its project's space before settling and
contest detection compare scopes. The host builds every ledger through
`App.contextLedger`. That function reads a project's axis types from a
checkout of the project on this machine. Without such a checkout, it compares
by equality.

### Lifetime windows {#a-rule-holds-for-a-window-of-time}

`Scope` has a lifetime window: `ValidFrom` (inclusive) and `ValidTo`
(exclusive). This is the half-open model that profiles, terms and graph edges
use. The window is set when a rule is recorded or kept. A rule outside its
window does not apply, in the same way as a profile outside its window
([Coordinates and governance](coordinates-and-governance.md#governance-expires)).
A check resolves at the run's governance instant (`App.GovernanceInstant`).
The zero instant is the as-declared view, in which every window is open.
Keeping writes the window onto the term. A check, the by-location result and
drafting therefore stop using the rule at the same moment.

A window describes the rule, never the operation. No surface accepts a
recorded time. The log's clock stamps every operation.

### Reading the log as of an instant {#the-log-can-be-read-as-of-an-instant}

`Ledger.RecordsAsOf` folds only the operations the log had accepted at an
instant, with resets computed over that prefix. It returns each subject's
status at that instant. `Ledger.Histories` reports each subject's status
changes over the log, with a bound that keeps the cost small
([details](../../implementation/context/context-operations.md#reading-the-log-as-of-an-instant)).
Navigation reconstructs a decision's context from these folds
([Block state and the decision record](block-state-and-decisions.md#decision-context)).

### The context atlas {#the-atlas-reads-the-whole-context-at-once}

`host.App.ContextAtlas` (`kapi context atlas`, the desktop's Explore view)
returns a project's whole context in one document. The document contains each
rule, note and content-memory pair with its history, and each concept in the
terms store. On request, it also contains the units counted by collection,
language and state. Every record includes its point's coordinates and derived
axes. Operations are events on the recorded clock. Window boundaries are
events on the effective clock. The document is a contract with the views that
draw it, specified in
[Context atlas](../../implementation/context/context-atlas.md).

### One policy function {#one-policy-function}

```go
type Policy func(Transition) error
```

`PersonDecides` is the policy in force. An agent or a tool may observe and
record a correction, and each of these is a suggestion. It may withdraw its
own suggestion in the session that recorded it. Only a tool records evidence
and establishments, because an agent's statement is a suggestion and never
evidence for one. Any actor may record a check run. Only a person may record
any other operation.

Widening is a property of the `Transition`, not of the operation kind. An
agent's `keep` that targets the workspace is therefore a suggestion, like its
`widen`. Two sessions of one agent are two parties. Every writer goes through
the function, including a server's ledger. A wider agent role is
therefore a change to this function only, with no change at each call site.

### Kind registry {#one-registry-of-kinds}

Every operation kind that a project's log can contain has one entry in the
kind registry (`contextop.RuleOf`). Each entry declares:

- its effect: `none` (a run, evidence, working state), `suggestion` (always a
  suggestion, whoever records it) or `governs` (establishes, changes or sets
  aside a rule, so `PersonDecides` applies);
- the permission its author needs: to manage the terms, the voice, the content
  memory or the project, the one that the subject needs, read through the
  operation it acts on (`NeedOf`), or the rule for each setting name
  (`SettingRuleOf`). An `attest` needs the permission of the item it refers to:
  a term, a rule of a voice, or the operation that it reviews;
- the reach of its effect: the project, every project with a shared concept,
  or the workspace;
- whether a rejected write is kept as a suggestion, and whether only the
  server records it.

The registry rejects a kind it does not list. It also rejects an operation
whose subject cannot be read: a target that is not in the log, an
undecodable payload, an undeclared subject kind, or an `attest` that refers to
one item and is about another. Needs are framework terms. A server maps each
need to one of its own permissions, so kapi and a server read one table.

### Admission {#admission}

`contextop.Admit` evaluates each append to a project's log once, at
admission. It uses the effective principal at the place where the effect
lands. Readers apply the recorded result and never evaluate again. For each
operation, `Admit`:

1. looks up the kind in the registry. It rejects a kind the registry does not
   list, and a kind that only the server records;
2. computes where the effect lands;
3. applies `PersonDecides` with the principal's actor, then checks the needed
   permission at every project and coordinate the effect reaches.

A payload with an agent or tool actor narrows the rights of the person who
pushed it, and never widens anyone's rights. A governed write that its author
may not make becomes a suggestion, for every author and on every path.
Admission rejects these appends:

- from a viewer;
- with no actor;
- that cannot be read;
- an ungoverned write whose author lacks the needed permission.

A rejected append writes nothing.

Admission is the server's only writer of a project's log. A test fails on any
write path that bypasses it
([the guard](../../implementation/context/context-operations.md#the-log-transaction)).

A pushed operation is the work of its pusher or of a delegate. If a server can
read its accounts, it rejects a new pushed operation in either case:

- its person actor is another account;
- its agent or tool ran for another account.

(`AdmitProject.Recorded`, `contextop.RefusedActor`.) A name that matches no
account passes, such as the git identity that a checkout records. An agent's
or a tool's own name also passes. An operation already in the log is not
checked again. If a server cannot read its accounts, it accepts no recorded
name except the pusher's.

A recorded person's name is free text, so the server never shows it as a
member. In the server's log, a person actor appears under the name of the member
stamped on the segment's push. A tool token's push appears as the
tool's, on behalf of the member who issued the token. The log keeps each
operation exactly as it was pushed.

An admission result can be upgraded and is never downgraded. Suppose the log
has an operation as a suggestion, and a principal with the needed permission
sends it again with the same bytes. The operation then takes effect. The
server records a verdict that reinstates it (`workspace.GateVerdictBy`) and an
admitted marker. The verdict records the member who reinstated it. The ledger
shows that member as the decider and the first pusher as the recorder
(`Record.RecordedBy`). An operation in effect stays in effect, whoever sends
it again. Different bytes under an existing id are rejected.

The operations of one decision are admitted or rejected together. Examples are
keeping one side of a conflict and dropping the other, or one write that the
server records in several projects' logs. These form one answer
(`AdmitProject.Answer`, `admission.AdmitAnswer`). If any of them is outside
its principal's permissions, every governed operation of the answer becomes a
suggestion (`contextop.AsSuggestions`). A push contains many answers, and
admission evaluates its operations one by one.

An import of terms is one append with one answer for each concept
(`admission.Batch.Answers`). A concept that its author may not decide about
becomes a suggestion alone, in every log it reaches, and the others take
effect. The append is stored whole or not at all: after an error, no log
contains any part of the import.

A concept waits for a person once. When an import, or another write of several
new concepts, would add a suggestion and an open one has the same content in
every log it reaches, admission leaves that answer out
(`admission.Batch.Repeats`). An author who may decide about the concept puts it
in force, whether or not it waits.

A server runs admission in one transaction with the data it evaluates: the
segments, a verdict for each suggestion, and a judgement for each admitted
governed operation. Every append takes the workspace's lock before any
narrower lock, so two appends never wait on each other in opposite orders
([the log transaction](../../implementation/context/context-operations.md#the-log-transaction)).
In a workspace whose terms or voice rows are not yet folded from its
projects' logs, a terms or voice write either takes effect unchanged or not at
all. Only a person with the store's permission can make one there. A settings
write that its author may not make is also a suggestion. A pinned collection
governs nothing and belongs to the members who pin it.

A checkout runs the same `Admit` on its own log (`host.AdmittedLog`). Each
append by the context ledger or the projector is evaluated with an actor
selected in this order: the actor in the context operation, otherwise the actor
set on the call (`contextop.WithActor`), otherwise the command's actor. A
checkout has no member roles. The principal therefore has every permission
there (`contextop.LocalAuthority`), and the result depends only on
`PersonDecides`.

- A person's write takes effect.
- An agent's or a tool's governed write is kept as a suggestion. The checkout
  records a verdict for it beside the write. The verdict never leaves the
  machine (`projector.LocalKinds`).
- A write with no actor is rejected: an actor with no kind, or a person with
  no name. A command identifies its person by their version-control identity,
  or by their account on the machine.

Some store writes apply a decision that the log already evaluated, such
as writing a kept rule or removing one that no longer applies. These follow
from that decision and are recorded without a second evaluation. Such a write
is conditional on the project's log being unchanged since admission read it.
If the log changed, the write is evaluated again. Each store write records the
actor it was admitted as (`projector.Attribute`), in the same way as a context
operation records its author.

Some remotes do not govern their contents: a directory, a git ref, a bucket,
or an imported bundle. A checkout that shares its context through such a
remote pushes its writes without its verdicts, and merges no verdict it pulls
from that remote. It evaluates what it pulls instead
(`workspace.SyncOptions.Judge`, `projector.JudgePulled`). It evaluates each
operation that it does not have yet, by the actor the operation records,
through `contextop.Judge` with the checkout's own principal
(`contextop.LocalPrincipal`).

- A person's write takes effect.
- These stay suggestions: an agent's or a tool's governed write (as it was
  where it was recorded), a governed write with no actor, a write that
  admission would reject, and a write of a kind the registry does not list.
- A store write that applies a decision is also evaluated by its actor.
  Its writer declared its cause and its id, so only a person's write of this
  kind takes effect. A rule that an agent's session settled is established in
  the pulling checkout's log, but it reaches no store until a person keeps it.

Every operation whose id is not in the log is evaluated. This includes one
that would replace an existing operation at the same content address. The
checkout records a verdict that lists the suggestions, in the same append as
the merge, and the verdict stays on the machine. The first pull from such a
remote replays the log and installs none of its checkpoints, because no
evaluation read the stores in those checkpoints. A sync with such a remote and
no judge pulls nothing.

Such a remote authenticates nobody. An operation's actor is whatever its
writer declared. Anyone who can write to the remote can therefore record
operations as a person, and those operations take effect on every checkout
that pulls them. The evaluation keeps an honest checkout's agent and tool
writes as suggestions on its peers. Protection against a writer who
misdeclares the actor exists only on a governed remote, which evaluates each
push by the member who made it.

### Governance writes {#governance-writes}

A project's governance is a chain of `governance.write` operations in its log.
Each one contains the project manifest's governance document and its `kapi.yaml`-owned
settings ([the context store and graph](./context-store-and-graph.md#hosted-venue-governance)).
Its `Base` is the governance write that was the head when its author read it,
or empty for the first write. The head is the last governance write that no
verdict demotes, in the order in which the server accepted the log's
operations. Admission and the server's projection both use that order. Neither
uses the writes' ids, which the writers set. A governance write's id must
sort after its base. Its id may contain an instant at most a bounded interval
past the server's clock
([the bound](../../implementation/context/context-operations.md#governance-write-ids)),
so the ids of a chain rise in the order the server admitted them. The registry
lists the kind with project reach and `manage_project` as its needed
permission (`contextop.NeedProject`).

Admission rejects a governance write whose `Base` is not the head
(`contextop.RefusedStale`). Of two edits made over the same head, only the
first is applied. The second is rejected at append, and a person reconciles
the two. A pushed write with the same content as the head is accepted, so two
checkouts of one commit can push at the same time. One whose id sorts before
the head is left out of the log, because the head already has the same content.

A write that its author may not make is
stored as a suggestion. This includes a write from a narrowed token, a tool or
a claim. A suggestion moves no head and changes no projection until a person
who manages the project keeps it. If such a person sends the suggestion again,
it is reinstated only while its base is still the head. A suggestion written
over governance that has since been replaced stays a suggestion. The server's
governance document and the project's `converge:` policy, `translate_after`
level, term rules, frozen languages and target languages are written from the
head only, in the transaction that accepts it. A head whose `kapi.yaml` declares no
target languages leaves the project's own list in force. No setting value is ranked as stricter than another: every change
of governance needs the same permission.

A checkout stores the governance it last matched with the server: the digest
and the governance write that contains it (`host.GovernanceAgreement`). At a
push, kapi compares `kapi.yaml` with that agreement and with the head in its
log (`host.StageGovernanceWrite`). If the result would send or withhold
anything, kapi first pulls the project's context. The cases are:

- the head equals the project manifest's governance: the two match;
- only the project manifest changed since the agreement, or the server has no governance
  yet: the push includes a governance write over the head;
- only the head changed, or the checkout never matched a head that it has:
  `kapi.yaml` is behind, and nothing is sent. Once the server has any
  governance, it is the project's governance source;
- both changed, and `kapi.yaml` contains every field the head changed since the
  agreement: the push includes a governance write over the head, which loses
  nothing of it. A list contains the head's change when it has the entries the
  head added and none that the head removed, whatever else it lists;
- both changed otherwise: the push fails before anything is sent. The error
  message lists the fields that differ between `kapi.yaml` and the head, and the
  commit to merge when the head has one. A person brings the change into
  `kapi.yaml` and pushes again.

The write is sent as objects of the push's ledger part and is never recorded
in the checkout's log. A rejected write therefore leaves nothing behind. The
checkout records the new agreement after the server reports that it applied
the push.

A pull that read the project's context also records an agreement, when the
project manifest's governance equals the head (`transfer.AgreeGovernanceAfterPull`). A
checkout that has only pulled then sends a project manifest edited after the pull as a
governance write over that head. A `kapi.yaml` that differs from the head at the
pull records nothing, because the sync state does not distinguish an edit made
in the checkout from a head that the checkout has not taken.

The history of the repository distinguishes them. A governance write contains
the git commit its `kapi.yaml` was read from (`projector.Governance.Commit`),
when `kapi.yaml` at that commit contains the same governance as the write. The write
has no commit when `kapi.yaml` has uncommitted changes, when the checkout is
outside git and when it is made on the server. The commit is not part of the
digest. At a push, a head with a commit counts as matched when the commit
is an ancestor of the checkout's `HEAD` and `kapi.yaml` there contains the head's
governance: the project manifest changed since in the repository, so the push
writes over the head. This is how a fresh clone in CI, which has no sync
state, sends a change to `kapi.yaml`. A head without a commit, or with a commit
outside the history, such as one a shallow clone lacks, leaves `kapi.yaml`
behind.

A person can settle a head that `kapi.yaml` cannot match, or one that
conflicts with it: `kapi push --replace-settings` writes over the head and lists
the values of the head that differed (`host.ReplaceGovernance`). The write rests
on the head this push read, so the server rejects it when its head has moved
since. Admission evaluates it as any other governance write. No other command
replaces a head this way.

`kapi.yaml` owns the target languages and the converge policy. A person who
manages the project can change either on the server: the language toggle and
the project settings change the target languages and the converge policy, and
the MCP `update_project` tool changes the target languages. Each surface
takes the same path. The server records the change as a governance write over
the head, as that person. A target-language change alters the list in the
document and in the settings. A converge-policy change alters the settings
only, because the policy is in the project manifest's server block, outside the
governance document. The server files each changed field as a pending change
to `kapi.yaml` (`defaults.target_languages`, `server.converge`) and runs by the new
value at once. The next pull writes the fields into `kapi.yaml`, which then
contains the head's governance. Target languages wait with the list they were
changed from, so a pull brings what was added and removed into a list the
checkout changed too, and keeps the checkout's own languages. A change that a
later push followed with other values waits no longer. Language codes are
canonicalized, the source language is rejected as a target, and the list keeps
at least one language. A tool token is rejected (`tool_token_refused`) before
anything is written. A write that admission keeps only as a suggestion changes
nothing in force: the surface returns 403 and files no `kapi.yaml` change. The
other `kapi.yaml`-owned settings (`translate_after`, the term rules and the
frozen languages) have no server surface that writes over the head: the project
settings route returns 409 for each of them on a project with a governance head,
and the change is made in `kapi.yaml`.

A project with no governance head has no `kapi.yaml` in force. A change made on
the server writes the project's own values, and files no `kapi.yaml` change.

### System writes {#system-writes}

The server writes only a closed set of operations on its own account. Each has
its provenance (`platstore.SystemOpKind`):

- a verdict (`workspace.OpGateVerdict`), which lists the operations it
  evaluated;
- a project's first operation (`workspace.OpCreateProject`), which opens its
  log;
- a settling (`context.establish`), which Settle records over the operations
  in the log, and which contains their content address
  (`contextop.FollowsFromLog`);
- a scan filing (`terms.write`). It writes only the context scan's
  candidates: each term proposed, the scan recorded as proposer, and the
  candidate limited to one project. It removes nothing
  (`platstore.IsScanFiling`).

Admission itself writes verdicts and judgements. The store that creates the
project writes its first operation. A settling is appended through admission
as the system principal (`principal.SystemOf`), which has no permission.
Admission accepts the batch only when every operation is either a settling
that follows from the log, byte for byte, or a scan filing. It records a
judgement for the batch like any governed operation. The principal writes only
in the log of its own project. A filing's candidates are limited to that
project. A filing writes no concept that any write other than the scan's has
written or removed (`admission.ScanWork`).

No person decides a scan filing. The system principal's authority covers it
(`contextop.SystemAuthority`), so the candidates it files are rows. Each row
is a proposal that a member keeps or rejects. Each of these operations has
the server's mark (`platstore.ServerPusher`). A store rejects that mark on:

- any object outside the server's segments and judgements;
- a segment that contains any other kind;
- a terms write that is not a scan filing.

A reader counts an operation as a system write only if it has the mark, is in
the server's segment, and is of a system kind (`admission.SystemWrite`). A
terms write counts only if it is a scan filing. The review deck treats a scan
candidate as the scan's work only when system writes alone wrote its concept
to the log. The member whose request started the scan directs that work. That
member is taken from the request's authenticated principal. A scan that
nobody requested leaves its candidates with no director. Under the block
policy, nobody can then keep them on the scan's behalf.

Agent and tool work is kept on the `agent_authored` basis under every
separation-of-duties policy (`contextDeckCard.judge`). The member who
directed it is the member who pushed it, the person who recorded it, or the
member who requested the scan. With the policy off, or when that member is
the workspace's only member, that member's keep settles the item.

In a team under the warn or block policy, the directing member reviews the
work first. Their keep records an attestation on the `self_review` basis
(`contextop.BasisSelfReview`). The attestation puts nothing in force and
covers no revision: `contextop.Reviews` excludes it, and
`contextop.SelfReviews` reads it. The card leaves that member's deck and
sessions. Another member sees the card with `self_review`, showing who
self-reviewed it and when. That member's keep on the `agent_authored` basis
settles the item. A self-review never counts as the peer step, and it keeps
the wording unchanged.

Co-authorship is declared by the pushing client, like a commit's
Co-Authored-By trailer in git. An agent actor, the agent host that a person
recorded from, and a file's git history all come from the client. They are
used for attribution and filtering. The audit log keeps a member's keep of
their own co-authored work visible. Under every policy, each such keep is
recorded as a `context.self_review` event. The event records the member, the
item and its revision, the basis, and the policy in force
(`Server.recordSelfReview`). A warn policy records no violation for it.

An agent listed in a file's git history, for example through a
Co-Authored-By trailer, was directed by the member who pushed the import. The
same applies to an agent that a person ran, or to a token that a member
issued. The deck and a review session can filter to co-authored work, and to
the part of it that the reader directed
([the filters](../../implementation/context/context-operations.md#co-authorship-filters)).
Under block, agent work that no record links to a member has no keep basis.

A person's own hand-written work, and an item with no recorded author, follow
the policy too. With the policy off or on warn, a person who decides the item
and signed in themselves keeps it. The attestation has the `self_warned` basis
for their own work and `unknown_author` for an item without an author, so no
reader takes it for a peer's review, and the keep is recorded as a
`context.self_review` event. Under block another person keeps it. The owner of
the workspace keeps it under every policy when no other member may decide it.
A keep that changes a rule in force needs a second person under every policy.

Any other operation with the mark has no effect and creates no suggestion.
Every governed operation, including the settling, takes effect only through
its judgement. No push may write under the server's writer name. A store
rejects a context object with no actor.

A writer id belongs to one workspace, one project, one remote and the
account that pushes its first segment. The workspace mints it from 80
random bits the first time it pushes the project to that remote, so the server
first receives it with that push, and an id read from one remote project's log
refers to nothing the workspace writes anywhere else. The store records the
account on the transaction that stores the segment, so of two first pushes under
one writer id only one is stored. The server rejects a push under a writer id
that belongs to another account (`context_writer_account`). A writer id that
belongs to a claim token passes to the member who redeemed the claim, and to no
one else. To push again from that checkout, use a new, empty data directory
(`KAPI_DATA_DIR`), which mints a new writer id; operations recorded only in the
old directory stay there. The error message lists these steps. A checkout never
reads the origin of an operation from a segment's name: an operation is its own
when a push of a segment containing it was confirmed in this workspace
(`workspace_sync_segments.pushed`), and pulled otherwise.

A claim token acts as the claim principal (`principal.ClaimOf`). It is not a
member. It writes only to the project it claims. It has only the permissions
needed to bring in that project's content (`principal.ClaimPermissions`). It
has no permission that governs terms, voice profiles, content memory, the
project's settings or its governance. Any write of that kind stays a
suggestion until a member decides it.

### Who wrote an item {#who-wrote-an-item}

A concept's author is the member or the tool the server stamped on the last
admitted write that changed its words, whatever route the write came by. Its
words are its definition, its terms with their forms, whether each is used or
avoided, and the competitor and do-not-translate marks. Bringing a proposed
term into use changes none of them, nor does a note, a relation, the advisory
mark or the scope. A term a project pushes from its repository is therefore
written by whoever pushed it. The stamp takes precedence over any origin that
the write or the concept itself contains.

- A kept suggestion stays the work of whoever pushed the suggestion, as long as
  the keep has the same content.
- Words that came with a merged change-set are the work of whoever wrote the
  operation, not of the member who merged it. An agent's or a tool's
  operation is directed by the member it ran for, or by the one who merged it
  where the change-set records no such member.
- The server's own writes take no concept from the member who wrote it. The
  author of a concept that only the server wrote is the server's job that filed
  it. The proposer in the concept itself is never taken as a member.
- A concept that was removed and written again is the work of whoever wrote it
  again, also with the same words.
- A write that cannot be read may have changed any concept. A concept whose
  words no later write changed then has no author. Admission rejects a terms
  write whose content the project does not have. A log that cannot be read at
  all is an error, and no card is shown.
- Each project's card reads that project's log. A concept that a member
  widens into another project is credited there to that member.

The card of an item brought in by an import also shows the import. This applies
when the write records the import as its cause and the same member pushed both.
A write from before imports recorded their operation is credited to the member
stamped on it. A later record of the same file by the same member may contain
git history. An example is an import record that `Attributes` the file,
written once by `kapi store import` for an unchanged file. The card shows
that history: an agent listed in it co-authored the item, directed by that
member. A voice rule is credited to the import that first added it, or to the
member recorded in the ledger for the edit.

When no record has an author for an item, no reviewer can be shown to be a
different person from the author. Only an owner who is the workspace's one
reviewer can keep it.

### Effect reach {#effect-reach}

An operation of a project-reach kind lands in its project. A terms write lands
in its project and in every project that contains a concept it touches: a put,
a delete, either end of a relation it puts, and the ends of a relation it
deletes. A widened concept lands in every bound project. A voice profile or a
widening lands in the workspace and in every bound project. Admission reads
the landing from the workspace's logs, counting every operation in them. A
removal or a narrowing that is only a suggestion takes a concept out of no
project, so a concept in force is found wherever it applies. Admission
therefore never finds fewer projects than the write reaches. The server
records a terms write in the log of each bound project it reaches. It
records a removal in the logs that contain what it removes. The workspace is
locked while admission reads and writes.

A terms write that is a suggestion in several logs has one id and is one
suggestion. A keep or a drop lands in every project whose log has it open, so
it needs the permission in each. It settles the suggestion in the log that
records it: the server records its members' answers in each of those logs, as one
append. Only an operation of the suggestion's own kind settles it. A keep or a
drop that refers to a store write of another kind is rejected.

What a push changes in a concept or a voice profile reaches the logs of the other
projects that have it, and a change to a field that somebody else changed
meanwhile is rejected ([Terms](terms.md#changed-in-two-places)).

A member's permission can be limited to a region: some of the project's
[coordinates](coordinates-and-governance.md). A terms write then needs the
region at every point it changes, in every project where it lands:

- the coordinates a concept it puts has in the write, and those it had before;
- the coordinates of a concept it deletes, widens or narrows;
- both ends of a relation it puts or deletes, and the ends the relation had;
- for a keep or a drop, the points of the suggestion it settles, as the terms
  are when the answer is recorded.

A concept without coordinates applies to the whole project, and so does a point
that cannot be found. Only a permission without a limit reaches those. A write
that reaches a point outside the region is recorded as a suggestion, whole. What is
in force stays in force when a permission is limited later.

If no project has a concept or relation, a write must create it or
repeat a removal that already took effect. For a repeated removal, the
pusher must be able to read the project receiving the push. Its log must
show an admitted removal of that same concept or relation still in force.
The push records the operation under the usual review policy and changes
nothing else. A suggestion cannot establish removal. Losing an endpoint
can hide a relation without removing it. Once a project has the item
again, admission checks the live holders as usual.

### Reset {#a-reset-goes-back-to-an-earlier-point}

`host.App.ResetContext` (`kapi context reset --before <point>`) rewinds a
project's context to its state before one of these: an agent session's first
operation, a date or instant, or one operation. `--dry-run` returns the result
through `ContextResetScope` without recording anything.

`workspace.SetAside` is called by both readers of the log. It sets aside every
`context.*` operation and store write of the project, from the given operation
to the reset. A reset inside the range of a later reset is itself set aside. A
document's edits and review decisions are content, and a reset does not change
them.

Nothing is erased. The ledger folds a set-aside operation to `reset`. A
projector rebuild skips it, starting from a checkpoint older than the reset or
from an empty store. A reset to a point before another reset reverses that
reset. A set-aside suggestion keeps its evidence, so kapi recognises it when
it is made again.

### Operation ids {#operation-ids}

An operation id (`workspace.NewOpID`) starts with its time, so ids sort in the
order in which operations were accepted. A log never creates an id that sorts
before an id it already contains. The id is the same in every log, so logs
merge by union (`workspace.Merge`) into one order on every machine
([details](../../implementation/context/context-operations.md#operation-ids)).

## Consequences {#consequences}

- Agents record suggestions during ordinary work without changing a build's
  result. People review the suggestions together, keep them by session, and
  reset the context to a point before a session when necessary.
- Every machine with the same operations computes the same statuses, because
  settling and contest detection are functions of the log.
- The log is folded on every read and is not indexed. The ledger selects only
  the `context.*` operations, so other operations in the log add no cost to a
  fold. An implementation that needs more speed can add an index behind
  `Ledger` without changing the model.

## Surfaces {#surfaces}

The command line is divided by audience:

| Audience | Commands | What they do |
| --- | --- | --- |
| A person | `kapi context <path>`, `search` | read what applies |
| A person | `kapi rules`, `kapi context review` | keep, drop, choose a side, narrow, apply more widely |
| A person | `kapi context atlas` | lay out the whole context, over time and across its axes |
| A person | `kapi context suggest` | record what the files show as suggestions |
| A person | `kapi context reset --before <point>` | go back to an earlier point |
| A person | `kapi pull`, `kapi push`, `kapi up` | exchange the context of a connected project beside its content |
| A person | `kapi context sync` | exchange the context alone, or settle a merge |
| An assistant | `kapi context note`, `log` | record, and read back |
| Maintenance | `kapi store import`, `export`, `rebuild`, `locales` | the store itself |

Flags and tools are listed in
[Command and agent surfaces](../../implementation/context/context-operations.md#command-and-agent-surfaces).

Operations are the data that moves between machines.
`host.App.SyncProjectContext` (`kapi context sync`) pulls from the
[backend the host resolves](project-model.md#converging-somewhere-else)
for a connected project. With
`local`, there is nothing to sync with. The command merges by id. It settles a
merge when `--merged` identifies one. It pushes unless `--no-push` is given.
`kapi store export` and `import` move the operations as one file
([the context store and graph](context-store-and-graph.md)).
`kapi pull`, `kapi push` and `kapi up` exchange the same operations beside the
content ([Push and pull](../server/push-and-pull.md#shared-context)).

A server stores the log that a project's machines push, as the segments
of the remote layout. It records its own operations through one ledger writer.
It reconstructs the project's context by folding that log
(`projector.ConceptsAsOf`, `projector.VoiceProfilesAsOf`), in the same way as a
checkout reads its own log. Every write to the server's terms and voice
profiles appends the same operation that a checkout records for that write
(`projector.TermsWrite`, `projector.VoiceWrite`). It appends it to the log of
each project the write reaches, in the write's transaction. An approval made
at the server records the fingerprint folded from the log, so the decision
context reconstructs it in the same way as a checkout's.

The server's terms store is a projection of its projects' logs, as a
checkout's is a projection of its own log. A write to it is checked against
the rows, recorded, and then folded (`projector.FoldTerms`). `termslog.Log` is
the only writer of the rows. A concept applies in the projects whose logs
contain it. After a person widens it, it applies across the workspace
(`projector.WidenConcept`).

A project has a log from the moment the server creates it. The log is opened by
an operation that the server writes under its own mark, in the transaction that
creates the project. A terms or voice write that reaches no project with a log
is rejected, because it would have no effect. The procedure for opening the
log, the pass for a project created before logs existed, and the one write
that creates the log it needs are in
[Opening a project's log](../../implementation/context/context-operations.md#opening-a-projects-log).

The rows contain exactly the result of folding the operations of the logs that
the server evaluated and admitted. When the rows are reconciled with the logs, a
row that no admitted operation produced is dropped. The server records nothing
on its own account to keep it. A person can restore it with a write that
admission evaluates ([unaccounted
rows](../../implementation/context/context-operations.md#unaccounted-rows)).

The policy function evaluates each operation once, when the server accepts it.
It uses the operation's recorded actor and its principal's permission where
the write lands:

- the project, for a term;
- every project where a concept applies, for a put of a shared concept;
- every bound project, for a voice profile;
- the workspace, for a widening.

A person with permission for the write writes with effect. Any other write,
including a pushed one, is a suggestion until a person keeps or drops it
(`projector.KeepSuggestion`, `projector.DropSuggestion`). In the same
transaction, the server records an admitted marker for each governed operation
it admitted, in a judgement object beside the log. It also records a verdict
that lists each suggestion (see [Admission](#admission)).

Every reader of the server's log reads it through the gate
(`termslog.ReadGated`): the terms rows, the governing context, the decision
context, impact and navigation. The gate (`termslog.Gate`) applies the
recorded markers and verdicts. It evaluates nothing and resolves no
permission, so a later role change has no effect on an earlier write. It fails
closed: a governed operation with no marker is a suggestion, and one whose
change cannot be read is rejected. The server's mark authorizes only the system
writes ([above](#system-writes)). A claim token's push is stamped with the
claim, so a governed operation in it is a suggestion.

A checkout reads the same records. A governed operation pulled from a
governing remote takes effect only when a marker lists it. For an operation
with no marker, the checkout keeps its own verdict, which is never sent
([judgement objects on a remote](../../implementation/context/context-operations.md#judgement-objects-on-a-remote)).

Admission also evaluates a governing context operation (a keep, a drop, an
edit, an import, a widening, a reset) with the same function, using the
permission its subject needs. The server accepts a pushed operation that its
pusher may not make. In the transaction that stores it, the server records a
verdict (`workspace.OpGateVerdict`) in its own segment. The verdict lists each
operation that admission rejected. Every reader of the log treats an operation
listed in a verdict as a suggestion: `projector.FoldTerms`, `ConceptsAsOf`,
`VoiceProfilesAsOf` and the ledger, which marks it `Demoted`. A checkout pulls
the verdict with the log. Its projector folds again when a verdict lists a
write it had applied. A rejected keep therefore appears as a suggestion on the
checkout that made it. The server rejects a push that contains a verdict, and
reads verdicts only from its own segment. A workspace merges a verdict only
from a remote that reports itself as `Governed`. A checkout that shares its
context any other way evaluates what it pulls itself (see above).

An operation is attributed to the member who pushed the copy that the server
accepted first. A governed operation with no member behind it takes effect
only through the marker that admission recorded for it. Versions of a concept
in two projects are ordered by when the server accepted them, never by the ids
a client set. Pushing requires a permission that writes to the project. A
member who can only view the project cannot push. Admission evaluates a write
by the principal that made it. An operation pushed by a narrowed token is
therefore demoted by the token's scopes, in the same way as the request was
evaluated.

The principal (`principal.Principal`) is the single source for who acts and
which permissions apply. It contains a kind (person, tool, claim or system),
the member, and the tool and API token. It also contains the effective
permissions on the project in the request and in the workspace. Each permission is computed as follows:

- start from the member's role where the effect lands, from a project
  membership, or from the workspace role with the workspace's override;
- remove the deny rules;
- intersect with the token's scopes.

A tool never has review permission. A token whose scopes do not parse is
rejected and is never resolved to its role. A write that lands in a project
other than the one the principal was resolved on is evaluated by what the
member may do there. A write that lands in several projects is evaluated by the
intersection over them, of the permissions and of the regions they reach. The
server resolves the principal once per request. The push worker reads the
principal that the commit recorded in its manifest, with what it may do in each
project of the workspace. The review gate uses the same resolver to
resolve the principal recorded in a stored write's stamp. The operation kinds,
their effects and `PersonDecides` stay in `core/contextop`.

The server's voice profiles are a projection in the same way. A profile is
keyed by its name slug within the workspace, as in a checkout, and applies
across the workspace. A write is checked against the rows, recorded
(`voicewrite.Apply`), and folded (`projector.FoldVoice`) through the same
gate. `voicelog.Log` writes the rows and their versions. A profile's row is
the newest version, in accepted order, that the gate admitted. A write by an
author who may not manage voice in every bound project stays a suggestion.
When the rows are reconciled with the logs, a profile row that no admitted
operation records is dropped. An example is a profile kept from before
profile ids were slugs.

Project settings (`settings.write`) have no store at the server. The server
folds them from the log (`projector.SettingsAsOf`). The `kapi.yaml`-owned settings
are sent in the governance write instead ([above](#governance-writes)). Pinned
collections are settings, and each one is shared with the project's team.
There are no private collections. The server writes the `pinned.` namespace
only through its own routes, which record the signed-in member as the author.
It rejects a push that writes to that namespace. A collection's creator is the
author of the write that created it (`projector.SettingsFirstWritten`). The
creator, or a member who manages the project, can rename or delete it.

The agent tools `context_note` and `context_session_summary` wrap host calls
and add no rule. Keeping, dropping, widening and resetting are not in the
agent tool set ([Agent surfaces: MCP and skills](../surfaces/agent-surfaces.md)).
The MCP server sets the actor. Shell commands identify a person by their git
identity, so two people on one team are two actors.

## See also {#see-also}

- [Context store and graph](context-store-and-graph.md): the
  operation log and the projector that replays it into the stores.
- [Block state and decisions](block-state-and-decisions.md): the
  unit-decision ledger that this model follows.
- [Retrieval](retrieval.md): the retrieval results and rules files that list
  established rules and notes.
- [Terms](terms.md): the store that a kept word rule is written to.
- [Context-centric review](../surfaces/context-centric-review.md):
  the digest that reads these operations.

## Implementation notes {#implementation-notes}

- [Context operations](../../implementation/context/context-operations.md): the record, settling, scope rules, ids, admission at a server and the command surfaces.
- [Context atlas](../../implementation/context/context-atlas.md): the atlas document, field by field.

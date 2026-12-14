---
id: c-11-context-operations
sidebar_position: 11
title: "C-11: Context operations"
description: "Architecture decision: every change to a project's context is an appended operation with an actor, a subject, evidence and the governance it was made against. Checks report suggestions and never fail on one; a person keeping one writes the rule into the store that reads it."
keywords: [context operations, suggestion, note, review, keep, drop, withdraw, contested, reset, widen, narrow, attest, evidence, policy, actor, operation log, lifetime window, as-of fold, context atlas, architecture decision, neokapi]
---

import { CycleDiagram } from "@neokapi/docs-shared";

# C-11: Context operations

## Summary {#summary}

Every change to a project's context is an **operation**: an actor, a kind, a
subject, the evidence behind it, the governance it was made against, and a
timestamp. Operations are appended to the workspace's operation log
([C-03](c-03-context-store-and-graph.md)) and never edited. A status change is a
new operation that names the earlier one.

A suggested rule takes effect at once as **advice**: checks report it and never
fail on it. A suggestion is **established** when a person keeps it, or when a
person's signal backs it and nothing open contradicts it. An established rule
fails a check unless it is marked advisory, and is written into the store that
already reads it, the terms store or the content memory.

One policy function, `contextop.PersonDecides`, says who may record what. An
agent or a tool may observe, record a correction, and withdraw its own
suggestion in the session that recorded it. Only a person keeps, edits, drops,
imports, widens, attests or resets.

## Context {#context}

Projects accumulate context through observations and corrections made during
ordinary writing work. Agents can propose rules with evidence, and people review
those proposals before checks enforce them.

<CycleDiagram
  steps={[
    { label: "Note", sub: "a fact or a term, with evidence" },
    { label: "Suggest", sub: "advice reported by checks" },
    { label: "Review", sub: "a person keeps the rule" },
    { label: "Enforce", sub: "kapi check" },
    { label: "Note a change", sub: "what a person rewrote" },
  ]}
  caption="Notes about consistent wording in the files and what a person changed become suggestions. A person keeps a suggestion in review before checks enforce it."
/>

A suggestion must not fail a build before review, and every operation must be
attributable and reversible. The design follows the unit-decision model of
[C-04](c-04-block-state-and-decisions.md): an append-only ledger and one policy
function for every writer.

## Decision {#decision}

### An operation is the unit {#an-operation-is-the-unit}

`contextop.Record` is one recorded change
([fields](../../implementation/context/context-operations.md#the-record)). The
kinds, persisted as `context.<kind>`, fall into three groups:

- **Carrying a subject.** `observe` records something noticed: a note in prose,
  or a term rule stated as the form to use and the forms to avoid. `correct`
  records a change of wording at a location and may carry the rule it implies.
  `import` (a context file a person read in) and `edit` (a rule or a voice
  profile a person wrote directly) are established from the start.
- **Acting on another operation.** `keep`, `drop`, `withdraw` and `widen` say
  what became of it. `reset` rewinds to a point in the log
  ([below](#a-reset-goes-back-to-an-earlier-point)). `signal` records evidence,
  and `establish` records that settling established a suggestion
  ([below](#suggestions-settle-by-evidence)). `attest` records that a person read
  one item at one revision; it changes nothing in force and is the record a
  hosted venue's separation-of-duties review reads.
- **`check`** records one run of an assistant's hook checks. It stays on the
  machine that recorded it and changes nothing the context holds
  ([Check runs](../../implementation/context/context-operations.md#check-runs)).

`contextop.Ledger` derives each subject's status by replaying the log in order:

| Status | What it means | Checks |
| --- | --- | --- |
| `suggested` | nothing has acted on it | report |
| `established` | a person kept, imported or wrote it, or a person's signal settled it | fail unless advisory |
| `contested` | it disagrees with another rule, named in `ContestedBy` | report |
| `withdrawn` | its author took it back in the session that recorded it | silent |
| `dropped` | a person set it aside | silent |
| `reset` | a reset set it aside | silent |

A term rule is stated by its forms. `kapi context note --term Quickcast
--instead-of "Quick cast"` records the form to use and one to avoid, and
`contextop.AvoidedForms` derives the spacing, hyphen and capitalisation variants
with no model
([details](../../implementation/context/context-operations.md#term-rules-from-an-observation)).

Suggestions also come from the files. `kapi context suggest`
(`host.App.SuggestFromFiles`) files what it sees, such as a word spelled two
ways, with no model. With `--ai`, `host.App.DeeperLook` asks the connected model
through `term-extract` and `voice-infer` and files its proposals as a tool
actor. They land in the same review as an assistant's notes.

### Suggestions report; kept rules fail checks {#suggestions-report-kept-rules-fail-checks}

A suggestion or a contested rule enters checks as a suggested rule set
(`profile.TermRuleSet.Suggested`). The matcher raises every hit against it with
`Fails` false and stamps `Suggested` on the finding, which weighs zero in the
score. `HitsToFindings` words the message as a suggestion: *Suggested rule about
"utilise", not yet established*. Suggested-rule checks run apart from the
`terms` analyzer, so a project with no voice profile and no terms store still
sees its suggestions. Once a person keeps a rule, checks apply the rule's own
advisory setting.

### Suggestions settle by evidence {#suggestions-settle-by-evidence}

`contextop.settle` runs inside the fold and reads each suggestion's evidence
from the log. A correction toward the rule and the change reaching the default
branch are **person signals**. Another session recording the rule, or the
preferred form appearing in the content, adds only **standing**. A correction
away, a withdrawal, or content moving to a rejected form counts **against**
([Settling](../../implementation/context/context-operations.md#settling)).

A suggestion with a person signal and nothing against it is established. With
something against it, or a rival rule, it is contested. Without a person signal
it stays a suggestion, and time alone settles nothing. Evidence counts only
where the suggestion holds, so a correction in the help pages leaves the legal
terms' suggestion as it was.

`Ledger.Settle` records an `establish` for each suggestion the log supports,
content-addressed so two machines settling one log record one operation. The
fold reads the evidence again on every read, so an `establish` whose evidence
stops holding stops binding, whatever order two logs were merged in. Surfaces
show `Record.Standing` as counts, never as a score.

### Disagreements are contested until a person chooses {#disagreements-are-contested-until-a-person-chooses}

Two rules disagree when they share a form to avoid and name different forms to
use, or one avoids what the other prescribes, and both can apply at the same
point and instant. A rename that ends the day its replacement begins is
therefore two rules in sequence.

- Two suggestions about one word are both contested, each naming the other.
  Neither can be kept until a person chooses one (`kapi context review
  --choose`, `host.App.ChooseContextSide`).
- A suggestion that contradicts an established rule is contested by the rule,
  and the rule stays established.
- A person's correction that reverses an established rule contests it. The rule
  leaves the terms store and reports instead of failing until a person keeps it
  again or drops the correction, so a person's own edit never fails their
  build.

### Review is where a person decides {#review-is-where-a-person-decides}

`host.App.DecideContextReview` takes one round of decisions and records the
choice, then the drops, then the keeps, so a keep never meets a rival the same
round drops. Two commands drive it. `kapi rules` asks about each suggestion in
turn and shows what keeping it would do; its `narrow` subcommand limits a kept
rule to the point a collection or folder sits at (`host.App.NarrowRule`).
`kapi context review` records the same decisions with flags and adds widening
and lifetime windows
([Review](../../implementation/context/context-operations.md#review)).

A single decision has no undo. Changing one's mind about a rule is a new
decision recorded beside the one it replaces.

### Keeping writes through the existing appliers {#keeping-writes-through-the-existing-appliers}

`kapi apply` is the one write verb; its asset operations write the terms store
or the content memory ([C-08](c-08-terms.md), [C-09](c-09-content-memory.md)).
Keeping a rule builds the same change-set entry and runs the same applier, so
retrieval, checks, drafting, the governing fingerprint and every machine that
pulls see it through one code path. Keeping a word rule writes a concept, marked
advisory when the rule is; dropping it deletes that term and leaves the
concept's other terms. Dropping a voice-profile `edit` restores the profile,
provided nothing has written it since. `kapi apply` records an established
`edit` for each operation a person applies. An agent's or a tool's term is
recorded as an `edit` that admission keeps as a suggestion, and the store is
left alone until a person keeps it. Its content-memory or recipe entry is
refused, because neither has a suggestion form.

A note states no rule, so keeping one writes no store. Every answer and rules
file whose point the note covers lists it under **Established notes**
([C-06](c-06-retrieval.md#rules-files)). A note's widest scope is its project.

Every store write goes through the projector
([C-03](c-03-context-store-and-graph.md#the-stores-are-projections-of-the-log)),
so the log holds each rule twice: the context operation that decided it, which
folds into a status, and the `terms.write`, `memory.write`, `voice.write` or
`rules.write` operation that carries the rows, which replays into the store. A
call that changes a rule or a note refreshes the rules files when it ends.

### Reading a checkout's context files is an operation too {#reading-a-checkouts-context-files-is-an-operation-too}

`kapi store import` is the one command that opens a context file in a checkout
([C-01](c-01-project-model.md)). It records one established `import` per file,
with the file's path and the SHA-256 of its bytes as evidence, and stores the
parsed content in the log, so a second machine replaying the log needs neither
the file nor its bytes. The policy refuses an agent's import and prints the
command for a person, because importing applies the files to everyone working in
the project. Skip stamps in the workspace are keyed by the checkout path and the
file's project-relative path, so two checkouts never skip each other's files,
and `--force` reads regardless. `host.App.ContextFilesUnread` detects context
files beside an empty store from file metadata, without reading them, and
`kapi check` reports it as a configuration warning that names the import
command.

### Scope is set by evidence, and widened deliberately {#scope-is-set-by-evidence-and-widened-deliberately}

An operation is scoped to the point its evidence was seen at, the coordinates
`ResolveGovernanceFor` resolves for the file
([C-02](c-02-coordinates-and-governance.md)). A rule applies where its scope
covers the point being checked, so a rule seen in one product's reference pages
does not apply to another product's tutorials. A kept rule's concept lands in
the terms store at that point, and checks, retrieval and the translation tools
read through one filter (`terms.AtPointIn`). An answer for a point also names
the rules held elsewhere in the project and not there
([C-06](c-06-retrieval.md#the-prose-is-the-task)).

A submission may narrow its point (`--point axis=value`) and never widen it.
Only a person widens, in review, to an axis, the project or the workspace. A
workspace rule is recorded under the project where it was decided and syncs with
that project
([Scope](../../implementation/context/context-operations.md#scope)).

### Coverage reads the project's typed axes {#coverage-reads-the-projects-typed-axes}

The project's `axes:` block defines coverage on each axis
([C-02](c-02-coordinates-and-governance.md#declared-axes-can-be-typed)).
`Scope.CoversIn(space, point)` holds when, on every axis the scope names, the
point's value sits within the scope's value. A rule scoped to `market: nordics`
applies at `market: no` and not at `market: de`; one scoped to `age: 13-17`
applies at `14-16`. On a geo axis the comparison uses the project's gazetteer
([C-12](c-12-places.md)). An untyped axis compares by equality.

Every filter at a point uses the same space, and so does the fold:
`Ledger.WithAxes` gives each record its project's space before settling and
contest detection compare scopes. The host builds every ledger through
`App.contextLedger`, which types a project's axes from a checkout of it on this
machine and otherwise compares by equality.

### A rule holds for a window of time {#a-rule-holds-for-a-window-of-time}

`Scope` carries a lifetime window, `ValidFrom` (inclusive) and `ValidTo`
(exclusive), the half-open model that profiles, terms and graph edges use. It is
set when a rule is recorded or kept. A rule outside its window does not apply,
as a profile outside its window does not
([C-02](c-02-coordinates-and-governance.md#governance-expires)). A check
resolves at the run's governance instant (`App.GovernanceInstant`); the zero
instant is the as-declared view, in which every window holds. Keeping writes the
window onto the term, so a check, the by-location answer and drafting stop using
the rule at the same moment.

A window describes the rule and never the operation. No surface accepts a
recorded time: the log's clock stamps every operation.

### The log can be read as of an instant {#the-log-can-be-read-as-of-an-instant}

`Ledger.RecordsAsOf` folds only the operations the log had accepted at an
instant, with resets computed over that prefix, and returns each subject's
status as it stood then. `Ledger.Histories` reports each subject's status
changes over the log, bounded so the cost stays small
([details](../../implementation/context/context-operations.md#reading-the-log-as-of-an-instant)).
Navigation reconstructs a decision's context from these folds
([C-04](c-04-block-state-and-decisions.md#decision-context)).

### The atlas reads the whole context at once {#the-atlas-reads-the-whole-context-at-once}

`host.App.ContextAtlas` (`kapi context atlas`, the desktop's Explore view)
returns a project's whole context in one document: each rule, note and
content-memory pair with its history, each concept in the terms store, and on
request the units counted by collection, language and state. Every record
carries its point's coordinates and derived axes. Operations are events on the
recorded clock, and window boundaries are events on the effective clock. The
document is a contract with the views that draw it, specified in
[Context atlas](../../implementation/context/context-atlas.md).

### One policy function {#one-policy-function}

```go
type Policy func(Transition) error
```

`PersonDecides` is the policy in force. An agent or a tool may observe and
record a correction, each a suggestion, and may withdraw its own suggestion in
the session that recorded it. Only a tool records evidence and establishments,
because an agent's statement is a suggestion and never evidence for one. Any
actor may record a check run. Everything else belongs to a person.

Widening is a property of the `Transition` rather than of the verb, so an
agent's `keep` naming the workspace is a suggestion, as its `widen` is. Two sessions of one
agent are two parties. Every writer goes through the function, a hosted venue's
ledger included, so a wider agent role is a change here rather than at each call
site.

### One registry of kinds {#one-registry-of-kinds}

Every operation kind a project's log can hold has one entry in the kind
registry (`contextop.RuleOf`). Each entry declares:

- its effect: `none` (a run, evidence, working state), `suggestion` (stands as
  one whoever records it) or `governs` (establishes, changes or sets aside a
  rule, so `PersonDecides` applies);
- the need of its author: a store's custodian, the project's manager, the
  subject's custodian read through the operation it acts on (`NeedOf`), or each
  setting name's rule (`SettingRuleOf`);
- how far its effect reaches: the project, every project holding a shared
  concept, or the workspace;
- whether a refused write stands as a suggestion, and whether only the venue
  records it.

A kind the registry does not list is refused, and so is an operation whose
subject cannot be read: a target the log does not hold, an undecodable
payload, or a subject kind nobody declares. Needs are framework words; a venue
maps each to a permission of its own, so kapi and a hosted venue read one
table.

### Admission {#admission}

`contextop.Admit` judges an append to a project's log once, at admission, by
the effective principal at the place where the effect lands. Readers apply
what it recorded and never judge. For each operation it:

1. looks up the kind in the registry, and refuses a kind the registry does not
   list or one that only the venue records;
2. works out where the effect lands;
3. applies `PersonDecides` with the principal's actor, then checks the need at
   every project and coordinate the effect reaches.

A payload that names an agent or a tool narrows a person who pushed it, and
never widens anyone. A governed write its author may not make is a
suggestion, whoever the author is and on every path. Admission refuses a
viewer, unattributed input, unreadable input, and a write nothing governs
whose author lacks its need. A refused append writes nothing.

Admission is the venue's only writer of a project's log. A test
(`TestOnlyAdmissionWritesTheContextLog`) walks the server's source and fails
on a store put of context objects, a verdict or a first segment made outside
the package allowed to make it, so a new write path that goes around
admission fails it.

A pushed operation is its pusher's work or a delegate's. A venue that knows
its accounts refuses a fresh pushed operation whose person actor names
another account, or whose agent or tool ran for one
(`AdmitProject.Recorded`, `contextop.RefusedActor`). A name no account answers
to, such as the git identity a checkout records, passes, and so does an
agent's or a tool's own name. An operation the log holds already is not
checked again. A venue that cannot read its accounts accepts no recorded
name but the pusher's.

A recorded person's name is free text, so the venue never shows it as a
member. Whoever reads the venue's log reads a person actor under the name of
the member stamped on the segment's push, and a tool token's push as the
tool's, on behalf of the member who issued the token. The log keeps each
operation as it was pushed.

A judgement is upgraded and never downgraded. An operation the log holds as
a suggestion, sent again with the same bytes by a principal who may make it,
takes effect: the venue records a verdict that reinstates it
(`workspace.GateVerdictBy`) and an admitted marker. The verdict names the
member who reinstated it, and the ledger shows that member as the one who
decided the operation and the first pusher as the one who recorded it
(`Record.RecordedBy`). An operation in effect stays in effect whoever sends
it again, and other bytes under a held id are refused.

An answer stands or falls together. The operations of one decision, such as
keeping one side of a disagreement and dropping the other, and one write the
venue records in several projects' logs, are one answer
(`AdmitProject.Answer`, `admission.AdmitAnswer`). When any of them is beyond
its principal's reach, every governed operation of the answer is a
suggestion (`contextop.AsSuggestions`). A push carries many answers, and its
operations are judged one by one.

A venue runs it on a log transaction (`contextop.LogTx`: `Select` and `Put`).
On the server, `admission.Admit` writes the segment, a verdict for each
suggestion and a judgement for each admitted governed operation in one
transaction, on PostgreSQL and SQLite alike. A push, the push worker, the
server's context ledger, and the terms and voice writers append through it,
judged by the request's principal; the push worker reads the principal the
commit recorded. Every append takes the workspace's lock first, before a
store's own lock and before any project's, so two appends never wait on each
other in opposite orders. A terms or voice write in a workspace whose rows
are not yet folded from its projects' logs takes effect as it stands or not
at all, so only a person who holds the store's permission makes one there. A
settings write its author may not make is a suggestion as well; a pinned
collection, which governs nothing, belongs to the members who pin.

A checkout runs the same `Admit` on its own log (`host.AdmittedLog`). Every
append the context ledger or the projector makes is judged by the actor the
surface names: the actor a context operation carries, else the one the call
names (`contextop.WithActor`), else the command's actor. A checkout has no
member roles, so the principal holds every permission there
(`contextop.LocalAuthority`) and the judgement comes down to `PersonDecides`.
A person's write takes effect. An agent's or a tool's governed write stands
as a suggestion, named by a verdict the checkout records beside it, which
never leaves the machine (`projector.LocalKinds`). A write that names nobody,
an actor with no kind or a person with no name, is refused; a command names
its person by their version-control identity, or by their account on the
machine. The store writes that carry out a decision the log already judged,
landing a kept rule or taking out one that no longer binds, follow from that
decision and are recorded without a second judgement. The write is
conditional on the project's log not having moved since admission read it,
and is judged again when it has. Each store write records the actor it was
admitted as (`projector.Attribute`), as a context operation records its
author.

A checkout that shares its context through a remote that does not govern
what it holds (a directory, a git ref, a bucket, an imported bundle) pushes
its writes without its verdicts, and merges no verdict it pulls from one. It
judges what it pulls instead (`workspace.SyncOptions.Judge`,
`projector.JudgePulled`): each operation it does not yet hold, by the actor
the operation records, through `contextop.Judge` with the checkout's own
principal (`contextop.LocalPrincipal`). A person's write takes effect. An
agent's or a tool's governed write stands as a suggestion, as it did where it
was recorded, and so does a governed write that names nobody, one that
admission would refuse, and one of a kind the registry does not list. A store
write that carries out a decision is judged by its actor too: the cause it
names and the id it carries are what its writer declared, so only a person's
such write takes effect, and a rule an agent's session settled stands
established in the pulling checkout's log without reaching its stores until a
person keeps it. Every operation
whose id the log does not hold is judged, including one that would replace a
held operation at the same content address. The checkout records a verdict
naming the suggestions in the same append as the merge, and it stays on the
machine. A first pull from such a remote replays the log and installs none of
its checkpoints, which hold stores no judgement read. A sync with such a
remote and no judge pulls nothing.

Such a remote authenticates nobody. The actor an operation records is what
its writer declared, so anyone who can write to the remote can record
operations as a person, and they take effect on every checkout that pulls
them. The judgement keeps an honest checkout's agent and tool writes as
suggestions on its peers; governance against a writer who misstates the
actor holds only on a governed remote, which judges each push by the
member who made it.

### Governance writes {#governance-writes}

A project's governance is a chain of `governance.write` operations in its
log. Each carries the recipe's governance document and its recipe-owned
settings ([C-03](./c-03-context-store-and-graph.md#hosted-venue-governance)),
and names as its `Base` the governance write that was the head when its
author read it, or nothing for the first. The head is the last governance
write that no verdict demotes, in the order the venue accepted the log's
operations. Admission and the venue's projection both read that order and
never the writes' ids, which their writers choose. A governance write's id
must sort after its base, and may name an instant at most ten minutes past
the venue's clock (`contextop.RefusedOrder`), so the ids of a chain rise in
the order the venue admitted it. The registry lists the kind with
project reach and `manage_project` as its need (`contextop.NeedProject`).

Admission refuses a governance write whose `Base` is not the head
(`contextop.RefusedStale`), so two edits made over the same head do not both
land: the second is refused at append with the head it missed, and a person
reconciles the two. A write its author may not make, a narrowed token's, a
tool's or a claim's included, is stored as a suggestion: it moves no head and
changes no projection until a person who manages the project keeps it. A
suggestion sent again by such a person is reinstated only while its base is
still the head; one written over governance replaced since stays a
suggestion. The
venue's governance document and the project's converge policy,
`translate_after` level and term rules are written from the head, in the
transaction that admits it, and from nothing else. No rule ranks one value
of a setting as stricter than another: every change of governance needs the
same permission.

A checkout keeps the governance it last agreed with the venue: its digest
and the governance write that holds it (`host.GovernanceAgreement`). At a
push, kapi compares the recipe with that agreement and with the head its log
holds, pulling the project's context first whenever the answer would send or
withhold anything (`host.StageGovernanceWrite`):

- the head is the recipe's governance: the two agree;
- only the recipe moved since the agreement, or the venue holds no
  governance yet: the push carries a governance write over the head;
- only the head moved, or the checkout never agreed with a head it holds:
  the recipe is behind, and nothing is sent, because the venue is the
  project's governance source once it holds any;
- both moved: the push is refused with both digests, and a person decides.

The write travels as objects of the push's ledger part and is never recorded
in the checkout's log, so a refused write leaves nothing behind. The checkout
records the new agreement once the venue reports it applied the push.

### System writes {#system-writes}

The venue writes on its own account only a closed set of operations, each
with its provenance (`platstore.SystemOpKind`):

- a verdict (`workspace.OpGateVerdict`), which names the operations it
  judged;
- a project's first operation (`workspace.OpCreateProject`), which opens its
  log;
- a settling (`context.establish`), which Settle records over the operations
  the log holds and which carries their content address
  (`contextop.FollowsFromLog`);
- a scan filing (`terms.write`), which puts only the context scan's
  candidates, each term proposed, the scan named as proposer and the
  candidate limited to one project, and removes nothing
  (`platstore.IsScanFiling`).

Verdicts and judgements are written by admission itself, and the first
operation by the store that creates the project. A settling is appended
through admission as the system principal (`principal.SystemOf`), which holds
no permission: admission admits the batch only when every operation is a
settling that follows from the log, byte for byte, or a scan filing, and
records a judgement for it like any governed operation. The principal writes
only in the log of the project it names, a filing's candidates are limited to
that project, and a filing puts no concept that a write other than the scan's
has put or removed (`admission.ScanWork`). No person decides a
scan filing: the system principal's authority vouches for it
(`contextop.SystemAuthority`), so the candidates it files are rows, each a
proposal a member keeps or rejects. Each of these carries the server's mark
(`platstore.ServerPusher`), and a store refuses that mark on any object outside
the server's segments and judgements and on a segment holding any other
kind, or a terms write that is no scan filing. A reader counts an operation
as a system write only under the mark, in the server's segment, and of a
system kind (`admission.SystemWrite`). A terms write counts only when it is a
scan filing. The review deck reads a scan candidate as the scan's work only
when system writes alone put its concept in the log. The member whose request
started the scan, taken from the request's authenticated principal, directs
that work. A scan nobody requested leaves its candidates with no director, so
under the block policy nobody keeps them on its behalf.

Agent and tool work is kept on the `agent_authored` basis under every
separation-of-duties policy (`contextDeckCard.judge`). The member who directed
it is the member who pushed it, the person who recorded it, or the member who
requested the scan. With the policy off, or where that member is the
workspace's only member, their keep decides the item.

In a team under the warn or block policy, the directing member reviews the
work first. Their keep records an attestation on the `self_review` basis
(`contextop.BasisSelfReview`), which puts nothing in force and covers no
revision: `contextop.Reviews` leaves it out, and `contextop.SelfReviews` reads
it. The card leaves that member's deck and sessions. Another member sees it
with `self_review` naming who self-reviewed it and when, and their keep on the
`agent_authored` basis decides it. A self-review never counts as the peer
step, and the self-review keeps the wording as it stands.

Co-authorship is the pushing client's declaration, as a commit's
Co-Authored-By trailer is in git: an agent actor, the agent host a person
recorded from, and a file's git history all come from the client. It serves
attribution and filtering. What keeps a member's keep of their own
co-authored work visible is the audit log: every such keep, under every
policy, is recorded as a `context.self_review` event naming the member, the
item and its revision, the basis and the policy it was made under
(`Server.recordSelfReview`). A warn policy records no violation for it.

An agent a file's git history names, through a Co-Authored-By trailer for
example, was directed by the member who pushed the import, as an agent a
person ran or a token a member issued is. The deck and a review session
narrow to co-authored work with `?coauthored=agent`, and to the part of it
the reader directed with `?coauthored=mine`. The server applies the filter,
and the deck counts both. Under block, agent work that no record
links to a member has no keep basis. A person's own hand-written work is
refused under every policy unless they are the workspace's only member.

An item an import brought in is credited to the member the server stamped on
the write that first put it, when that write names the import as its cause
and the same member pushed both. A write from before imports named their
operation is credited to the member stamped on it. The git history a later
record of the same file by the same member carries (an import record that
`Attributes` the file, written once by `kapi store import` for an unchanged
file) is shown on the card: an agent it names co-authored the item, directed
by that member. Any
other operation under the mark takes no effect and suggests nothing, and
every governed operation, the settling included, takes effect only through
its judgement. No push may write under the server's writer name, and a store
refuses a context object that names nobody.

A claim token acts as the claim principal (`principal.ClaimOf`). It names no
member, writes only to the project it claims, and holds what bringing that
project's content needs (`principal.ClaimPermissions`): nothing that governs
terms, voice profiles, content memory, the project's settings or its
governance. What it would govern stands as a suggestion until a member
decides it.

### Effect reach {#effect-reach}

An operation of a project-reach kind lands in its project. A terms write lands
in its project and in every project that holds a concept it touches: a put, a
delete, either end of a relation it puts, and the ends of a relation it
deletes. A widened concept lands in every bound project. A voice profile or a
widening lands in the workspace and in every bound project. Admission reads
the landing from the logs of the workspace, counting every operation they
hold, so it never finds fewer projects than the write reaches. A touched
concept or relation that no project holds, and that the write cannot create,
refuses the write. The server records a terms write in the log of each bound
project it reaches, and a removal only in the logs that hold what it removes.
The workspace's lock holds while admission reads and writes.

### A reset goes back to an earlier point {#a-reset-goes-back-to-an-earlier-point}

`host.App.ResetContext` (`kapi context reset --before <point>`) rewinds a
project's context to how it stood before an agent session's first operation, a
date or instant, or one operation. `--dry-run` answers through
`ContextResetScope` without recording.

`workspace.SetAside`, which both readers of the log call, sets aside every
`context.*` operation and store write of the project from the named operation to
the reset. A reset inside a later reset's range is itself set aside. A
document's edits and review decisions are content, and a reset leaves them
alone.

Nothing is erased. The ledger folds a set-aside operation to `reset`, and a
projector rebuild skips it, starting from a checkpoint older than the reset or
from an empty store. A reset to before a reset takes it back, and a set-aside
suggestion keeps its evidence, so it is recognisable when it is made again.

### Operation ids {#operation-ids}

An operation id (`workspace.NewOpID`) leads with its time, so ids sort in the
order operations were accepted, and a log never mints one that sorts before an
id it holds. The id is the same in every log, so logs merge by union
(`workspace.Merge`) into one order on every machine
([details](../../implementation/context/context-operations.md#operation-ids)).

## Consequences {#consequences}

- Agents record suggestions during ordinary work without changing a build's
  result. People review them together, keep them by session, and reset the
  context to before a session when necessary.
- Every machine holding the same operations computes the same statuses, since
  settling and contest detection are functions of the log.
- The log is folded on every read rather than indexed. The ledger selects the
  `context.*` operations alone, so whatever else shares the log costs a fold
  nothing. An implementation that needs more adds an index behind `Ledger`
  without moving the model.

## Surfaces {#surfaces}

The command line divides by audience:

| Audience | Commands | What they do |
| --- | --- | --- |
| A person | `kapi context <path>`, `search` | read what applies |
| A person | `kapi rules`, `kapi context review` | keep, drop, choose a side, narrow, apply more widely |
| A person | `kapi context atlas` | lay out the whole context, over time and across its axes |
| A person | `kapi context suggest` | file what the files show as suggestions |
| A person | `kapi context reset --before <point>` | go back to an earlier point |
| A person | `kapi context sync` | pull, settle a merge, push |
| An assistant | `kapi context note`, `log` | record, and read back |
| Maintenance | `kapi store import`, `export`, `rebuild`, `locales` | the store itself |

Flags and tools are catalogued in
[Command and agent surfaces](../../implementation/context/context-operations.md#command-and-agent-surfaces).

Operations are what moves between machines. `host.App.SyncProjectContext`
(`kapi context sync`) pulls from the backend that `context.backend` in
`kapi.yaml` declares (a hosted venue; `local` has nothing to sync with), merges by
id, settles a merge when `--merged` names one, and pushes unless `--no-push` is
given. `kapi store export` and `import` carry the operations as one file
([C-03](c-03-context-store-and-graph.md)).

A hosted venue holds the log a project's machines push, as the segments of
the remote layout, and records its own operations through one ledger writer.
It reconstructs the project's context by folding that log
(`projector.ConceptsAsOf`, `projector.VoiceProfilesAsOf`), as a checkout reads
its own. Every write to the venue's terms and voice profiles appends the
operation a checkout records for the same write (`projector.TermsWrite`,
`projector.VoiceWrite`) to the log of each project it reaches, in the write's
transaction. An approval made at the venue records the fingerprint folded from
the log, so the decision context reconstructs it as a checkout's.

The venue's terms store is a projection of its projects' logs, as a
checkout's is of its own. A
write to it is checked against the rows, recorded, and then folded
(`projector.FoldTerms`); `termslog.Log` is the one writer of the rows. A concept
applies in the projects whose logs hold it, and across the workspace once a
person widens it (`projector.WidenConcept`).

A project has a log from the moment the venue creates it. The venue mints the
project's context key, or keeps the identity a checkout creating it names, and
opens the log with a segment of its own, under the server's mark, holding one
`workspace.OpCreateProject` operation, in the transaction that creates the
project. A project created
before then gets its key and that segment once, when the venue starts, and its
workspace's rows are then brought to the logs (below). Running the pass again
writes nothing. A terms or voice write that reaches no project with a log,
in a workspace with no project or limited to projects that hold no key, is
refused (`termslog.ErrNoProject`, `voicewrite.ErrNoProject`, 409). It would
take no effect, and the store writes no row of its own. Approving a hosted
context scan is the one write that creates the log it needs: in a workspace
with no project, the approval first creates the workspace's first project,
named for the workspace, when the caller may create projects, and records the
profile and the terms there.

The rows are what the admitted, judged operations of the logs fold to, and
nothing more. A row no admitted operation accounts for, such as one written
before every write was recorded or while a project of the workspace had no
log, is dropped when the rows are brought to the logs, for terms and voice
alike. The venue records nothing on its own account to keep it; a person
brings it back with a write that admission judges, such as a manager's push.
At start the venue rebuilds the rows of each workspace whose logs hold an
object under the server's writer name that no reader admits
(`UntrustedServerWorkspaces`): one stored with no mark before the server
marked its own, or an operation under the mark outside the system writes.

Each operation passes the one policy function once, when the venue accepts
it, under its recorded actor and its principal's permission where the write lands:
the project for a term, every project a concept applies in for a put of a
shared concept, every bound project for a voice profile, and the workspace
for a widening. A person who may make the write writes with effect. Any
other write, a pushed one included, is a suggestion until a person keeps or
drops it (`projector.KeepSuggestion`, `projector.DropSuggestion`). In the
same transaction the venue records an admitted marker naming each governed
operation it admitted, in a judgement object beside the log, and a verdict
naming each suggestion (see [Admission](#admission)). Every reader of the
venue's log reads it through the gate (`termslog.ReadGated`): the terms rows,
the governing context, the decision context, impact and navigation. The gate
(`termslog.Gate`) applies the recorded markers and verdicts. It judges
nothing and resolves no permission, so a role changed later changes nothing
an earlier write did. It fails closed: a governed operation no marker names
is a suggestion, and one whose change cannot be read is refused. The
server's mark admits only the system writes ([above](#system-writes)), and a
claim token's push is stamped with the claim, so a governed operation in it
is a suggestion.

A checkout reads the same records. A remote that reports itself `Governed`
lists its judgement objects under `judged/` beside the log
(`workspace.RemoteJudgedDir`), and a pull reads the ones it has not read. A
governed operation from such a remote takes effect only when a marker names
it (`workspace.Sync`). For one no marker names, the checkout keeps a verdict
of its own beside the segment, which every reader of its log applies. That
verdict never travels: the checkout notes it as one the remote holds, so no
push sends it. Its id sorts just after the operation it names, so a verdict
the venue records later, reinstating the operation, sorts after it and
applies. A pull from a governing remote through a projector that cannot say
which kinds the remote judges is refused. No push may write under
`judged/`.

Admission also decides a governing context operation (a keep, a drop, an
edit, an import, a widening, a reset) by the same function, with the
permission its subject needs. The venue accepts a pushed operation its pusher
may not make, and in the transaction that stores it records a verdict
(`workspace.OpGateVerdict`) in its own segment, naming each operation
admission refused. Every reader of the log treats an operation a verdict names as a
suggestion: `projector.FoldTerms`, `ConceptsAsOf`, `VoiceProfilesAsOf` and
the ledger, which marks it `Demoted`. A checkout pulls the verdict with the
log, and its projector folds again when a verdict names a write it had
applied, so a refused keep reads as a suggestion on the checkout that made
it. A push carrying a verdict is refused, the venue reads one only from its
own segment, and a workspace merges one only from a remote that reports itself
`Governed`. A checkout that shares its context any other way judges what it
pulls itself (see above).

An operation is attributed to the member who pushed the copy the venue
accepted first, and a governed operation with no member behind it takes
effect only through the marker admission recorded for it. Versions of a concept in two projects are ordered by when
the venue accepted them, never by the ids a client chose. Pushing needs a
permission that writes to the project; a member who can only view it pushes
nothing. Admission judges a write by the principal that made it, so an
operation a narrowed token pushes is demoted by the token's scopes as the
request was judged.

The principal (`principal.Principal`) is the one answer to who acts and what
they may do. It names a kind (person, tool, agent, claim or system), the
member, the tool and API token, and the agent session, and it holds the
effective permissions on the project the request names and in the workspace.
Each is the member's role where the effect lands, from a project membership or
the workspace role with the workspace's override, minus the deny rules and any
custody the plan suspends, intersected with the token's scopes and the
session's grant. A tool never holds review. A token whose scopes do not parse
is refused, never resolved to its role. A write that lands in another project
than the one the principal was resolved on is judged by the narrower of its
project and workspace permissions, and a write that lands in several projects
by the intersection over them. The venue resolves the principal once per
request, and the push worker reads the one the commit recorded in its manifest.
The review gate resolves the principal a stored write's stamp names, with the
same resolver. The kinds of operation, their effects and `PersonDecides` stay
in `core/contextop`.

The venue's voice profiles are a projection in the same way. A profile is
keyed by its name slug within the workspace, as a checkout keys it, and applies
across the workspace. A write is checked against the rows, recorded
(`voicewrite.Apply`), and folded (`projector.FoldVoice`) through the same gate.
`voicelog.Log` writes the rows and their versions. A profile's row is the
newest version, in accepted order, that the gate admitted; a write by someone
who may not manage voice in every bound project stands as a suggestion. A
profile the rows hold that no admitted operation records, such as one kept
from before profile ids were slugs, is dropped when the rows are brought to
the logs.

Project settings (`settings.write`) have no store at the venue: it folds them
from the log (`projector.SettingsAsOf`). The recipe-owned settings travel in
the governance write instead ([above](#governance-writes)). Pinned collections are settings, and
every one is shared with the project's team; there is no private collection to
share. The venue writes the `pinned.` namespace only through its own routes,
which record the signed-in member as the author, and refuses a push that
writes it. A collection's creator is the author of the write that created it
(`projector.SettingsFirstWritten`), and the creator or a member who manages
the project renames or deletes it.

The agent tools `context_note` and `context_session_summary` wrap host calls
and add no rule. Keeping, dropping, widening and resetting are left out of the
agent tool set ([S-03](../surfaces/s-03-agent-surfaces.md)). The MCP server
assigns the actor. Shell commands name a person by their git identity, so two
people on one team are two actors.

## See also {#see-also}

- [C-03: Context store and graph](c-03-context-store-and-graph.md): the
  operation log and the projector that replays it into the stores.
- [C-04: Block state and decisions](c-04-block-state-and-decisions.md): the
  unit-decision ledger this model follows.
- [C-06: Retrieval](c-06-retrieval.md): the answers and rules files that list
  established rules and notes.
- [C-08: Terms](c-08-terms.md): the store a kept word rule is written to.
- [S-07: Context-centric review](../surfaces/s-07-context-centric-review.md):
  the digest that reads these operations.
- [Context operations](../../implementation/context/context-operations.md): the
  record, settling, scope rules, ids and surfaces in detail.

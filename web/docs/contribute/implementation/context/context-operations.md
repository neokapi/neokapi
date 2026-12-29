---
id: context-operations
sidebar_position: 11
title: "Context operations"
description: "The operation record, how avoided forms are derived, how settling counts evidence, the review request, widening and narrowing, the as-of fold, operation ids, and the command and agent surfaces."
architecture: ../../architecture/context/context-operations.md
keywords: [context operations, operation log, settling, review, widen, narrow, reset, operation id, contextop, implementation note, neokapi]
---

# Context operations

Implements [Context operations](../../architecture/context/context-operations.md).

The architecture document describes the model. This note lists the fields, the
counting rules and the flags.

## Record fields {#the-record}

[`core/contextop/optypes`](https://github.com/neokapi/neokapi/blob/main/core/contextop/optypes/optypes.go)
defines the wire types a client can decode without importing the stores.
[`core/contextop`](https://github.com/neokapi/neokapi/blob/main/core/contextop/contextop.go)
owns the record and the ledger. The following fields describe a record
after a read. The log omits the fields computed during that read.

```go
type Record struct {
    ID          string               // the operation id, the same in every log that holds it
    Short       string               // its first ten characters, as a log line shows it
    Project     workspace.ProjectKey // the project whose work produced it; survives widening
    Actor       optypes.Actor        // person | agent | tool, a name, an agent's session
    Kind        Kind                 // see the AD's list of kinds
    Subject     optypes.Subject      // a term rule, a content-memory pair, a note
    Correction  *Correction          // the wording before and the wording after
    Evidence    []optypes.Evidence   // file, unit, quotation: where this was seen
    Basis       Basis                // the governance that applied when it was recorded
    Scope       Scope                // where it applies, and for how long
    Target      string               // the operation this one acts on
    Before      string               // the first operation a reset sets aside
    Note        string               // why, in the recorder's words
    At          time.Time
    Signal      *Signal              // the evidence a signal carries
    Because     []string             // the signals an establishment rested on
    Check       *CheckRun            // a check run an assistant's hook recorded
    Voice       *VoiceEdit           // what a whole-profile write changed
    Import      *ImportSource        // the context file an import read
    Attest      *Attestation         // what a person attested to having read
    Revision    string               // the revision an attestation names

    // Read-time fields
    Seq         int64                // position within this reading of the log
    RecordedBy  *optypes.Actor       // original pusher when another member reinstated the suggestion
    Status      optypes.Status
    Demoted     bool                 // the venue declined to admit the operation
    ContestedBy []string
    Established bool
    Standing    *Standing
}
```

Kinds persist as `context.<kind>`. `contextop.Kinds` lists them in reading
order.

### Check runs {#check-runs}

A `check` operation records one run of the project's checks for an assistant.
The Claude Code Stop hook runs the gates of `kapi check --ship` at the end of a
turn (`CheckRun.Hook` is `stop`), without the ship gate and the source gate. Its
PostToolUse hook runs `kapi check <file>` on
the one file that an edit wrote (`edit`). `CheckRun` contains the files that
the turn edited, the failing findings by file, rule id and quote, and whether
the run was clean.

The id is derived from the session and the event that triggered the run. For a
Stop hook run, the event is the transcript's last entry. Claude Code writes a
new entry after every Stop hook, so each Stop is a separate run. For an edit
hook run, the event is the tool call. A hook that runs twice for one event
records one operation. Check runs stay on the machine that recorded them
(`projector.LocalKinds`).

A failing finding counts as caught when one run reports it and the session's
next run on the same file does not find it. A Stop hook run covers every file.
An edit hook run covers its one file, and the findings whose rule the writing
check reports (`CheckRun.Covers`). `host.App.SessionOutcomes` computes the
count from the log. The count is not stored.

### Voice edits and imports {#voice-edits-and-imports}

Every write of a voice profile records an `edit` with a `VoiceEdit`. The
`VoiceEdit` contains the profile id, the fields that changed, the previous
profile as YAML, and a fingerprint of the profile after the write. Dropping
the edit restores the previous profile, but only if nothing has written the
profile since. A server records the same operation in the transaction
that writes the profile.

A suggested edit has a `voice.write` beside it that contains the whole profile
and is not in force. `projector.WaitingVoice` reads the writes that wait, and
`rulesview` matches each to its edit by the fingerprint. The match ignores the
profile id, because a store may have given the profile an id of its own.
`contextop.MergeVoice` applies the fields the edit changed to the profile as it
is now. Accepting the edit records a `keep` of it and a `voice.write` of the
merged profile, which settles the one that waited. In each project's log, that
write lists the fields it changes there. An edit that arrived without
its `voice.write` shows its changes and cannot be accepted, because a record
shortens long values.

A question lists its fields with `contextop.VoiceDiff`, which has no cap on
their number or length. `VoiceQuestion.Revision` is a hash over the fingerprints
of the two profiles and the ids of the settled records. `POST …/decide` and the
desktop's `DecideRule` take it as `revision` and compare it with
`VoiceQuestion.Shown`. On the server, `voicesReadBy` picks the profiles a
question is read against: all of the workspace's for a member who may view
content in the workspace, and otherwise the ones the project follows.

An `import` has an `ImportSource` and one evidence entry. The `ImportSource`
contains the kind (terms, memory, voice or decisions), the project-relative
path and the number of items. The evidence entry contains the path and the
`sha256:<digest>` of the bytes read.

### Attestations {#attestations}

An `attest` operation has an `Attestation`. It contains the item (`op`,
`concept` or `voice_rule`), the revision read, the verdict `keep`, and a
`ReviewBasis`. The writer that records the operation sets the basis. The
reviewer never sets it. Only a person can attest.

| Basis | What the person reviewed |
| --- | --- |
| `peer` | another person's item |
| `agent_authored` | the work of an agent or a tool |
| `self_review` | the work of an agent they directed, where a peer decides. It covers no revision |
| `self_warned` | their own item, where the policy lets authors decide |
| `unknown_author` | an item with no recorded author |
| `solo_owner` | an item that nobody else could review |

`kapi context log` adds `[their own item]`, `[no recorded author]` or
`[the only reviewer]` to the last three.

## Term rules from an observation {#term-rules-from-an-observation}

`kapi context note --term Quickcast --instead-of "Quick cast"` records the form
that the project uses and a form that it avoids. `contextop.AvoidedForms`
derives the other forms without a model. It takes the `--instead-of` forms,
then the spacing, hyphen and capitalisation variants of a compound. The rule
above avoids `Quick cast`, `Quick-cast` and `QuickCast`.

The parts of a compound come from the term's own spaces, hyphens and case
changes. For a closed word such as `Quickcast`, they come from an
`--instead-of` form that splits it. A lower-case phrase such as
`content memory` yields only `content-memory`. For a word with no parts, the
avoided forms are the `--instead-of` forms. The first avoided form becomes the
rule's term, and the others become its forms. If the avoided forms differ from
the term only in case, the rule matches case-sensitively. So the rule about
`quickcast` never matches `Quickcast`. kapi rejects an observed term with no
form to avoid.

### Forms of a word {#forms-of-a-word}

The forms of a rule from the log are other words, so the inflected forms of
those words are in a field of their own: `TermRule.WordForms`, a list of
`FormOffer{Word, Form, Replacement}`.

`profile.OfferForms(rule, used, taken)` makes the offer. For each word to avoid
it takes the regular forms from `check.RegularForms` and pairs each with the form
of the replacement that has the same ending. `used` reports whether the project's
text has a form, and `taken` whether a form is a word of another rule or term.
The offer has:

- the form in -s, -es or -ies of each word;
- the forms in -ed and -ing, when the text has one of the two or the word ends in
  *-ize* or *-ify*;
- a form without a replacement, when the replacement is irregular
  ("purchased" for "buy");
- nothing for a word with a capital, a phrase with a preposition, a common
  adjective or adverb, a word without a plural, or a word with an irregular one.

A rule that avoids a name to keep or writes one gets no offer
(`rulesview.OfferedForms`). A name to keep is a term of a do-not-translate concept
that a text may use (`terms.EnglishNames`).

A suggestion can list a regular form as a word of its own: `--instead-of client
--instead-of clients`. `TermRule.WithListedForms` moves the form to
`TermRule.WordForms`, with a replacement of its own ("guests"), and the offer has it.
A plural that is listed alone becomes a form of its singular (`check.Singular`). The
list stays as it is when the replacement is a plural too, and
when the spelling does not show the singular ("buses" beside "houses").

A new observation is recorded in this form. `rulesview.AsAsked` applies the same to a
suggestion that an earlier version recorded or a pull brought, wherever a question,
a card or a keep reads it, and the record stays as it is. It changes no rule that
somebody has decided about, and no correction. A rule that was kept with both words
has two terms in the terms store. There, `terms.SourceWordRules` and `terms.Locate`
read *clients* as a form of *client*: a fix writes "guests" when the terms list that
form of "guest", and otherwise nothing.

`core/check/englishforms.txt` contains the words that the spelling rules get
wrong: words without a plural, irregular plurals and verbs, common adjectives, and
exceptions of spelling such as a doubled last letter or a plural whose singular ends
in *-e* ("caches"). It was written for
kapi from general knowledge of English. The spellings that `RegularForms` gives
were compared with the en_US dictionary of LibreOffice. No entry was copied from
that dictionary or from any other list. `core/check/regularforms_test.go` reads
the file.

`rulesview` adds the offer to the question (`Decision.Also`), and each surface
returns a `rulesview.FormAnswer{Forms, Exact}`. The zero value adds no form, and the
forms that the author listed stay. `profile.AcceptForms` drops a form that `OfferForms` would not give, so a
client cannot add a word of its own. On the wire, `word_forms` contains the forms
that were shown and left in, and `exact` is `true` when one was left out. Without
`word_forms` there is no answer. Only `exact` takes a form out that the author listed.

A keep writes each form onto the term it belongs to (`terms.AddForms`), and a drop
of the rule takes them out again.

The forms that a set of questions can offer are known before the terms are read
(`rulesview.PossibleForms`). The server therefore looks up only those forms and the
words of the questions in the project's terms (`rulesview.WordsToLookUp`,
`termscope.ConceptsSpelled`), and `rulesview.Known` compares them. With no possible
form, the server reads no terms.

`ContextOperation.AlsoAsked` lists the offer
for a suggestion that was just recorded, without the forms that depend on the
project's text (`host.App.WithAskedForms`).

## Settling {#settling}

`contextop.settle` runs inside the fold, after every person's decision and
before disagreements are marked. It groups suggestions that state the same
rule. Such suggestions have the same form to use, share a form to avoid, and
apply at overlapping points.

| Signal | Recorded as | Effect |
| --- | --- | --- |
| A person keeps it | `keep` | Establishes it at once |
| A correction toward it, by a person or by an agent recording what the person changed | `correct` | Person signal |
| The change reached the default branch | `signal`, source `merge` | Person signal |
| Another session records the same rule | `observe` | Standing only |
| The preferred form appears in the content | `signal`, source `usage` | Standing only |
| An agent's applied edit writes the preferred form | `signal`, source `applied` | Standing only |
| A correction away from it | `correct` | Against |
| Its author withdraws it | `withdraw` | Against |
| The content moves to a rejected form after it was recorded | `signal`, source `usage` | Against |

The group shares one standing. Each member settles on the person signals
recorded within its own scope. A correction counts for a member whose scope
covers the correction's point (`seenWithin`). A merge signal refers to the
member whose scope contains the changed files. A suggestion's source
correction does not count as evidence for that suggestion alone.

`Ledger.Settle` records an `establish` for each suggestion that the log
supports and that no `establish` targets yet. The record has the actor
`tool settle`, the suggestion as its target, and the person signals in
`Because`. Its content address is derived from the target and that evidence.
So two machines that settle the same log record one operation.

`Record.Standing` contains the counts. Surfaces show them as counts:
`seen in 3 sessions · 14 of 15 uses in docs/ · merged in #412`.

### Where signals are recorded {#where-signals-are-recorded}

- **Merge.** `kapi context sync --merged <range>` (`host.App.SettleContext`)
  reads the diff of the range inside the project. For each suggestion whose
  scope covers a changed file, it counts two things: added lines with the
  preferred form, and removed lines with a rejected form. If either count is
  above zero, the suggestion gets a `signal`. The signal records the commit,
  the pull request and the merger. The pull request comes from `--pr`, or from
  a squash or merge subject. The address covers the suggestion, the commit and
  the counts, so settling a range twice records nothing new.
  `SyncProjectContext` runs this step between its pull and its push.
- **Usage.** A whole-project `kapi check` and `kapi up` count the uses of the
  preferred form and of the avoided forms. They count for each suggestion and
  established rule whose scope covers the content. When the counts differ from
  the latest recorded counts, they record a `usage` signal as tool `check`. A
  check of named files or of a diff records no signal. For an established rule,
  drift is a later count in which a rejected form appears more often than when
  the rule came into force. The review digest reports drift.
- **Applied.** An agent's edit through `kapi apply` or `apply_edits` records an
  `applied` signal as tool `apply`, for each suggestion whose preferred form the
  edit writes.

## Review {#review}

`host.App.DecideContextReview` takes one round (`ContextReviewRequest`: `Keep`,
`Drop`, `Choose`, `Session`, `WidenTo`, `Replacement`, `Advisory`, `ValidFrom`,
`ValidTo`, `Note`). It records the choice first, then the drops, then the
keeps. So a keep never conflicts with a rival that the same round drops.
`ChooseContextSide` drops the rivals and keeps the chosen side, with one
operation per step. A digest item has the fields `Droppable` and `Widenable`.
`DropContextOperation` removes a dropped rule from the stores.

`host.App.NarrowRule` (`kapi rules narrow <id> --to <collection|folder>`) adds
the coordinates of the point that a collection or folder resolves to. It then
records a keep at that scope. The rule's concept moves with it. kapi rejects a
collection or folder that adds no coordinate.

## Scope {#scope}

### Widening {#widening}

Use `kapi context review --keep <id> --widen-to <where>`. On an established
rule, the same flags record a `widen`.

| `--widen-to` | Removed from the scope | Where the rule then applies |
| --- | --- | --- |
| an axis, such as `channel` | that axis; `product` drops the profile too | every value of the axis, at the rest of the point |
| `project` | the profile and the axes it derives (`product`, `channel`) | every point of the project |
| `workspace` | the profile, its axes and the project | every project of the workspace |

An axis that no profile derives, such as a declared brand, stays in the scope
for `project` and `workspace`. `ContextWidenOptions` lists the widening
options for a subject. A note gets only its axes as options. kapi rejects a
request to widen a note to the workspace before it records anything.

Workspace rules are `workspace.Rule` rows in `workspace.db`. Each row has an
id, a kind, the source project and an opaque JSON payload. A project's own term
takes precedence over a workspace rule for the same term. kapi writes the
widened rule as a `rules.write` operation under the project where the decision
was made, so the rule syncs with that project.

### Concept scope for a rule {#a-rules-concept-at-its-point}

Suppose a rule's evidence was found where a profile applies. When a person
keeps the rule, or the rule settles, kapi writes the concept with
`terms.PropProfile` and `terms.PropCoordinates`
(`channel=app,product=quickcast`). `projectConcepts` keeps the concepts that
apply at a point (`terms.AtPointIn`, through `StoreSelection.Holding`). A
concept applies when it is scoped to no profile or to the governing profile,
and to no coordinates or to coordinates that contain the point.

### Narrowing a submission {#narrowing-a-submission}

A note, a correction or a suggested rule gets the point that its evidence
resolves to (`basisAt` in `host/contextops.go`). These inputs can narrow it:
`kapi context note --point axis=value` (repeatable), `point` on MCP
`context_note`, and `ContextObserveRequest.Point` or
`ContextCorrectRequest.Point`. For each given axis:

- the value must be valid for the axis type in `kapi.yaml`;
- if the evidence's point sets the axis, the new value must be within it;
- if it does not, the axis is added;
- kapi rejects `product` and `channel`, because the evidence's file sets
  them. The error gives that file.

### Typed coverage and overlap {#typed-coverage-and-overlap}

`Scope.CoversIn(space, point)` is true when, on every axis in the scope, the
point's value is within the scope's value (`axis.Space.Contains`). An untyped
axis compares by equality. `Scope.Covers(point)` is `CoversIn(nil, point)`.
`Ledger.WithAxes` gives the fold the space of each project, and overlap uses
`axis.Space.Overlaps`. `App.contextLedger` builds every ledger. It takes the
axis types of a project from the `kapi.yaml` of a checkout that the workspace
registry lists on this machine. It caches the types by the project manifest's
modification time.

### Windows {#windows}

`Scope.ValidFrom` (inclusive) and `ValidTo` (exclusive) parse as a bare date or
an RFC3339 instant (`project.ParseValidityBound`). They are set by
`--valid-from`/`--valid-to` on `kapi context note` and `review --keep`, and by
`valid_from`/`valid_to` on MCP `context_note`. `Scope.InForce(at)` tests an
instant, and `ResolveRequest.At` passes the instant in. Keeping writes the
window to the term's `Validity`, and `terms.InForceAt` filters terms at an
instant.

## Reading the log as of an instant {#reading-the-log-as-of-an-instant}

`Ledger.RecordsAsOf(ctx, at, f)` folds only the operations accepted at or
before `at`. It computes `workspace.SetAside` over that prefix. The instant is
an argument and not a `Filter` field, because it changes which operations
fold.

`Ledger.Histories(ctx, f, limit)` folds the log as of every distinct instant
at which the log accepted an operation of the project. It reports the first
status of each subject and every change. The cost grows with the square of the
log length. So beyond `limit` instants (`HistoryLimit`, 500), it reports only
the first and current status of each subject, and marks the result as
incomplete.

## Imports in the store {#imports-in-the-store}

An import writes each file as one projector batch. The batch has one store
operation per store it writes, with large payloads in a blob.
[Context operations](/contribute/architecture/context/context-operations)
describes which files an import reads, and when.

## Operation ids {#operation-ids}

`workspace.NewOpID` writes 24 characters of lower-case Crockford base32 (no
`i`, `l`, `o`, `u`). The first eight characters encode the milliseconds since
2026-01-01 UTC, and the other sixteen are random. If the clock has not passed
the newest id, the time part is set to one millisecond after it.
`workspace.Merge` unions logs by id. An operation may have a content address.
If two machines recorded one address under different ids, the older id wins.
The local backend stores an arrival position next to the id. `Head` returns
this position, and `Since` reads from it.

`workspace.ShortOpID` shows ten characters. Every verb resolves an unambiguous
prefix. An ambiguous prefix fails with `workspace.AmbiguousOpIDError`, which
lists the candidates.

## Cost {#cost}

The ledger selects only `context.*` operations (`Backend.Select` with a kind
prefix, from an index on the kind). Contest detection compares only rules that
share a form. With 13,000 other operations and 500 to 800 context operations,
sixteen concurrent agents record an observation with a p99 of 32 ms.

## Admission on the server {#admission-at-a-venue}

This section gives the detail for
[Admission](../../architecture/context/context-operations.md#admission),
[Governance writes](../../architecture/context/context-operations.md#governance-writes),
[System writes](../../architecture/context/context-operations.md#system-writes) and [Surfaces](../../architecture/context/context-operations.md#surfaces).

### Log transaction {#the-log-transaction}

A server runs admission on a log transaction (`contextop.LogTx`: `Select` and
`Put`). On the server, `admission.Admit` writes three things in one
transaction: the segment, a verdict for each suggestion, and a judgement for
each admitted governed operation. This works the same on PostgreSQL and
SQLite. A push, the push worker, the server's context ledger, and the terms
and voice writers all append through it. Admission checks each append against
the request's principal. The push worker reads the principal from the commit.
Every append takes the workspace's lock first, before a store's own lock and
before any project's lock. So two appends never wait on each other in
opposite orders.

Admission is the only code on the server that writes a project's log. A test
(`TestOnlyAdmissionWritesTheContextLog`) walks the server's source. It fails
on a store put of context objects, a verdict or a first segment outside the
package that is allowed to make them. So a new write path that bypasses
admission fails the test.

### Governance write ids {#governance-write-ids}

The id of a governance write must sort after its base. Its instant may be at
most ten minutes after the server's clock. Admission rejects a later id with
`contextop.RefusedOrder`.

### What a governance write has taken in {#governance-taken}

`governanceNotTaken` (`host/governancechange.go`) compares three governance
documents: the one the checkout last agreed with, the head and the one in
`kapi.yaml`. It descends into objects, and into a list whose entries each have
a name of their own. A field that the head changed and that has another value
in `kapi.yaml` is a conflict. The project settings beside the document are
compared the same way, under the `kapi.yaml` field each comes from. A checkout
whose log lacks the write it last agreed with cannot compare, and keeps the
conflict.

A list is compared by what the head did to it (`project.ListChange`): an entry
the head added must be in `kapi.yaml`, and one it removed must not. When the
head only changed the order, `kapi.yaml` must have that order. An entry only
`kapi.yaml` has is no conflict. This applies to a list of plain values, such
as the target languages, and to the names of a list with named entries, such
as the collections. A list that repeats an entry, or whose entries are objects
without names, is compared as a whole.

A pull writes a change of the target languages by the same rule
(`takeLanguages` in `host/venue/source`): it applies what turned `was` into
`value` to the list in `kapi.yaml`. Without `was`, a list with a language of
its own is left as it is and reported.

### Store writes of an answer {#store-writes-of-an-answer}

This section gives the detail for
[Answers given on a server](../../architecture/context/context-operations.md#an-answer-takes-effect-where-it-is-given).

`projector.WithRule` returns the change that puts a rule in a project's terms,
and `projector.WithoutRule` the change that takes it out. Both read the rule and
the concepts, and write nothing. `terms.Place` finds the concept that a word
joins, or opens one at the rule's point. The id of a new concept is derived from
its words, so a checkout and a server that keep the same rule write the same
concept. The checkout calls them from `contextOpsSession.landAt`, and the server
from the carrier in `admission/carryout.go`.

On the server, `AdmitAnswer` and the release of an approved push read which rules
apply before and after the operations. The carrier adds a `terms.write` for each
difference that the terms do not show yet, or a `rules.write` for a rule of the
whole workspace. For a release it compares after all released operations, so a
write that the push brought counts, even if it comes after the keep.

A rule that an agent wrote with `kapi apply` does not pass the gate and waits as
a suggestion. `ProjectLog.ledger` reads such an operation only once an admitted
one refers to it, for example its keep. A correction that still waits is
therefore no evidence for any rule.

The operations and the writes are admitted as one answer. The writer name of
their segment is the server's own, and a push under that name is rejected. So
the cause recorded in such a write can be trusted. When a member wrote a term in
a checkout, the write counts as settled by its rule only if the same member's
answer was admitted and the term reads as the rule gives it.

`admission.CarryOutPast` handles the answers of older logs. The server calls it
for each project whose `rules_carried_at` is empty, in one transaction per
project, which also sets the column. The first run begins ten minutes after the
start, so that a rolling deployment has ended. A project that fails is tried
again an hour later, and the others go on. Servers that run side by side take
turns at a project's lock, and the second one finds the column set. The server
logs how many rules of a project it put in force, took out and left waiting.

For a decision that a push brought, the carrier also reads who wrote its words
(`sentWords`). A write that somebody made after the decision stays if the terms
still have the effect of the rule, with the same word to write instead. A rule
that records no status takes the one its push gave the word to write, so a word
entered as `approved` does not become `preferred`. Everything else is written as
in the rule, and the difference shows it.

What waits is decided on the governed rules (`admission.InForce`). What a reviewer
is shown (`admission.Changes`) contains each term with its whole standing instead
(`InForce.withStandings`): its status, forms, note, period, kind of text and point.
`markStated` sets `Difference.Stated` on a term that a ledger rule of the same
change states. It renders the terms that `projector.WithRule` writes for the rule
where the project has none, and compares the whole of both, so a new field of a
term counts as a difference until a rule can contain it. A form of the word to
avoid that is in the rule is no difference.

A `log.release` with `terms: true` lists what its operations change together with
the store writes that its approval adds. One without the field comes from a server
that listed governed terms alone and added no writes. `termspush.ReleaseNow`
compares either list with what the operations change now. For a release without the
field it reads the differences as that server listed them
(`admission.EarlierRule`), and a term that is not in the list counts as shown if it
is `Stated`, by a rule that then has to be in the list itself.

An operation of the change-set about terms alone repeats what the release does.
The merge checks it after the release (`knowledge.Engine.written`), and not
against the term as it was when the operation was written: the digest already
binds the approval to what the term is now.

### Co-authorship filters {#co-authorship-filters}

The deck and a review session filter to co-authored work with
`?coauthored=agent`. They filter to the part of that work that the reader
directed with `?coauthored=mine`. The server applies the filter, and the deck
shows both counts.

### Opening a project's log {#opening-a-projects-log}

A project has a log from the moment the server creates it. In the transaction
that creates the project, the server does two things:

- It creates the project's context key, or keeps the identity given by the
  checkout that creates the project.
- It opens the log with its own segment, under the server's mark. The segment
  contains one `workspace.OpCreateProject` operation.

An older project without a key and a log gets both once, when the server
starts. The server then brings its workspace's rows to the logs
(see below). Running the pass again writes nothing.

The server rejects a terms or voice write that reaches no project with a log
(`termslog.ErrNoProject`, `voicewrite.ErrNoProject`, 409). This happens in a
workspace with no project, or when the write is limited to projects without a
key. Such a write would have no effect, and the store writes no row of its
own. Approving a hosted context scan is the only write that creates the log it
needs. In a workspace with no project, the approval first creates the
workspace's first project, if the caller may create projects. The project
gets the workspace's name. The approval then records the profile and the
terms there.

### Unaccounted rows {#unaccounted-rows}

The rows contain exactly what the admitted, judged operations of the logs fold
to. Some rows have no admitted operation behind them. Examples are rows
written before every write was recorded, or while a project of the workspace
had no log. The server drops such rows when it brings the rows to the logs, for
terms and voice alike. The server records nothing on its own account to keep
such a row. A person can restore it with a write that passes admission, such as
a manager's push.

At start, the server rebuilds the rows of each workspace whose logs contain an
object that no reader accepts under the server's writer name
(`UntrustedServerWorkspaces`). This is either an object stored without a mark
before the server marked its own objects, or an operation under the mark that
is outside the system writes.

### Judgement objects on a remote {#judgement-objects-on-a-remote}

A checkout reads the same records. A remote that reports itself as `Governed`
lists its judgement objects under `judged/`, next to the log
(`workspace.RemoteJudgedDir`). A pull reads the objects that it has not read
yet. A governed operation from such a remote takes effect only when a marker
refers to it (`workspace.Sync`). For an operation without a marker, the
checkout keeps its own verdict next to the segment. Every reader of the
checkout's log applies that verdict. The verdict stays on the checkout: the
checkout records it as already present on the remote, so no push sends it.
Its id sorts just after the operation it refers to. So a later server verdict
that reinstates the operation sorts after it and applies. kapi rejects a pull
from a governing remote through a projector that cannot report which kinds of
operation need such a verdict. No push may write under `judged/`.

## Command and agent surfaces {#command-and-agent-surfaces}

| Command | Flags | Records |
| --- | --- | --- |
| `kapi context note` | `--term`, `--instead-of`; `--from`, `--to`, `--suggest`; `--withdraw`; `--point`; `--valid-from`, `--valid-to`; `--seen-in`, `--quote`, `--why` | `observe`, `correct`, `withdraw` |
| `kapi context log [id]` | `--status`, `--session this`, `--actor`, `--since`, `--subjects`, `--limit` | nothing |
| `kapi context review` | `--keep`, `--drop`, `--choose`, `--use`, `--advisory`, `--widen-to`, `--valid-from`, `--valid-to`, `--session`, `--note`, `--peek` | `keep`, `drop`, `widen` |
| `kapi rules` | `--keep`, `--drop`, `--later`, `--choose`, `--use`; `list`, `keep`, `drop`, `narrow`, `find` | `keep`, `drop` |
| `kapi context suggest` | `--ai`, `--dry-run` | `observe` as tool |
| `kapi context reset` | `--before`, `--dry-run` | `reset` |
| `kapi context sync` | `--merged`, `--pr`, `--merger`, `--no-push`, `--no-files`, `--files-only` | `signal`, `establish` |
| `kapi store import` | `--force` | `import` |

A log line prints the kind once. It marks a contested entry with
`[contested by #0n79tw5k9s]`, and ends a suggestion's line with its standing.
`kapi context review` moves a per-machine "since you last looked" marker.
`--peek` leaves the marker in place.

There are two agent tools:

- `context_note` records an observation; a person's change with `from`, `to`
  and `suggest`; a `withdraw`; and `point`, `valid_from` and `valid_to`.
- `context_session_summary` reports what one session recorded, and ends with
  the `kapi context review --session <id>` command.

`context_note` rejects a term rule or a change without a `path` or a `quote`.

`RecordContextObservation` and `RecordContextCorrection` record the file of each
piece of evidence by its path in the project (`evidencePath`). An absolute path
is compared with symbolic links resolved. A relative one is read from the working
directory when a file is there, and from the project's root otherwise. The
evidence of a change set follows the same rule when an operation records it
(`setEvidenceInProject`). kapi rejects a file outside the project.

Both also find the block of each
quote (`withBlocks`) and set `Evidence.Unit` to its key. `kapi context suggest`
sets it from the block it counted in. An operation recorded without a block is
read by its quote: `rulesview` looks for the one block of the file that contains
it. The block recorded comes first while it still contains the quote.

The MCP server sets the actor: kind `agent`, the name from the client's
`initialize`, and one session per server process. It rejects an actor
argument. Shell commands detect the actor from the environment. A person is
identified by git `user.email`, or by `user.name` when no email is set.

The host API (`host/contextops.go`, `host/contextreview.go`,
`host/contextreset.go`, `host/rules_decide.go`) takes typed requests and returns
typed results with no flag sets.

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

The AD states the model; this note names the fields, the counting rules and the
flags.

## The record {#the-record}

`contextop.Record` (`core/contextop`) is one recorded change. The payload a log
stores is the record without its folded fields.

```go
type Record struct {
    ID          string               // the operation id, the same in every log that holds it
    Short       string               // its first ten characters, as a log line shows it
    Project     workspace.ProjectKey // the project whose work produced it; survives widening
    Actor       Actor                // person | agent | tool, a name, an agent's session
    Kind        Kind                 // see the AD's list of kinds
    Subject     Subject              // a term rule, a content-memory pair, a note
    Correction  *Correction          // the wording before and the wording after
    Evidence    []Evidence           // file, unit, quotation: where this was seen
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

    // Folded from the log on every read, never stored:
    Status      Status
    ContestedBy []string
    Established bool
    Standing    *Standing
}
```

Kinds persist as `context.<kind>`. `contextop.Kinds` lists them in reading
order.

### Check runs {#check-runs}

A `check` operation records one run of the project's checks for an assistant.
The Claude Code Stop hook runs `kapi check --ship` as a turn ends
(`CheckRun.Hook` is `stop`). Its PostToolUse hook runs `kapi check <file>` on
the one file an edit wrote (`edit`). `CheckRun` holds the files the turn
edited, the failing findings by file, rule id and quote, and whether the run was
clean.

The id derives from the session and the event the run answered. For a Stop hook
run that is the id of the transcript's last entry, which Claude Code writes
after every Stop hook, so each Stop is a run of its own. For an edit hook run it
is the id of the tool call. A hook that runs twice for one event records one
operation. Check runs stay on the machine that recorded them
(`projector.LocalKinds`).

A failing finding that one run reports and the session's next run on the same
file does not find counts as caught. A Stop hook run covers every file. An edit
hook run covers its one file and the findings whose rule the writing check
reports (`CheckRun.Covers`). `host.App.SessionOutcomes` derives the count from
the log; nothing stores it.

### Voice edits and imports {#voice-edits-and-imports}

Every write of a voice profile records an `edit` carrying a `VoiceEdit`: the
profile id, the fields that changed, the profile as it stood before (as YAML)
and a fingerprint of the profile the write left. Dropping the edit restores the
previous profile only while nothing has written the profile since. A hosted
venue records the same operation in the transaction that writes the profile.

An `import` carries an `ImportSource` (terms, memory, voice or decisions; the
project-relative path; the number of items) and one evidence entry with the path
and `sha256:<digest>` of the bytes read.

### Attestations {#attestations}

An `attest` operation carries an `Attestation`: the item (`op`, `concept` or
`voice_rule`), the revision read, the verdict `keep`, and a `ReviewBasis`
(`peer`, `agent_authored`, `solo_owner`, `self_warned`). The writer that
records it decides the basis; the reviewer never chooses it. Only a person
attests.

## Term rules from an observation {#term-rules-from-an-observation}

`kapi context note --term Quickcast --instead-of "Quick cast"` records the form
the project uses and a form it avoids. `contextop.AvoidedForms` derives the rest
with no model: the `--instead-of` forms, then the spacing, hyphen and
capitalisation variants of a compound. The rule above avoids `Quick cast`,
`Quick-cast` and `QuickCast`.

A compound's parts come from the term's own spaces, hyphens and case changes,
or, for a closed word such as `Quickcast`, from an `--instead-of` form that
breaks it. A lower-case phrase such as `content memory` yields only
`content-memory`. A word with no parts avoids what `--instead-of` lists. The
first avoided form becomes the rule's term and the rest its forms. A rule whose
avoided forms differ from the term only in case matches as written, so the rule
about `quickcast` never fires on `Quickcast`. An observed term that names
nothing to avoid is refused.

## Settling {#settling}

`contextop.settle` runs inside the fold, after every person's decision and
before disagreements are marked. It groups suggestions that state one rule: the
same form to use, a form to avoid in common, at points that meet.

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

The group shares one standing. Each member settles on the person signals seen
where that member holds: a correction counts for a member whose scope covers
the correction's point (`seenWithin`), and a merge signal names the member whose
scope the changed files sat in. The correction a suggestion was drawn from is
not evidence for that suggestion alone.

`Ledger.Settle` records an `establish` for each suggestion the log supports and
no `establish` names yet: actor `tool settle`, the suggestion as target, the
person signals in `Because`. Its content address derives from the target and
that evidence, so two machines settling one log record one operation.

`Record.Standing` carries the counts. Surfaces show them as counts:
`seen in 3 sessions · 14 of 15 uses in docs/ · merged in #412`.

### Where signals are recorded {#where-signals-are-recorded}

- **Merge.** `kapi context sync --merged <range>` (`host.App.SettleContext`)
  reads the diff the range made inside the project. For each suggestion whose
  scope covers a changed file it counts added lines that write the preferred
  form and removed lines that held a rejected one. A suggestion with either
  count above zero gets a `signal` naming the commit, the pull request (read
  from a squash or merge subject when `--pr` is not given) and the merger. The
  address covers the suggestion, the commit and the counts, so settling a range
  twice records nothing new. `SyncProjectContext` runs it between its pull and
  its push.
- **Usage.** A whole-project `kapi check` and `kapi up` count, for each
  suggestion and established rule whose scope covers the content, the uses of
  the preferred form and of the avoided forms, and record a `usage` signal as
  tool `check` when the counts differ from the latest recorded. A check of named
  files or a diff records none. For an established rule, a later count that
  writes a rejected form more often than the count at the time the rule came
  into force is drift, which the review digest reports.
- **Applied.** An agent's edit through `kapi apply` or `apply_edits` records an
  `applied` signal as tool `apply` for each suggestion whose preferred form the
  edit writes.

## Review {#review}

`host.App.DecideContextReview` takes one round (`ContextReviewRequest`: `Keep`,
`Drop`, `Choose`, `Session`, `WidenTo`, `Replacement`, `Advisory`, `ValidFrom`,
`ValidTo`, `Note`) and records the choice, then the drops, then the keeps, so a
keep never meets a rival the same round drops. `ChooseContextSide` drops the
rivals and keeps the chosen side, one operation per step. A digest item carries
`Droppable` and `Widenable`. `DropContextOperation` takes a dropped rule back
out of the stores.

`host.App.NarrowRule` (`kapi rules narrow <id> --to <collection|folder>`) adds
the coordinates of the point a collection or folder resolves to, and records a
keep at that scope. The rule's concept moves with it. A place that adds no
coordinate is refused.

## Scope {#scope}

### Widening {#widening}

`kapi context review --keep <id> --widen-to <where>`; on an established rule the
same flags record a `widen`.

| `--widen-to` | What the scope drops | Where the rule then holds |
| --- | --- | --- |
| an axis, such as `channel` | that axis; `product` drops the profile too | every value of the axis, at the rest of the point |
| `project` | the profile and the axes it derives (`product`, `channel`) | every point of the project |
| `workspace` | the profile, its axes and the project | every project of the workspace |

An axis no profile derives, such as a declared brand, stays through `project`
and `workspace`. `ContextWidenOptions` lists what is open to a subject. A note
is offered its axes only, and a request to widen a note to the workspace is
refused before anything is recorded.

Workspace rules are `workspace.Rule` rows in `workspace.db`: an id, a kind, the
source project and an opaque JSON payload. A project's own term takes precedence
over a workspace rule for the same term. The widened rule is written as a
`rules.write` operation under the project where it was decided, so it syncs with
that project.

### A rule's concept at its point {#a-rules-concept-at-its-point}

Keeping or settling a rule whose evidence was seen where a profile applies
writes the concept with `terms.PropProfile` and `terms.PropCoordinates`
(`channel=app,product=quickcast`). `projectConcepts` keeps the concepts that
hold at a point (`terms.AtPointIn`, through `StoreSelection.Holding`): scoped to
no profile or the governing one, and to no coordinates or coordinates the point
sits at.

### Narrowing a submission {#narrowing-a-submission}

A note, a correction or a suggested rule takes the point its evidence resolves
to (`basisAt` in `host/contextops.go`). `kapi context note --point axis=value`
(repeatable), `point` on MCP `context_note`, and `ContextObserveRequest.Point`
or `ContextCorrectRequest.Point` may narrow it. For each named axis:

- the value must be legal for the axis as the recipe types it;
- where the evidence's point sets the axis, the new value must sit within it;
- where it does not, the axis is added;
- `product` and `channel` are refused, because the evidence's file sets them;
  the error names that file.

### Typed coverage and overlap {#typed-coverage-and-overlap}

`Scope.CoversIn(space, point)` holds when, on every axis the scope names, the
point's value sits within the scope's (`axis.Space.Contains`). An untyped axis
compares by equality; `Scope.Covers(point)` is `CoversIn(nil, point)`.
`Ledger.WithAxes` gives the fold each project's space, and overlap uses
`axis.Space.Overlaps`. `App.contextLedger` builds every ledger: it types a
project's axes from the recipe of a checkout the workspace registry lists on
this machine, cached by the recipe's modification time.

### Windows {#windows}

`Scope.ValidFrom` (inclusive) and `ValidTo` (exclusive) parse as a bare date or
an RFC3339 instant (`project.ParseValidityBound`). They are set by
`--valid-from`/`--valid-to` on `kapi context note` and `review --keep`, and by
`valid_from`/`valid_to` on MCP `context_note`. `Scope.InForce(at)` tests an
instant; `ResolveRequest.At` carries it. Keeping writes the window onto the
term's `Validity`, and `terms.InForceAt` filters terms at an instant.

## Reading the log as of an instant {#reading-the-log-as-of-an-instant}

`Ledger.RecordsAsOf(ctx, at, f)` folds only operations accepted at or before
`at`, with `workspace.SetAside` computed over that prefix. The instant is an
argument rather than a `Filter` field because it changes which operations fold.

`Ledger.Histories(ctx, f, limit)` folds the log as of every distinct instant at
which it accepted an operation of the project, and reports each subject's first
status and every change. Cost grows with the square of the log length, so past
`limit` instants (`HistoryLimit`, 500) each subject reports only its first and
current status and the result is marked incomplete.

## Imports in the store {#imports-in-the-store}

An import writes each file as one projector batch: one store operation per store
it writes, with large payloads in a blob. Which files are read, and when, is in
[Context operations](/contribute/architecture/context/context-operations).

## Operation ids {#operation-ids}

`workspace.NewOpID` writes 24 characters of lower-case Crockford base32 (no `i`,
`l`, `o`, `u`): eight for the milliseconds since 2026-01-01 UTC and sixteen
random. Where the clock has not passed the newest id, the time part advances one
millisecond past it. `workspace.Merge` unions logs by id. An operation may carry
a content address; where two machines recorded one address under different ids,
the older id stands. The local backend keeps an arrival position beside the id,
which `Head` returns and `Since` reads from.

`workspace.ShortOpID` shows ten characters. Every verb resolves an unambiguous
prefix; an ambiguous one fails with `workspace.AmbiguousOpIDError` listing the
candidates.

## Cost {#cost}

The ledger selects `context.*` operations alone (`Backend.Select` with a kind
prefix, from an index on the kind), and contest detection compares only rules
that share a form. With 13,000 other operations and 500 to 800 context
operations, sixteen concurrent agents record an observation with a p99 of 32 ms.

## Admission at a venue {#admission-at-a-venue}

The detail behind [Admission](../../architecture/context/context-operations.md#admission),
[Governance writes](../../architecture/context/context-operations.md#governance-writes),
[System writes](../../architecture/context/context-operations.md#system-writes) and [Surfaces](../../architecture/context/context-operations.md#surfaces).

### The log transaction {#the-log-transaction}

A venue runs it on a log transaction (`contextop.LogTx`: `Select` and `Put`).
On the server, `admission.Admit` writes the segment, a verdict for each
suggestion and a judgement for each admitted governed operation in one
transaction, on PostgreSQL and SQLite alike. A push, the push worker, the
server's context ledger, and the terms and voice writers append through it,
judged by the request's principal; the push worker reads the principal the
commit recorded. Every append takes the workspace's lock first, before a
store's own lock and before any project's, so two appends never wait on each
other in opposite orders.

Admission is the venue's only writer of a project's log. A test
(`TestOnlyAdmissionWritesTheContextLog`) walks the server's source and fails
on a store put of context objects, a verdict or a first segment made outside
the package allowed to make it, so a new write path that goes around
admission fails it.

### Governance write ids {#governance-write-ids}

A governance write's id must sort after its base, and may name an instant at
most ten minutes past the venue's clock. Admission refuses a later one with
`contextop.RefusedOrder`.

### Co-authorship filters {#co-authorship-filters}

The deck and a review session
narrow to co-authored work with `?coauthored=agent`, and to the part of it
the reader directed with `?coauthored=mine`. The server applies the filter,
and the deck counts both.

### Opening a project's log {#opening-a-projects-log}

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

### Unaccounted rows {#unaccounted-rows}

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

### Judgement objects on a remote {#judgement-objects-on-a-remote}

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

## Command and agent surfaces {#command-and-agent-surfaces}

| Command | Flags | Records |
| --- | --- | --- |
| `kapi context note` | `--term`, `--instead-of`; `--from`, `--to`, `--suggest`; `--withdraw`; `--point`; `--valid-from`, `--valid-to`; `--seen-in`, `--quote`, `--why` | `observe`, `correct`, `withdraw` |
| `kapi context log [id]` | `--status`, `--session this`, `--actor`, `--since`, `--subjects`, `--limit` | nothing |
| `kapi context review` | `--keep`, `--drop`, `--choose`, `--use`, `--advisory`, `--widen-to`, `--valid-from`, `--valid-to`, `--session`, `--note`, `--peek` | `keep`, `drop`, `widen` |
| `kapi rules` | `--keep`, `--drop`, `--later`, `--choose`, `--use`; `list`, `keep`, `drop`, `narrow`, `find` | `keep`, `drop` |
| `kapi context suggest` | `--ai`, `--dry-run` | `observe` as tool |
| `kapi context reset` | `--before`, `--dry-run` | `reset` |
| `kapi context sync` | `--merged`, `--pr`, `--merger`, `--no-push`, `--files-only` | `signal`, `establish` |
| `kapi store import` | `--force` | `import` |

A log line prints the kind once, marks a contested entry
`[contested by #0n79tw5k9s]` and ends a suggestion's line with its standing.
`kapi context review` moves a per-machine "since you last looked" marker, which
`--peek` leaves in place.

The agent tools are `context_note` (an observation; a person's change with
`from`, `to`, `suggest`; `withdraw`; and `point`, `valid_from`, `valid_to`) and
`context_session_summary`, which reports what one session recorded and ends
with the `kapi context review --session <id>` command. `context_note` rejects a
term rule or a change that names neither a `path` nor a `quote`.

The MCP server stamps the actor: kind `agent`, the name from the client's
`initialize`, and one session per server process. An actor argument is
rejected. Shell commands detect the actor from the environment. A person is
named by git `user.email`, or `user.name` when no email is set.

The host API (`host/contextops.go`, `host/contextreview.go`,
`host/contextreset.go`, `host/rules_decide.go`) takes typed requests and returns
typed results with no flag sets.

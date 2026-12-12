# Pushed source approvals as proposals: design note

Status: design agreed with the founder, 2026-11-28 (see Decisions). Nothing here is built.
The refusal it extends is on the branch `source-status-review-permission`
(`bowrain/jobs/push_governance.go`, `bowrain/jobs/push_governance_source.go`,
`bowrain/jobs/push_source_status_test.go`). Paths on `main` were checked at
`286da5c9d`.

A person approves a source text on their checkout and runs `kapi push`. When
the request lacks review permission for the source language, or the
workspace's separation-of-duties policy refuses it, the worker strips the
approval and the source lands unapproved (`vetSources`, `vetSourceDecision`).
The founder chose to keep that refusal and also record the approval as a
proposal that a reviewer accepts or declines.

## The mechanism this reuses

Bowrain already has one proposal about a block's source: the back-to-source
lane. A reviewer proposes a change to the source text, and a source owner
approves or rejects it.

- Store: `ProposedSourceChange` and `SourceProposalStore` in
  `bowrain/store/source_proposal.go`, table `proposed_source_changes` in
  `bowrain/store/migrations.go`, with kinds `text-fix` and `mark-dnt` and
  states `open`, `approved` and `rejected`.
- Routes: `HandleListSourceProposals`, `HandleCreateSourceProposal` and
  `HandleDecideSourceProposal` in `bowrain/server/handlers_source_proposals.go`.
- Queue: `createSourceProposalTask` opens a `source_review` task
  (`TaskSourceReview`, `bowrain/store/task.go`) and notifies its deciders.
- UI: `SourceProposalsDialog.tsx` in `bowrain/packages/ui/src/components/review/`.

A pushed approval becomes a third kind, `approve`, in the same table. It
changes the source's status and leaves its wording alone, so it is gated on
review permission for the source language, where `text-fix` and `mark-dnt`
are gated on `PermEditSource`. The worker already collects its fields:
`refusedSourceApprovals()` returns the pusher, item, unit, row and revision of
each refused approval.

## What each person sees

The pusher reads one line in the push report, in place of today's refusal
count: `1 source approval sent for review`. The checkout keeps its approval
record, as it does today, so nothing on disk changes until a reviewer decides.

A reviewer who holds review permission for the source language finds a
`source_review` task in their queue and a count of proposed source approvals
in the review inbox. Under `packages/ui/docs/page-patterns.md` the list is a
list and detail page: one row per proposal with the text as its primary line
and proposer, file and age on the meta line. The detail pane names the push
and carries two actions, accept and decline.

## The data

One row per unit and source revision, in `proposed_source_changes`:

| Field | Value for kind `approve` |
| --- | --- |
| `block_id`, `item_name` | the stored row and its item, resolved after the transition as `resolveStoredBlock` does for the audit trail |
| `unit` (new) | the durable unit, `convergence.BlockKey` |
| `source_revision` (new) | `venue.SourceRevision` of the source the approval blessed |
| `original_source` | the source text at that revision, for display |
| `finder_user` | the proposer, the authenticated pusher |
| `push_job_id` (new) | the push job that carried the approval |
| `wrote_source` (new) | whether that push wrote the wording (`writesSource`) |
| `status` | `open`, `approved`, `rejected`, or the new `lapsed` |

A repeated push of the same approval finds the open row for its unit and
revision and updates `push_job_id`. It files no second row.

**Lapse.** An approval blesses one revision of the source. When a push or the
editor writes a different revision for the unit, the open proposal moves to
`lapsed`. The push worker marks it inside the transition that writes the new
wording, where `indexPushedSources` already computes which units changed. The
accept path checks again: the decision is bound to the revision the reviewer
read, as `KindDecide` is (`core/change/op.go`), and a stale revision lapses
the proposal and answers with the current block, as `applySourceProposal`
answers a rewritten source.

## Who may decide

- **Review permission for the source language**, asked through the same gate
  the push uses (`review.Gate.Allow` in `bowrain/review/gate.go`).
- **Separation of duties.** When the proposal records that the proposer wrote
  the wording, the gate hears `WrittenBy(proposer)`, so in a workspace that
  blocks self-approval the proposer cannot accept their own proposal. A
  pusher who holds review permission but was refused under the policy gets a
  proposal too, and a second person decides it.
- **API tokens.** A push made with a token carries no approval
  (`RefusedTokenApproval` in `core/venue/governance.go`, `viaToken` in
  `askSourceApproval`), so it files no proposal. Only a person's sign-in
  proposes.

Accepting writes the two records an accepted push writes: the edition status
`established` and the decision record under the source language. The decider
is the accepting reviewer.

## Audit trail

Each step is a bus event, which the audit log stores in its hash chain:
`source.approval.proposed` (actor: proposer, data: unit, revision, push job),
`source.approval.accepted`, `source.approval.declined` and
`source.approval.lapsed`. A push or write that proposes or lapses many
approvals sends one proposed or lapsed event per `SourceApprovalBatch` (200),
listing them in `proposals`; `platev.SourceApprovals` reads every approval an
event names. An accept also emits `review.decided`
(`EventReviewDecided`) with `via: proposal`, beside the `via: push` that
`emitAudit` writes, so the rung change is recorded once with its before and
after.

## Surfaces

- **Review inbox** (`bowrain/server/handlers_review_inbox.go`): a row for the
  source language counting open proposals.
- **Feed** (`bowrain/server/handlers_feed.go`, kinds in
  `bowrain/store/activity.go`): the `push` entry gains a `source_proposed`
  count. A push that stores no content and only sends approvals for review
  publishes `connector.push.sent_for_review` rather than
  `connector.push.completed`, and files a `push` entry with that count alone;
  and the `review_summary` roll-up gains `source_accepted` and
  `source_declined`.
- **kapi** (`bowrain/plugin/commands/output/types.go`, which prints
  `VerdictsRefused`): `PushGovernance` gains a proposal count per language,
  printed as `N source approvals sent for review`, and present in `--json`.

## Decisions

Recorded with the founder on 2026-11-28.

1. **Accept opens `KindDecide` for the source.** The stream decide path
   (`content_changes_decide.go`) takes a decision on the source, gated on
   review permission for the source language and separation of duties, and
   the platform gains source review in general. Accepting a proposal is one
   use of that path, bound to the revision the reviewer read.
2. **A decline retires the checkout's record.** The next push report names
   the unit, so the checkout drops its approval record and the source is
   unapproved there too. A declined approval is therefore not pushed again,
   and a re-push at the same revision files no proposal.
3. **An unknown author is not guessed.** When the push did not write the
   wording, separation of duties is checked against the proposer only, and
   any other reviewer with review permission for the source language may
   accept.
4. **The source owners are notified** (`sourceOwners`,
   `bowrain/server/source_summons.go`), as the back-to-source lane notifies
   them. With no owner, every member with review permission for the source
   language is notified.

---
title: Review plans, decks and decisions
description: How Bowrain counts pending work, checks who can decide a card and records the result.
---

# Review plans, decks and decisions

Architecture: [Shared context and review](/developer/architecture/context-and-review).

## Read the plan {#read}

Under `/api/v1/:ws/:id`, `GET /review/plan` returns the plan for a stream.
`server/handlers_review_plan.go` assembles the detail.
`server/review_plan_summary.go` reduces it to the steps the inbox also
uses. A project with no source term, no pending context card and no
completed scan can still be waiting to start.

`server/review_plan_snapshot.go` stores the counts for the main stream.
Project events mark them stale. After a quiet period or a maximum wait,
one server claims a lease to recompute them. A change during the computation
leaves another refresh due. A missing snapshot or changed inputs force a
count on the request. Branches count on the request. The server adds the
caller's followed languages and eligible decisions separately.

## Check the source {#source-check}

A job checks the source of the main stream on the worker
(`jobs/projectcheck.go`) and stores one count per document. A count has a
basis: a digest of the document's blocks, and a digest of the terms, the voice
and the limits that apply to it. The next job checks the documents whose basis
is another one.

A source text is checked against the terms and the voice
(`jobs.SourceFindings`). The terms apply in a project without a voice, as they
do in `kapi check`. When a voice is bound and can't be used, that is a finding
beside them.

A run applies the same rules when it settles the source (`StreamChecks.SettleSource`),
and a finding that fails keeps the text from being translated. The status it leaves is
good for the wording it was given at (`store.SourceReady`). The translation worker and
a new draft requested in Review check a block themselves when its status is for another
wording, and leave it out when its rules can't be read. A finding on the source is
no finding on its translations.

`server/source_check.go` starts that job. It looks for a changed basis:

- after a push
- after a change of a setting the checks read
- after a change of the terms or a voice, in every project of the workspace that
  has counts
- after each refresh of the stored plan
- when somebody reads the plan of a project without counts

A changed rule starts no check in a project with `converge: manual`. The next
changed text does, or a person who asks for one. A stream has one check at a
time, and a change during a check is checked before the job ends. After a check
that failed, the server waits an hour before it starts the next one.

While a check is queued or runs, the plan has `checking: true`.
`POST /map/:ref/check` starts a check of every document, on any stream. One query
reads the texts of up to a hundred documents. When a
change to the checks makes them find something else in the same text, raise
`sourceCheckRevision`, and every document is checked again.

## List what waits {#queue}

`server/handlers_queue.go` handles `GET /api/v1/:ws/review/queue`. It resolves
the caller on each project, builds one section for each kind they may decide
there, and reads the sections in order until the page is full.

- Translations come from `PendingReviewPager` in `core/store`: a count by
  language, and a page after the key of the last entry. A page loads the blocks
  it lists and no others. The languages are the ones in `?locale=`, or the
  ones the caller follows in each project. Whoever has saved no list follows
  every language they may review except the test languages, whose codes are
  `qaa` to `qtz`.
- Proposals about the source are counted and paged the same way. So are the
  conflicts that pushes leave (`ConflictStore`), which come with both texts.
  `server/handlers_conflicts.go` lists and settles them.
- Changes, questions about the context log, terms and the rules that
  corrections suggest are read whole, filtered, and then paged in memory.
- A term comes from two places. The terms store contains the ones a scan
  proposed. One that a member without `manage_terms` or a tool wrote is in the
  project's log and in no row of the store
  (`server/suggested_terms.go`).

A rule that corrections suggest and that is already proposed for the terms
store appears once, as the proposed term. A suggestion that a member kept, and
whose answer waits in an open change, appears once too, as the change. A
translation the server proposes gives way to a member's suggestion for the same
concept and language, for a reader who may keep that suggestion
(`settledBySuggestion` in `server/suggested_terms.go`). The logs of the
workspace are read once for a request, and only when they changed since the last
one ([The suggestions a server keeps in memory](#kept-suggestions)).

The entry has an address and one line. The page reads the rest when it opens the
entry. For a proposed term, `server/handlers_context_uses.go` finds where the project
writes it: the database selects the blocks that contain the letters, and
`rulesview.FormMatcher` keeps the ones that write the word. The walk keeps
addresses and no text, and stops at a number of blocks or at a time limit.

A test in `server/handlers_queue_test.go` checks that no member sees or counts an
entry they have no permission to decide.

### The suggestions a server keeps in memory {#kept-suggestions}

To find what a suggestion about a term would change, the server replays the logs of
all projects of the workspace. It keeps the result (`server/kept_suggested.go`), and
the queue, the deck and the card of a suggestion share it.

- Each request first lists the logs (`admission.ListWorkspace`), which costs two
  queries. The result is used while the position of the listing is the same
  (`Listed.Position`). A new operation, a verdict or a judgement in any log of the
  workspace gives another position. So does a project that joins the workspace, leaves
  it or is archived.
- The position comes from the database, so a change that another server writes counts at
  the next request too. Each server keeps a result of its own, and a new one starts with
  none.
- Requests that need a replay of the same position at the same time wait for one
  (`replaySuggested`). The Review page sends such requests: its list and its counts, when
  it opens and after each answer to a suggestion. A request that also shows what another
  suggestion would change starts a replay of its own. A server runs two replays at a time.
- The result has no data about the reader. Permissions, the terms in the terms store and
  the proposals of the server are read for each request.
- When a log refers to content that is not stored yet, or when a suggestion cannot be
  read, the server keeps nothing. That content can arrive without a new operation.
- A server keeps 32 MB in all and 8 MB for one workspace. For a workspace with more, each
  request replays the logs. A result that no request has used for an hour is dropped.
- In a trace, the span `context log: read suggested terms` has `kept` 1 when the logs
  were not replayed, `joined` 1 when the request used the replay of another one, and
  `whole` 0 when the result could not be kept.

## Decide a term {#terms}

`GET /context/deck` returns the cards, and `GET /context/deck/card` returns one of
them. `POST /context/deck/decide` applies an action to a card.
Follow them in `server/handlers_context_deck.go`.

1. `termcandidate` draws candidates from a sample, counts their reach over
   the project and records proposed source terms. Keeping a candidate makes
   its source term preferred. Rejecting a candidate records the exclusion.
2. The `termproposal` package stores the translations the server proposes, one
   per concept and language, in a table beside the list of terms. A proposal
   is a term with its other forms. The list of terms changes when a reviewer
   keeps it. Rejecting it records the term, so it is not proposed again.
   Only a person decides a candidate or a proposal, and only one who manages
   terms in every project the concept applies in. `server/term_decision.go`
   checks that for each surface. Somebody who manages terms in this project
   alone suggests a wording, which waits in the proposal's row.
3. `server/context_deck_translation.go` identifies a proposal by concept
   and language. A digest of the wordings it shows identifies the revision.
   A replacement produces a different card. Refresh the deck if the proposal
   changed or disappeared.
4. The server checks the reviewer, language scope and separation of duties.
   Keeping the proposal or the reviewer's edit writes a term. Rejecting it
   records that wording as rejected for this language.
5. The card of a term that somebody suggested refers to the operation in the log
   (`kind=op`). The server works out what a keep would change by folding the
   workspace's logs with the keep accepted last in every log that contains the
   suggestion (`admission.EffectOf`). The card lists each concept the operation
   writes beside the concept as it is now (`writes`), the concepts it removes
   (`removed`) and how many links it changes (`links`). `applies` shows where
   each concept applies: in the project, in several or in the whole workspace.
   A reader who may keep the write gets the names of several (`projects`).
   `more_details` is set when it changes something else of a
   concept. A concept of another project is marked `other_project`, nothing of
   it as it is now is sent, and the card offers no keep. A term that applies in
   a project where the reader does not manage terms offers none either, with
   `keep_refused` set to `elsewhere`. The card of a proposal lists its one
   concept in `writes` the same way.
6. A keep of such a term sends back the card's `base_revision`, which covers
   every concept and link the operation writes. Without it the server returns
   428. The server compares it again on the transaction that records the keep,
   under the lock that every write of the workspace's terms takes. When
   something changed in the meantime it returns 409 `stale` with the card as it
   reads now. A keep records the same change under the member who keeps it. A
   reject needs the operation alone, and records that it is dropped. Both are
   recorded in every log that contains the suggestion
   (`admission.Reading.Copies`), so an answer requires the right to manage terms
   in each of those projects.
   A keep of a rule writes the rule's term in the same transaction
   (`admission/carryout.go`), so the server's checks and the next draft follow
   it, and a checkout receives it with a pull. A rule with dates that the terms
   cannot represent offers no keep, with `keep_refused` set to `dates`. A rule
   that was kept before and waits again has `lapsed` on its card: `by` is the
   name of the member who kept it, and `why` is `rights`, `token`, `terms` or
   `dates`.
7. A card for a pushed change that waits for review has `approval`: who
   proposed it (`proposed_by`, by name), the waiting operations, each
   governed rule they change and a digest of those changes.
   `GET /terms/suggestions` lists the same object for a waiting suggestion,
   and a question of `GET /rules/:stream/decide` lists its proposers in
   `proposed_by`. A keep sends `approval.waiting` and `approval.digest` back,
   on the deck or on `POST /terms/suggestions/:op/keep`. Without them the
   server returns 428. When the waiting operations or the change differ
   from what the client sent, it returns 409 and changes nothing. Only a
   person approves; the sender approves only as the workspace's sole
   reviewer. Follow it in `server/review_release.go`.
8. A drop of the rule itself settles what waited on it, and the terms that the
   same member wrote to say the same, since the approval of the rest would put the
   word in force again. A write that also changes another term stays in review,
   unless another rule of theirs that still waits says the same. A keep settles the
   waiting operations that say the same as the rule in force. One that gives the
   rule another wording goes on waiting, for a reviewer to decide
   (`admission.Settle`). The settled operations are withdrawn, and the open
   change-set is closed, or replaced by one that contains what still waits, with
   the edits of the terms that the answer did not settle
   (`server/changeset_waiting.go`). An answer that a push brings does the same
   (`admission.AdmitPush`). For a push that the
   worker stores, the server updates the open change-sets when the worker
   publishes `context.answered`. A member may withdraw the operations that
   they may approve and the ones that they sent (`admission/withdraw.go`).
   Anybody else's answer is recorded as a suggestion, and the change stays
   with its reviewer. The deck then returns the outcome `waiting`, and the
   terms route returns status 202. Both, like `POST /rules/:stream/decide`,
   list the members whose change still waits in `proposed_by`.

The acceptance cases in `server/context_deck_translation_test.go` cover
the source and target pair, rejection, language limits and self-review.

## Drop a voice rule {#voice-rules}

`server/context_deck_voice.go` handles the drop of a rule that is in a voice
profile, and its undo. The card has `reject` in `actions` when the reader may
drop the rule, and otherwise the reason in `drop_refused`:

| `drop_refused` | Why the card offers no drop |
| --- | --- |
| `no_permission` | The reader does not manage voices here, or the request has an API token |
| `elsewhere` | The voice also applies in a project where the reader does not manage voices |
| `starter_pack` | `kapi.yaml` binds a starter pack, and a checkout reads the rules from it |
| `override` | A channel or a persona of the voice has the rule in a style of its own |

1. `POST /context/deck/decide` with `action: "reject"` finds the rule by the
   card's `revision`, which covers every field of the rule. When the rule changed
   or is gone, it returns 409 `stale` with the card as it reads now, or 409
   `not_pending`.
2. The write goes through `writeVoiceProfile`, like a save on the **Voice** page.
   The log records it with the reviewer's `note`. When separation of duties
   blocks it, the answer is 409 `retire_needs_approval`.
3. The answer has the outcome `dropped` and `undo`, the id of that write.
   `POST /context/deck/undo` with the card's `item` and `undo` puts the rule back
   for the member who dropped it, and returns `restored`. A second request changes
   nothing. When somebody wrote the rule again in the meantime, it returns 409
   `stale`.
4. The feed entry of a drop has the reviewer's `note` and one sample: the words of
   the rule in `term`, or its description in `text`.

The cases in `server/context_deck_voice_test.go` cover the rights, a change in
between, the undo and separation of duties.

## Decide a use in content {#content}

The translation deck groups pending blocks for one stream and language.
`core/store/reviewdeck.go` defines the facts and query. SQL orders and
counts the groups before the server loads full blocks for a page.
A translation that breaks only a rule that reports is in the group to read
closer, and the notes of its card contain the message of that rule.
`server/handlers_review_context.go` assembles the context of a single
block and locale, including neighbours in document order, term matches,
earlier wording and checks. Missing material can appear as a note.

`POST /review/plan/settle` is distinct from reading the plan. Under the
applicable policy, `server/review_plan_autosettle.go` can run the same pass
after drafting. It checks the authority of the person who set involvement
or, as a fallback, confirmed where context applies. If nobody qualifies, the
plan shows the reason. `server/review_loop.go` connects completion to the next
checks and the next [run](/developer/architecture/convergence).

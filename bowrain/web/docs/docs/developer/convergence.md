---
title: The run reconciler
description: The needs-work set, the reconciler's pacing and leases, hold releases, the AI outage monitor's timings, needs-person rows, kept verdicts and preview drafting, with the files and routes that implement them.
---

# The run reconciler

Architecture: [Server runs](/developer/architecture/convergence).

The run and stream states and hold reasons a client reads are in
[the server run contract](https://neokapi.github.io/next/contribute/architecture/server/server-convergence)
and are not repeated here. Streams and overlays in the store are under
[Streams](/developer/content-store#streams).

## The needs-work set {#the-needs-work-set}

Runs are driven by marks. The needs-work set
(`bowrain/store/convergence_work.go`) has one row per stream, item and
language that needs machine work:

- A change marks rows (`MarkWork`). A push marks each item it changed in every
  language, and an upload or a fetch marks each item whose blocks it changed
  (`contentArrived`, on what `ReplaceItem` reports); an added language marks
  every item of every stream in it; a terms, voice or decision change marks the
  items it reaches.
- A terms change reaches the items that contain a block using a changed term.
  The context graph lists those blocks by content key, one key for every copy
  of a block (`graph.ConceptUses`), and the store returns the items that
  contain them (`ItemsWithTexts`). A server waits until the terms have not
  changed for five seconds, a minute at most, rebuilds the graph and then
  marks the items (`contextgraph_terms.go`).
- A mark for a changed source starts an item's draft attempts again and frees it
  when it waits for a person. An item that arrives unchanged is therefore never
  marked.
- A mark made by a decision about the terms or the voice has its id
  (`decisions`). `decision_checks` has one row per stream to check for such a
  decision, with the terms it changed. The view that reads the marks counts for
  the decision over the derives it makes anyway (`convergence_decisions.go`), and
  closes the row with how many translations it checked and the first thousand of
  them. `decision_texts` contains the translations that failed for a decision,
  one row each, and the worker sets `drafted` on the ones it drafts again.
- The decision is a change set, or else one act of a person: the terms kept from
  one scan, or the terms part of one push. The events of such an act have one
  `decision_id`, and one of them includes everything they changed, so the feed
  has one entry for the act. A view counts for the latest 20 decisions in its
  marks (`maxDecisions`). The others are checked with them, and their rows are
  marked `uncounted`.
- A mark is a **draft** mark (the source changed, a language was added, a
  target was turned down) or a **check** mark (the context changed, a reviewer
  decided). A draft mark wins over a check mark on the same row. A recheck
  that fails turns its row into a draft mark (`MarkCheckFailed`).
- A derive reads the stream's rows (`ReadWork`). A view that ends deletes the
  rows its last derive found current, unless a newer mark changed them
  (`ClearWork`). Generations make that comparison safe across servers.

A row is in one of three states: `needs_work`, `needs_person` or `held`.

## The reconciler {#the-reconciler}

Every server runs a reconciler (`bowrain/server/convergence_reconciler.go`).
Every two seconds it lists the streams with work, main first, and works each
under the stream's **lease**, so one server works a stream at a time. A server
works at most four streams at once; the rest wait for a free server.

Working a stream drives one run view: the stream's open view, or a new one for
marked work. Marked work waits a second before the reconciler takes it, so the
push or review that made the mark opens its own view with its own trigger
first. The lease is renewed while the view runs and released when it ends.

A server that stops leaves its views open and releases its leases, so another
server adopts them. It first ends its open event streams and sockets, because
the HTTP server waits for them and the stop has 30 seconds in all. A crashed
server's leases expire first.

The next server folds the stored events of the view into its standing
(`convergence_adopted.go`). The jobs of a pass share a push ID for each
language, made from the run, the pass and the language, so the next server finds
them. A job that had started when the first server stopped finishes on the
worker. The next server waits for these jobs before it derives, so it queues
jobs only for what is left, and records what they drafted as work of the view,
for the review tasks and the delivery. Its first derive ends the pass that has
no `pass_done`: one `locale_done` for each language of the pass, and the
`pass_done`. The passes that follow continue the numbers.

The stream state the Runs page shows (`convergence_stream_state.go`) is read
from the needs-work set and the leases, in the order working, held, needs
person, behind, up to date.

## Holds and releases {#holds-and-releases}

When a gate blocks a draft, the run sets the rows it would have drafted to
`held` with a `hold_reason`, and parks (`convergence_holds.go`). A held row
starts no run. When a job fails on an account during the run, the run's rows
are set to `held` the same way (`aiOutageStop`): the job's class and quota
flag determine the reason, and the push's queued jobs stop before their AI
step.

For the budget reasons (`ai_unavailable`, `needs_credits`, `quota_exceeded`,
`provider_quota`), content memory is used first. A gate that blocks drafts queues
recycle-only jobs (`translation_jobs.recycle_only`,
`convergence_recycle_hold.go`), which recycle exact and cosmetic matches,
call no provider and count no draft attempt. The run sets only those items to
`held` that these jobs, or the run's own jobs, did not finish (`stillOwing`). A
job read as finished either completed with nothing left, or has `via_memory`
equal to the `total_blocks` it owed. The worker checks the monthly usage limit
after recycling, so a job over the limit still delivers what content memory
has.

| Hold reason | Gate | Released by |
| --- | --- | --- |
| `needs_credits` | The workspace has no spendable credits | A credit change (pack, grant) at once; otherwise a one-minute recheck |
| `quota_exceeded` | The workspace is over its monthly AI quota | The one-minute recheck, which catches a reset or a raised quota |
| `read_only` | The workspace is [read-only](/developer/architecture/workspace-access#read-only). Its work stops before content memory | A subscription at once; otherwise the one-minute recheck |
| `ai_unavailable` | The provider rejects the platform's AI key at account level | The outage monitor, when the outage ends |
| `provider_quota` | The workspace's own provider rejects calls because a quota is used up (a job's `error_quota`) | A saved or removed provider config of the workspace |
| `needs_ai_key` | The workspace's own provider rejects calls at account level for another reason | A saved or removed provider config of the workspace |
| `source_not_ready` | The item's source is below `translate_after`, or fails its checks | An accepted source approval, a changed term or voice, or another `translate_after` level |
| `drafting_off` | An overlay with drafting off | Turning drafting on |
| `first_import` | The item came with the first import of a repository | `POST …/convergence/first-import`, a run of all languages a person starts, or a sync that changes the item |

A release returns rows with the matching reason to `needs_work`. Bowrain
commits that change and the new run together. The reconciler reads the
released work with its `hold_released` run. If a run is already active,
it keeps its original trigger. If opening the run fails, the rows stay
held for the next release attempt.

A release that joins a run after its last read leaves unread rows.
`StreamsWithWork` in `bowrain/store/convergence_streams.go` selects a stream
with an open run under either policy. Once that run closes, unread rows
alone can trigger another run only under `on-push`. A manual project keeps
the rows for its [next run](/server/runs#held-work).

The rows of a first import are written differently (`convergence_first_import.go` in
`bowrain/store` and `bowrain/server`). The store writes them in the transaction that
stores the items, one row for each item with an empty language and the connector in
`connector_id`. There is no run to set them to `held`: the event of the import lists
its items in `files_left_out` with `first_import` set, and starts none. A view reads the
waiting items with each derive and leaves them out of its numbers, its checks and its
jobs. `MarkWork` keeps a row of a first import held, unless the mark is for a change of
the item's source and the project converges on push. In a project with the policy
`manual`, the stream counts these rows as work to do, so its state is *behind*.

A push can also mark a held row, and so can an edit or an approval of a
source text made on the server. That mark returns the row to `needs_work`, and
the run it starts checks the gate again.

## Tasks close by themselves {#tasks-close-by-themselves}

A task records that somebody was told about work that waits. While it is open,
the same work on the same stream is not announced again. `settleTasks`
(`bowrain/server/task_settle.go`) closes a project's open tasks whose work is
done:

| Task | Closes when |
| --- | --- |
| `review` | no translation of its language waits for a review on its stream |
| `translate` | no text of its language on its stream lacks a translation or waits for another one |
| `source_review` | no row of its stream is held with `source_not_ready`, and no run has rows left to read |
| any | its project is archived, or its language or stream is gone |

A task about one change or one proposal closes with that decision. The other
tasks are looked at after the last review of a language, and after a push, a
change to `kapi.yaml`, a document or stream that is removed, a merged stream and
each summary of a stream's activity.

## The AI outage monitor {#the-ai-outage-monitor}

When a translation job fails because the provider rejects the platform's AI key at
account level (`resilience.FailurePlatformAI`), its run is paused instead of
failed: the rows are set to `held` with `ai_unavailable`, the run parks, and the
worker records a suspected outage (`convergence_outage.go`). The run's queued jobs
still run their content-memory step. Each one then stops before its AI step,
because the provider rejected another job of its batch (`jobs.refusedInBatch`),
and ends failed with that job's class. A job that a later run joins takes that
run's batch, so the released pass drafts what content memory did not cover.

Term extraction, scans and term proposals record a suspected outage too when they
fail this way (`suspectOutageOfTermWork`). They are not put on hold.

A call that is rejected because a quota or a spend limit is used up
(`insufficient_quota`) is sent once. The providers' HTTP client sends other 429 and
5xx responses again, up to three times, and applies `Retry-After`.

The monitor ticks every 15 seconds on each server. One server per tick
confirms a suspicion with a probe, alerts the operators once per outage after
a minute, and probes an open outage with backoff from 30 seconds to a
15-minute ceiling. When a probe succeeds, held work is released one stream at
a time across the platform, main streams first and then the newest marks, so
recovery does not arrive as one burst at the provider.

A job that fails on the workspace's own provider key, or on the item itself,
is not an outage and is handled as an ordinary failure. Term extraction, the scan for
terms after a push and term proposals use the workspace's saved provider as drafting
does (`ownWorkspaceProvider`), and a job on it never moves to the platform's provider.
Such a failure is recorded as `workspace_ai`, or as `workspace_ai_unfit` when the
provider or its model cannot do the work, for example because it returns no JSON.

A failure to read the saved provider is tried again after 20 seconds, up to the job's
attempt limit, and then ends the job with the reason. When the server cannot read it
while it creates a drafting job, the job gets the provider config `workspace`
(`jobs.WorkspaceProviderConfig`). The worker reads the saved provider after the
content-memory step and before the AI step (`settleProvider`). The job runs on the
platform's provider only when the workspace saved none, and then needs credits.

## Needs a person {#needs-a-person}

`RecordDraftAttempt` counts drafts that left an item and language still owing
work against the same source. After `MaxDraftAttempts` (three), the row turns
`needs_person` and runs leave it; the event `work.needs_person` is published.
A source mark resets the attempts and returns the row to `needs_work`, as does
a person's translation.

`POST /:ws/:id/convergence/streams/:stream/needs-person/try-again`
(`convergence_try_again.go`, `PermManageProject`) resets the attempts for the
rows in the request and starts a run. Rows a person translated since are reported as
kept. `POST .../recheck` (`convergence_recheck.go`) marks every translation of
the stream for a check with no AI; a failing model-written translation becomes
a draft mark.

## Kept verdicts {#ship-verdicts}

`ship_verdicts` has one row per translation: whether it fails the rule checks or
the terms, the term verdict, and how its voice score compares with the voice's bar.

- **A row counts while it is up to date.** It records the revisions of the source and
  the translation that were checked, and the fingerprint of the rules: the source
  language, the terms, the term rules of `kapi.yaml` and the voice of each language. A
  collection with a voice of its own has a fingerprint of its own. The ship states and
  the compliance rate count the rows where both match.
- **A page that has the text doesn't need a row.** The review queue, the deck, the
  document page and `approve-passing` check the text with the same gate (`termGate`).
- **When the terms or the voice can't be read**, the routes that show a verdict return
  `503` and store none.

**The background pass.** A request checks up to a thousand translations itself. When
more wait, it returns their number (`check_pending_blocks` in the dashboard's language
stats) and hands the stream to the pass in `bowrain/server/shipjudge.go`. The pass
stores each page of verdicts as it goes, and gives the next stream a turn after 30
seconds. An advisory lock keeps one server on a stream at a time. When that server
stops, the next read or push starts the pass again, and it continues with what is left.
Each turn is one transaction named `ship judge` in the traces, with the translations of
the stream, how many it judged, and why they were due: new, a changed block, changed
terms or voice, or a new revision of the checks. It has no project id and no text.

**The numbers of the voice.** A row keeps the voice score, and what the findings took
from each dimension. `GET /:id/voice/:ref/summary` adds them up by language and voice,
without any text, and returns how many translations wait. `voice_days` contains the sums
of each UTC day: a pass that ends replaces the day's rows of its stream, and an edit
gets a pass five minutes later. The trend, the drift check, `/voice/rollup` and the
context profiles read `voice_days`. A trend starts with the first day recorded, and the
drift check leaves out a day with translations waiting.

**The public list.** While a language waits only for the pass,
[`ship.json`](/developer/server#ship-verdicts) repeats its last finished entry from
`ship_feed`, for at most 24 hours from the first read that found it waiting. Then the
language is `withheld`, and the server logs one error. A language is `translated` when
the only reason to withhold it is translations that are their source's text
(`same_text` in `ship_verdicts`). `main` and the project's default stream always
exist, and any other stream the project doesn't have returns `404`.

### The counts a server keeps in memory {#kept-counts}

To count a dashboard, the server reads every text and translation of the stream. It
keeps the counts in memory (`bowrain/server/kept_dashboards.go`), and the dashboard, the
public list, the voice summary and the gate events use the same ones.

- Each request compares what the counts were made from with the database, like the read
  of a [stored estimate](#stored-estimates): the texts, translations, files and decisions
  of the stream, the settings of the project, the stream and its collections, the
  revision of the terms, and the voices. After any change to these, the server counts
  again. A change that another server writes is found at the next request too.
- Notes, the content memory and the project's context log are not compared, because no
  count comes from them. The same is true of a retired file and the decisions on it.
  When the file returns, the server counts again.
- The state of the rows is a digest per table of how many rows each transaction wrote
  last (`RowsState` in `bowrain/storage/rowsstate.go`). The server takes it before the
  count and again at each request, and reads no text for it. It has the start time of the
  database too, so the server counts again after a restart of the database.
- While translations wait for the pass, the server keeps the counts for five seconds.
  When a turn of the pass ends on the same server, the counts are dropped at once. When
  no translation waits, the stored verdicts change only with the content or the rules.
- A server keeps 64 MB in all and 32 MB for one stream. For a stream with more, each
  request counts. The server drops counts that no request has used for an hour, and those
  of a stream or project that is deleted.
- In a trace, the span `ship stats: compare kept counts` has `kept` 1 when nothing was
  counted.

A new read in the counts needs an entry here:
`TestKeptDashboard_ComparesEveryTableItReads` fails without one.

## Stored estimates {#stored-estimates}

`stream_estimates` has one row per stream: the counts of the last estimate, when they
were counted, and what they were counted from (`bowrain/server/estimate_stored.go`).

**What is compared.** A read compares these with the present state, in a few index
lookups:

- **The content of the stream** (`bowrain/store/stream_estimate.go`). Each table an
  estimate reads has a `written_xid` column, the transaction that last wrote the row.
  The row of the estimate has the snapshot at the time of the count and the number of
  rows of each table. A row that a later transaction wrote, or another number of rows,
  makes the counts stale. The project, its collections, the stream and `kapi.yaml` are
  compared by a digest. This state stays inside the store, which returns only whether
  the counts are stale.
- **The content memory** of the workspace, in the same way, over `tm_entries`.
- **The rules**: the revision of the terms, a digest of the voice profiles, the default
  voice, and the files that runs leave to a person.
- **The release** of the server and the day, because a rule can start on a date.

All of it is read before the texts, so a change during the count makes the new counts
stale. A new read in the estimate needs an entry here:
`TestStoredEstimate_BasisCoversEveryTableItReads` fails without one.

**The blocks beside a request.** A request also bills the blocks it shows beside those it
translates. `EachOriginal` reads every original once, and the estimate keeps the place
in the file and the number of tokens of each block of the files with open work
(`readyFiles` in `bowrain/jobs/estimate_requests.go`). A chunk of a job reserves these
tokens too (`quotaReserveTokens`).

**A count.** `StartStreamEstimate` writes the start time and the state into the row, and
`FinishStreamEstimate` writes the counts of that start. The start time is the lock across
servers: a second start returns nothing until the first count has ended, or for five
minutes. A server that stops ends its counts. At most two counts run at once on a
server. After a run, the server counts `main`, and another stream only when it was
counted before. `GET …/convergence/estimate` writes nothing. When a request without
`wait=false` finds stale counts, the server counts for that request alone.

## Overlays {#overlays}

An overlay drafts only while drafting is on (`convergence_overlay.go`,
`overlay_drafting.go`). With it off, the run recycles from content memory and
sets the rest to `held` with `drafting_off`, which costs no draft attempt and
never becomes `needs_person`. Turning drafting on, by
`PUT /:ws/:id/streams/:stream/drafting` or the `bowrain:draft` label, records
who turned it on and the head it approves, releases the held rows and starts
the run. A fork's overlay drafts only while its head is the approved one.

An overlay's state is reported to its origin after each derive
(`overlay_report.go`): a GitHub pull request gets the `Bowrain preview` check
from `bowrain/primpact`. The overlay sweep (`jobs/overlay_sweep.go`) runs at
start-up and hourly, and deletes overlays whose last preview push is older
than 14 days. Closing a pull request deletes its overlay; a merge into the
tracked branch through the workspace's own installation first promotes
eligible review decisions onto main (`overlay_promote.go`). Decisions that can't
be placed or checked on main yet are stored as `PendingCarry` records for up to
14 days.

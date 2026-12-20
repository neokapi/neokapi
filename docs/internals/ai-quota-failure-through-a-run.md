# The AI quota failure through a run: what is left

Status: design note for a decision. Nothing here is built. Paths and line
numbers were checked on `main` at `878f9a8de`.

Issue #4361 records three symptoms from the dogfood project, after the
platform's OpenAI organisation reached its spend limit on 2026-12-13
(`429 organization_spend_limit_exceeded`):

- On a quota hit the server cancels the push's other queued jobs before their
  content-memory step, so exact reuse that needs no AI never runs.
- A run whose every AI call fails reports `parked` with `stall_reason:
  no_progress`, and the result record and the CI log never name the quota.
- The web names the usage limit in different words on the runs list and on
  run rows.

Several of these changed after the incident: #4345 and #4431 added holds on
the platform's AI outage, on credits and on the monthly usage limit. This note
reads what each layer does on `main` today, names what is left, and proposes
one shape for the whole path.

## Two quotas

Two different limits produce the same symptoms:

- **The provider's quota.** The AI account refuses calls: OpenAI's spend
  limit, a Bedrock tokens-per-day quota, Anthropic's credit balance. The
  account can be the platform's or a workspace's own key.
- **The workspace's usage limit.** The server's own monthly cap on AI tokens
  per workspace (`jobs.QuotaStore`, the `ai_quotas` rows), enforced on every
  metered job.

This note calls both "the quota" where the distinction does not matter, and
names them where it does.

## What each layer does today

### Provider error

`resilience.IsQuotaExhausted` (`bowrain/resilience/classify.go:136`) matches
the provider's message against `quotaExhaustedMarkers` (line 140), which
include `insufficient_quota`. OpenAI's spend-limit body carries
`"type":"insufficient_quota"`, so it matches; `providers/ai/pseudoai.go:330`
reproduces that body for tests. `IsUpstreamFailure` (line 31) returns false
for a matched quota, so the worker does not retry it.

`resilience.ClassifyFailure` (`bowrain/resilience/failure_class.go:83`) gives
the failure a class from the typed HTTP status, never from the text. A 429
is an account status (line 104), so a quota refusal on the platform's key is
`platform_ai` and on a workspace's key is `workspace_ai`. The class is the
same one a rate limit past its retries gets: the class says whose account
refused, and nothing in it says the refusal was a quota.

### Job

On a failed job the worker records the class (`bowrain/jobs/worker.go:615`)
and fails the job at once. When the error is a quota
(`worker.go:680`), `skipQueuedPushSiblings` (`bowrain/jobs/retry.go:24`)
fails every still-queued job of the same push with the reason
`skipped: the AI provider's quota is exhausted (…)` and the same class. Each
skipped job ends before it runs, so it never reaches its content-memory step.

The workspace's usage limit is checked earlier, when the worker starts a job
(`worker.go:578`). A job over the limit fails with the text `workspace AI
quota exceeded` and no class, so it reads as the work's own failure.

### Run

The orchestrator's poll loop checks each pass's jobs with `aiOutageStop`
(`bowrain/server/convergence_orchestrator.go:1462`,
`bowrain/server/convergence_outage.go:56`). A failed job of class
`platform_ai` stops the run: the push's unstarted jobs are taken back
(`holdUnstartedJobs`, `convergence_outage.go:68`), the items are held with
`ai_unavailable`, and the run parks with that stall reason. The worker also
records a suspected outage, which a probe confirms and which alerts the
operators. While the outage is open, `createTranslationJobs` refuses to queue
platform-key jobs at all (`bowrain/server/automation.go:471`).

`createTranslationJobs` also refuses on the two budget gates before any job
is queued: `needs_credits` (line 463) and `quota_exceeded` for the workspace's
usage limit (line 484). Both hold the items and park the run with that
reason.

Every other failure falls through. A run whose jobs failed with class
`workspace_ai`, or with the class-less usage-limit text from the worker, ends
with pending work, and `parkedStallReason`
(`convergence_orchestrator.go:1686`) labels it `no_progress`. The framework's
vocabulary has `needs_ai_key` and `rate_limited`
(`core/convergence/events.go:129`, `:131`), and no server path sets either.

### Stream

`streamOutcome` (`bowrain/server/convergence_stream_state.go:60`) reports a
held stream as `held` with its hold reason (`ai_unavailable`,
`needs_credits`, `quota_exceeded`, `source_not_ready`), and otherwise falls
back to the last view's stall reason or `no_progress`.

### Result record and CLI text

`kapi up` on a connected project builds its result in
`runAccumulator.output` (`bowrain/plugin/commands/up_accumulate.go:63`). The
result carries the run's id, state and stream state. It does not carry the
run's `stall_reason` or its `error` sentence, so `ConvergeOutput.StallReason`
is empty for every server run. The closing line is therefore always
`Not yet up to date: some languages wait for review` (`host/converge.go:387`).
The one place the cause reaches the text is the stream line
(`host/upvenue.go:400`, printed by `up_records.go:87`), and only for a held
stream: `The server's stream main held (ai_unavailable) · <n> held.`

The CI log of `converge-content.yml` is that text, so it names
`ai_unavailable` for an outage hold and nothing for a workspace-key quota.

### Web

Three components name the workspace's usage limit, each differently:

| Component | Wording |
| --- | --- |
| `ConvergenceRunsList.tsx:95` (stream state) | monthly AI quota used |
| `LoopStatusRow.tsx:121` (run row) | usage limit reached |
| `ConvergenceRunContext.tsx:294` (run detail) | AI usage limit reached |

`LoopStatusRow.tsx:122` and the mobile feed (`bowrain/mobile/src/lib/feed.ts:527`)
also label `provider_quota_exhausted`, a stall reason no server code writes.

## Which of the three symptoms still hold

- **Reuse skipped on a quota hit: holds, and is wider than filed.** Skipped
  siblings still end before their content-memory step. The holds added since
  make the same true of every gate: an open outage, `needs_credits` and
  `quota_exceeded` all refuse at job creation, so no item of the run is
  reused until the hold clears. Only an overlay (#4487) queues recycle-only
  jobs that call no provider.
- **`no_progress` with no named cause: holds in part.** A platform-key quota
  now parks the run with `ai_unavailable`, and the CLI names it only through
  the stream line. A workspace-key quota, and a usage-limit failure that
  reaches the worker, still park with `no_progress`. The result record names
  no stall reason in either case.
- **Two web wordings: holds**, as three wordings and one dead label.

## Recommended shape

Treat "the AI account refused for a quota" as one named failure from the
provider error to the web.

1. **Name the quota in the class.** Add a quota flag beside the account
   class, decided from the typed status plus the provider's error type (the
   `insufficient_quota` type, the Bedrock exception name), never from free
   text. A job then records `platform_ai` + quota, or `workspace_ai` + quota.
   The worker's own usage-limit refusal records a class too, so it stops
   reading as the work's failure.
2. **Stop the run on any account refusal.** Extend `aiOutageStop` so a
   `workspace_ai` quota parks the run with a hold reason of its own, released
   when the workspace changes its provider configuration, as `needs_credits`
   is released by a change to credits. Use the framework's existing
   `needs_ai_key` for a refused key, and a new `provider_quota` for a quota,
   which also gives the web's dead `provider_quota_exhausted` label a
   source or removes it.
3. **Reuse before holding.** Make "draft nothing" a property of a job rather
   than of an overlay stream. When a gate refuses, or a quota stops the run,
   queue the held items as recycle-only jobs first, the way an overlay does,
   and hold only what recycling left owing. Exact reuse then lands during an
   outage, and the held set shrinks to what needs a model.
4. **Carry the reason to the result.** `runAccumulator.output` copies the
   run's `stall_reason` and its plain `error` sentence into the result, and
   the closing line names the reason for the stops a person acts on: a quota,
   credits, an outage, failing checks, work left to a person. The CI log then
   names the quota in the run's own words, with no provider text.
5. **One wording.** Use "AI usage limit reached" for `quota_exceeded`
   everywhere, and "AI provider quota used up" for the provider's quota.

Points 1 and 2 change the persisted stall vocabulary and need a line in the
convergence architecture decision. Point 3 changes what a held run does and
needs a decision on cost: a recycle-only pass reads content memory for every
held item each time a run stops.

## Related

- #4345, Pause runs on an AI provider outage and resume them automatically.
- #4431, Hold convergence work on credits, quota and AI outage.
- #3514, Stop convergence runs when the AI provider's quota is exhausted.
- The branch `up-names-why-not-up-to-date` makes `kapi up` carry a server run's
  stall reason and name `checks_failing` and `needs_person` in its closing
  line; point 4 extends the same change to the budget and outage reasons.

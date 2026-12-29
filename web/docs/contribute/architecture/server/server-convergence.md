---
id: server-convergence
sidebar_position: 4
title: "The update loop on the server"
description: "Architecture decision: how kapi observes the update loop a server runs. kapi up dispatches to the server. The server starts or reuses one run per stream. A run emits one event protocol and ends up to date, parked, failed or canceled. The server reports each stream's outstanding work and the reasons work is on hold, including AI gates that pause and release work automatically."
keywords: [update loop, kapi up, server run, run events, SSE, stall reason, needs work, held, needs person, ai_unavailable, needs_credits, quota_exceeded, provider_quota, needs_ai_key, drafting_off, recheck, prompt contract, redraft, remote server, architecture decision, neokapi]
---

import { GatedLoopDiagram } from "@neokapi/docs-shared";

# The update loop on the server

## Summary {#summary}

`kapi up` runs the update loop. The loop settles the source, recycles
and drafts translations, and checks them. It stops when each language meets its
bar or needs a person. In a connected project the loop runs on the server.
kapi pushes, requests a run from the server, follows the run's events, and
pulls the result. The events use the same protocol a local run prints.

Between runs, the server keeps a **needs-work set** for each stream and reports
a **stream state**: working, on hold, needs a person, behind, or up to date. Each
row on hold records its reason. The server puts work on hold during an AI outage, when
the budget is exhausted, when the source is not settled, and in a preview
stream with drafting off. It releases the work automatically when the cause
clears.

## Context {#context}

A local `kapi up` uses the developer's keys and runs only while the command
runs. A team needs the loop to run on shared keys and shared content memory,
after every push, even when nobody is waiting. A build also needs to report a
stream's status without running anything. The status covers outstanding work,
work waiting for a person, and work on hold with its reasons.

kapi therefore needs two views of the server's loop. One is a run it can follow
while it waits. The other is a stream state it can read at any time.

## Decision {#decision}

### Where `kapi up` runs {#where-kapi-up-runs}

`host.App.ResolveUpVenue` determines whether `kapi up` runs locally or remotely,
once, for every surface that has the command. The loop runs on the server when
`kapi.yaml` binds a server, and locally when it binds none. The server half comes from an
installed plugin that reads the project manifest's server block. When no installed plugin
does, the run fails. The error message includes the plugin and the version to
install. A local run in its place would spend the developer's provider and leave
the server without the results. `kapi push` and `kapi pull` fail the same way,
and `kapi status` reports the cause.

In a connected project, `--local` runs the loop on this machine and then
pushes, so the server's copy is current. Without a plugin that serves the
project, `--local` still runs the loop, and a warning states that nothing is
pushed. `--server` fails in a project that binds no server. A plan (`--plan`)
never dispatches. The local plan over the working tree previews the server's
actions.

Both a server run and a `--local` one push, so `kapi up` fails before the first
request in a connected project that enables a redaction policy
([Redaction and clearance](../context/redaction.md#the-policy-and-its-readers)).

On a server, `kapi up` is a push, a run, and a pull:

1. Read the project's context, then push the checkout
   ([Push, pull and the sync tree](push-and-pull.md)).
2. Request a run of the stream from the server. If a run of that stream is
   already in progress, the server returns that run and does not start
   another.
3. Follow the run's events until it ends.
4. Read the context again and pull the stream. Then send the context recorded
   on this machine. A failed send is reported in the `context` record of the
   output and does not change the exit code
   ([Shared context](push-and-pull.md#shared-context)).

The project manifest's [`converge:` policy](server-protocol.md#the-recipe-binding)
controls whether a push that stores content triggers a run. With `on-push`
it does. With `manual` the push stores the content and records the items it
changed as owed work, and the client can request a run separately. That run
derives the recorded items rather than the whole stream. The policy applies the
same way to content that reaches the server without a push, as an uploaded file
or a connector's fetch. Only an item whose texts changed is recorded, so content
that arrives again unchanged starts nothing. The first import of a connected
repository starts no run under either policy: its content is put on hold until a
person starts its translation. Both policies allow the server to
resume work on hold.

### Server loop {#the-loop}

<GatedLoopDiagram
  nodes={[
    { kind: "phase", role: "source", label: "settle source", steps: ["source checks", "source review"] },
    { kind: "gate", label: "source gate", sub: "translate_after", hold: "held: source_not_ready" },
    { kind: "phase", role: "translate", label: "produce", steps: ["recycle from content memory", "draft with AI", "target checks"] },
    { kind: "gate", label: "AI gate", sub: "provider · budget · drafting", hold: "held: ai_unavailable, needs_credits, quota_exceeded, provider_quota, drafting_off" },
    { kind: "gate", label: "ship gate", sub: "bars per language", hold: "needs a person" },
    { kind: "done", label: "up to date" },
  ]}
  caption="Work stopped at a gate is put on hold with a reason or left to a person. The server releases work on hold when its cause clears."
/>

A server runs the same loop as a local `kapi up`. It uses its own stores and
keys, and applies the project's governance resolved the same way a checkout
resolves it
([the context store and graph](../context/context-store-and-graph.md#hosted-venue-governance)).

### Runs {#a-run}

A run brings one stream up to date. A client starts a run with a **trigger** (`cli`
from kapi), optional languages, and a **scope**. The scope is `all`,
`ready-only` (translate only content that passes the source gate), or `none`
(start nothing). The server can also start runs itself, for new content, for a
recheck, or for work it released.

Before a run, a client can request an **estimate**. An estimate starts nothing
and calls no AI provider. It counts the texts that the run would translate, so it
leaves out the collections with `source_only: true`. It splits the source into
content that is ready and content on hold, as the run will: text that no run has
read yet is checked for the estimate as the run checks it. For each language, it
lists the work content memory would recycle and the work AI would draft, with a
token and cost estimate and the workspace's balance.

The token estimate counts what the run is billed for: the instructions of each
request with the voice in them, the texts, and their translations. The
instructions count once for each request, so many small files cost more than one
large file with the same texts. Small files that are translated at the same time
[share requests](../multilingual/prompts-and-batching.md#files-that-share-a-call). How
many do depends on the load of the server, and the estimate takes a busy one. The
estimate leaves out the reasoning tokens that
some models bill, and is an approximate number that a client shows with "about".

A run that spends no credits
has no cost and no balance in its estimate, for example when the workspace drafts
with its own AI key. The estimate marks that case, so that a client can show why
the run is free. A workspace without a credit limit is marked as one, and a
client shows no balance for it. Texts that a run leaves to a person are counted
apart from the work of the run.

An estimate includes every change that the server accepted before the request.
The count reads every text of the stream, so a server can store the counts and
return them until the content, the rules or the content memory change. The cost
and the balance are those of the moment of the request. A client can also read the
stored counts without waiting. They then have the time they were counted at and a
mark when something changed since. Reading an estimate changes nothing on the
server. A client that needs new counts sends a request to count the stream. One
count is going on for a stream at a time, for all clients.

A run reports its state, its completed passes, a status for each language, and
its current loop phase. It ends in one of four states:

| State | Meaning |
| --- | --- |
| `converged` | every gated language is shippable |
| `parked` | work remains that the run cannot advance; the **stall reason** gives the cause |
| `failed` | the loop broke |
| `canceled` | a person stopped it |

A cancel stops the run and changes nothing else. The work the run read stays
owed, so the stream's next run derives the same items. With `on-push`, the
server takes the stream again as it would for any owed work.

A run whose loop ends in an internal error stays open, and the server takes
it again on its next round. After three such attempts in a row on one server,
the server ends the run as `failed` with the stall reason `drive_panicked`.
The work marked so far counts as read, so the stream starts no run until new
work is marked (a push, a review) or a client starts one.

The stall reason is an open vocabulary. The framework defines `needs_ai_key`,
`rate_limited`, `no_progress`, `checks_failing`, `source_not_ready` and
`no_target_locales`. A server adds its own, such as the hold reasons below. A
client shows an unknown reason as text.

### Run events {#run-events}

A run emits the framework's event protocol (`core/convergence.Event`): pass
start, language start, progress counts, language done, pass done,
materialized, log lines, and exactly one `done` with the final state and stall
reason. `kapi up --json` prints the same events as NDJSON, and the desktop app
reads the same shape. Every surface therefore renders a run the same way,
wherever the run executes.

The counts of an event are those of its pass. A language's own standing in the
run (`convergence.Standing`) adds the passes up: how many of its texts have a
translation, how many of those the run drafted with AI or recycled, how many an
earlier run had drafted, and how many fail a check after the last pass. A text
that a later pass drafts again counts once. A server stores that standing in the
run's record, so a client that reads the record and one that followed the events
report the same numbers.

A server sends a run's events as server-sent events, each with an id. A client
that loses the connection reconnects with the last id it received, and the
server replays only the later events. The client treats a connection that
closes cleanly before `done`, or is silent too long, as dropped. It never
treats it as the end of the run. The server sends heartbeats so an idle run
keeps its connection. A server that is replaced during a run closes the
connection as soon as it begins to stop. The client connects again for as long
as it repeats any request
([a short absence of the server](push-and-pull.md#short-absence)). The run goes
on meanwhile.

A run can change servers, for example during a deployment. Its events stay one
sequence with one standing. The next server starts from the events that are
stored and waits for the jobs of the open pass that still run. It ends that pass
and numbers its own passes after it. What the run drafted before the change, or
while no server worked on it, is work of the run: it is in the counts, gets its
review tasks and is delivered.

### Stream state {#stream-state}

The server keeps one **needs-work** row per stream, item and language while
that item has outstanding work in that language. A row is in one of three
states:

- **needs work**: the loop will process it.
- **held**, with a reason: the loop skips it until the reason clears.
- **needs a person**: drafts were tried and the work is still outstanding, so
  a person must decide.

A new mark on the item, such as a source change or a check request, moves a
row on hold or a needs-a-person row back to needs work. Rows that no pass has read
yet are counted as unread.

The server derives the stream's state from the rows. It reports the first
state in this table that applies:

| State | Meaning |
| --- | --- |
| `working` | a run is working the stream |
| `held` | work is outstanding and on hold; `hold_reason` gives the reason that has kept work on hold the longest |
| `needs_person` | the remaining work needs a person |
| `behind` | activity on the stream stopped while languages still have outstanding work |
| `converged` | no work is outstanding |

The response also counts the rows by state and hold reason, shows for each
language whether it passed or is behind, and identifies the latest run.
`kapi status` and `kapi up` print this as one line when the stream has
outstanding work.

### Hold reasons {#gates-that-hold-work}

| Hold reason | Work is put on hold when | Released when |
| --- | --- | --- |
| `source_not_ready` | the source is below the project's `translate_after` level | the source settles, a word rule or the voice changes, or the level is lowered |
| `ai_unavailable` | the AI provider fails | the provider responds again |
| `needs_credits` | the workspace has no credits for the shared key | its balance changes |
| `quota_exceeded` | the workspace is over its AI limit | the limit resets or rises |
| `provider_quota` | the workspace's own AI provider rejects requests because its quota is used up | the workspace changes its AI provider settings |
| `needs_ai_key` | the workspace's own AI provider rejects its key, model or account | the workspace changes its AI provider settings |
| `read_only` | the workspace accepts no changes, such as after the end of its trial. Content memory is not used either | the workspace accepts changes again |
| `drafting_off` | a preview stream's work needs a draft ([Streams and previews](streams-and-previews.md#drafting-in-a-preview-stream)) | a member turns drafting on |
| `first_import` | the content is the first import of a connected repository, which starts no run by itself | a person starts its translation, or a later sync changes the item |

When the AI provider fails during a run, the server puts the run's remaining
work on hold with `ai_unavailable`. It cancels the jobs that had not started and parks
the run. It then probes the provider. Once the provider responds, the server
releases the work on hold one stream at a time. Each release opens a run or joins
the stream's active run. Work released after that run's final read remains
unread. With `on-push` the server can pick it up automatically. With `manual`
the client can request another run if the stream is behind.

During the outage the client receives a parked run with stall reason
`ai_unavailable` and a stream on hold for the same reason.

A job that fails on an account rather than on its item stops the run the same
way. The worker records whose account failed and whether the cause was a used-up
quota, read from the provider's typed error and never from its text.
The platform's own key gives `ai_unavailable`. The workspace's own provider
gives `provider_quota` for a quota and `needs_ai_key` otherwise. The
workspace's usage limit and credits give `quota_exceeded` and
`needs_credits`. The other jobs of the push stop before their AI step, and
the work stays on hold until its release. The server returns
503 with `Retry-After` to any request that needs the provider.

Drafting and the work on terms never move from the provider a workspace saved to
the platform's. When the saved provider cannot be read, the job is tried again,
and ends with the reason after its last attempt.

Before work is put on hold for an AI budget (`ai_unavailable`, `needs_credits`,
`quota_exceeded` or `provider_quota`), the server fills what it can from content
memory. Only exact and cosmetic matches are used, as in every recycle. Recycling
calls no provider, records no AI usage and is charged no credits. When a gate
blocks drafting before any job is queued, the server queues recycle-only jobs
for the blocked items and waits for them. When a job is blocked during a run,
each job of the push has already recycled before its AI step. In both
cases the server puts only the items content memory did not finish on hold, so the
count on hold is what still needs a draft. When content memory finishes every
item, nothing is put on hold and the run continues.

A stream on hold never fails a build. Its languages with outstanding work lag, and
a pull writes the translations the server has.

### What governs a draft {#governing-a-draft}

A draft is written under the voice, the terms and the constraints in force where
its item is. A job drafts one item in one language, and reads them once,
before it calls a model, into one value. The prompt, the wording taken from
content memory, the check of the draft and the fingerprint recorded on it all
come from that value, so none of them uses a context that another did not have.
A change to a term or a voice while a job drafts takes effect with the next job.

The value is complete, or the draft is not made:

- **There is nothing to read.** A project without terms, an item in no
  collection and a point with no voice are valid results. The draft is made
  without them.
- **It could not be read.** The job stops before it calls a model, waits, and is
  tried again a bounded number of times. After the last attempt it reports what
  could not be read, and for which project. The translations already written
  stay. A person who asks for a translation in the editor reads the same
  sentence at once.
- **It is bound and cannot be used.** The workspace no longer has the voice, a
  rule in it is invalid, or a point of the project manifest does not resolve.
  Another attempt would have the same result, so the draft is made without that
  part. The run reports this once, in a log line with the part and its remedy,
  however many files and languages it drafts. The checks also report a voice
  that is missing.

Every surface that shows a translation, and every check of one, keeps the last
two apart as well: a voice that could not be read never counts as no voice.

### Rechecks {#rechecks}

A change to terms, a voice profile or a decision can change the check results
for existing translations. The server marks those translations for a
**recheck**. A person who manages the project can also request one. A recheck
run checks every marked translation without AI.

### Redrafts of failing translations {#check-redrafts}

A run checks the translations of each fully translated language at their
point. A translation that fails and that a model wrote is drafted once more, and
the prompt of that draft contains the failed check and its finding. A
translation a person, an agent or the content memory wrote is never drafted
again: it stays failing until a person reviews it. A check that only binding the
voice again can fix is no reason to draft. Neither is a translation that is its
source's text: a model that returned the source once mostly returns it again,
and a name or a number is its own translation.

A word that a region takes from its language
([Regions of a language](../context/terms.md#regions)) can begin to apply after a
translation was made. A draft that fails only for such words is drafted again in
three cases:

- The draft was made with the word in its prompt.
- A person changed a term of the concept, and the translations are rechecked for
  that decision.
- A person requested a recheck of the stream.

Until then the draft waits for review, and no run uses AI for it. A translation
that a person approved without the word keeps its text and its approval in every
case. It fails the ship check, so it is withheld until a person changes it or the
term.

Each translation gets one redraft per revision of its source. The server
records the redraft, by item, unit, language and source revision, before it
drafts. A redraft that fails again waits for review, and the loop drafts that
translation no more until its source changes. The rest of the item stays with
the runs. A run whose remaining work is such translations parks with
`checks_failing`. The pass that drafts the redrafts counts as progress, so a
run that finds them after a pass goes on to draft them.

### Prompt contract changes {#prompt-contract}

Each AI translation records the version of the prompt contract it was made
under. Some translations were made under an older contract and have no
decision from a person yet. When the server translates under a newer contract,
the project property `redraft_on_contract_change` sets what happens to them:

- `ask`, the default: the server reports their number and the cost of drafting
  them again. A person who manages the project keeps them or requests new
  drafts.
- `always`: the stream's next run drafts them again.
- `never`: they stay, and the server does not prompt anyone.

A connected `kapi up` reads the same property for its local runs.

## Consequences {#consequences}

- The terminal, `--json`, the desktop app and a server all use one event
  protocol, so a run looks the same wherever it executes.
- After an outage or an empty budget, work on hold resumes automatically. Nobody
  needs to restart a failed run.
- A build can report a stream's outstanding work, and the reasons, without
  starting a run.
- The vocabularies (stall reasons, hold reasons) are open. A client prints an
  unknown value and continues.

## Related {#related}

- [Server protocol](server-protocol.md)
- [Push, pull and the sync tree](push-and-pull.md)
- [Streams and previews](streams-and-previews.md)
- [Kapi Desktop](../surfaces/kapi-desktop.md#runs-go-through-the-up-venue)
- [Block state and the decision record](../context/block-state-and-decisions.md#stale-and-rejected-blocks-are-work)

## Implementation notes {#implementation-notes}

- [The server protocol wire](../../implementation/server/server-wire.md#convergence): the estimate, run, event and stream-state routes.

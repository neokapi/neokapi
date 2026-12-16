---
id: server-convergence
sidebar_position: 4
title: "Convergence on the server"
description: "Architecture decision: how kapi observes the convergence loop a server runs. kapi up dispatches to the server venue; a run is started or reused per stream, streams one event protocol, and ends converged, parked, failed or canceled; each stream reports the work it owes and why work is held, including AI gates that pause and release work on their own."
keywords: [convergence, kapi up, server run, run events, SSE, stall reason, needs work, held, needs person, ai_unavailable, needs_credits, quota_exceeded, drafting_off, recheck, prompt contract, redraft, server venue, architecture decision, neokapi]
---

import { GatedLoopDiagram } from "@neokapi/docs-shared";

# Convergence on the server

## Summary {#summary}

`kapi up` runs the convergence loop: settle the source, recycle and draft
translations, check them, and stop when each language clears its bar or needs a
person. In a connected project the loop runs on the server. kapi pushes, asks
the server for a run, follows the run's events, and pulls the result. The
events are the same protocol a local run prints.

Between runs the server keeps a **needs-work set** per stream and reports a
**stream state**: working, held, needs a person, behind, or converged. Held
work names its reason. An AI outage, an exhausted budget, an unsettled source
and a preview stream with drafting off each hold work, and the server releases it on
its own when the cause clears.

## Context {#context}

A local `kapi up` runs on the developer's keys while the command runs. A team
wants the loop to run on shared keys and shared content memory, after every
push, whether or not anyone is waiting. It also wants a build to report where a
stream stands without running anything: what is owed, what is waiting for a
person, what is held and why.

So kapi needs two views of the server's loop: a run it can follow while it
waits, and a stream state it can read at any time.

## Decision {#decision}

### Where `kapi up` runs {#where-kapi-up-runs}

`kapi up` decides its venue once, in `host.App.ResolveUpVenue`, for every
surface that offers the verb. The loop runs on the server when the recipe binds
a venue and an installed plugin provides the server half; otherwise it runs
locally. `--local` keeps the loop on this machine in a connected project and
then pushes, so the server's copy is current. `--server` refuses to fall back.
A plan (`--plan`) never dispatches: the local plan over the working tree
previews what the server would do.

On the server venue, `kapi up` is a push, a run, and a pull:

1. Push the checkout ([Push, pull and the sync tree](push-and-pull.md)).
2. Ask the server for a run of the stream. When a run of that stream is
   already going, the server answers with it instead of starting another.
3. Follow the run's events until it ends.
4. Pull the stream.

The recipe's `converge:` policy governs the server's own clock: with `on-push`
the server starts a run after every push that lands content; with `manual` only
when asked ([the server venue](the-server-venue.md#the-recipe-binding)).

### The loop a server runs {#the-loop}

<GatedLoopDiagram
  nodes={[
    { kind: "phase", role: "source", label: "settle source", steps: ["source checks", "source review"] },
    { kind: "gate", label: "source gate", sub: "translate_after", hold: "held: source_not_ready" },
    { kind: "phase", role: "translate", label: "produce", steps: ["recycle from content memory", "draft with AI", "target checks"] },
    { kind: "gate", label: "AI gate", sub: "provider · budget · drafting", hold: "held: ai_unavailable, needs_credits, quota_exceeded, drafting_off" },
    { kind: "gate", label: "ship gate", sub: "bars per language", hold: "needs a person" },
    { kind: "done", label: "converged" },
  ]}
  caption="Work that a gate stops is held with a reason, or left to a person. Held work is released when its cause clears."
/>

A server runs the same loop a local `kapi up` runs, on its own stores and
keys, under the project's governance as a checkout resolves it
([the context store and graph](../context/context-store-and-graph.md#hosted-venue-governance)).

### A run {#a-run}

A run converges one stream. A client starts one with a **trigger** (`cli` from
kapi), optional languages, and a **scope**: `all`, `ready-only` (translate only
what the source gate admits), or `none` (start nothing). The server may also
start runs itself, for a push, a recheck, or work it released.

Before a run, a client may ask for an **estimate**. It starts nothing and calls
no AI provider. It splits the source into ready and held, and per language the
work content memory would recycle and the work AI would draft, with a token and
cost estimate and the workspace's balance.

A run reports its state, the passes it has run, a standing per language, and
the loop phase it is in. It ends in one of four states:

| State | Meaning |
| --- | --- |
| `converged` | every gated language is shippable |
| `parked` | work remains that the run cannot advance; the **stall reason** says why |
| `failed` | the loop broke |
| `canceled` | a person or a server restart stopped it |

The stall reason is an open vocabulary. The framework defines `needs_ai_key`,
`rate_limited`, `no_progress`, `checks_failing`, `source_not_ready` and
`no_target_locales`; a server adds its own, such as the hold reasons below. A
client shows a reason it does not know as text.

### Run events {#run-events}

A run emits the framework's event protocol (`core/convergence.Event`): pass
start, language start, progress counts, language done, pass done,
materialized, log lines, and exactly one `done` that carries the final state
and stall reason. `kapi up --json` prints the same events as NDJSON, and the
desktop app reads the same shape. So a surface renders a run the same way
wherever it runs.

A server serves a run's events as server-sent events, each with an id. A client
that loses the connection reconnects with the last id it saw, and the server
replays only what follows. A connection that closes cleanly before `done`, or
stays silent too long, is a dropped connection, never the end of the run. The
server sends heartbeats so an idle run keeps its connection.

### Stream state {#stream-state}

The server keeps one **needs-work** row per stream, item and language while
that item owes work in that language. A row is in one of three states:

- **needs work**: the loop will take it.
- **held**, with a reason: the loop leaves it until the reason clears.
- **needs a person**: drafts were tried and the work is still owed, so a
  person decides.

A new mark on the item (a source change, a check request) returns a held row
or one that needs a person to needs work. Rows no pass has read yet are
counted as unread.

From the rows the server reports the stream's state, the first that applies:

| State | Meaning |
| --- | --- |
| `working` | a run is working the stream |
| `held` | work is owed and held; `hold_reason` names the reason that holds work longest |
| `needs_person` | the work left is a person's |
| `behind` | the stream went quiet with languages owing work |
| `converged` | nothing is owed |

The answer also counts the rows by state and hold reason, says per language
whether it passed or is behind, and names the latest run. `kapi status` and
`kapi up` print it in one line when the stream owes work.

### Gates that hold work {#gates-that-hold-work}

| Hold reason | Holds work when | Released when |
| --- | --- | --- |
| `source_not_ready` | the source is below the project's `translate_after` level | the source settles, or the level is lowered |
| `ai_unavailable` | the AI provider fails | the provider answers again |
| `needs_credits` | the workspace has no credits for the shared key | its balance changes |
| `quota_exceeded` | the workspace is over its AI limit | the limit resets or rises |
| `drafting_off` | a preview stream's work needs a draft ([Streams and previews](streams-and-previews.md#drafting-in-a-preview-stream)) | a member turns drafting on |

When the AI provider fails during a run, the server holds the run's remaining
work with `ai_unavailable`, takes back the jobs that had not started, and parks
the run. It then probes the provider and, once it answers, releases the held
work one stream at a time and starts a run for each. A client sees a parked run
with stall reason `ai_unavailable` and a stream held for the same reason; it
needs to do nothing. A request that needs the provider while it is down is
answered 503 with `Retry-After`.

A held stream never fails a build: the languages it owes lag, and a pull writes
what the server holds.

### Rechecks {#rechecks}

A change to terms, a voice profile or a decision changes what the checks
would say about translations already written. The server marks those for a
**recheck**, and a person who manages the project can ask for one. A recheck
run checks every marked translation without AI, and drafts again only the
failing translations a model wrote.

### When the prompt contract changes {#prompt-contract}

Each AI translation records the version of the prompt contract it was made
under. When the server
translates under a newer contract, the project property
`redraft_on_contract_change` says what happens to translations made under an
older one that no person has decided yet:

- `ask`, the default: the server reports how many there are and what drafting
  them again would cost, and a person who manages the project keeps them or
  asks for them again;
- `always`: the stream's next run drafts them again;
- `never`: they stay, and nothing asks.

A connected `kapi up` reads the same property for its local runs.

## Consequences {#consequences}

- One event protocol serves the terminal, `--json`, the desktop app and a
  server, so a run looks the same wherever it executes.
- An outage or an empty budget turns into held work that resumes by itself,
  rather than a failed run someone must restart.
- A build can report what a stream owes, and why, without starting a run.
- The vocabularies (stall reasons, hold reasons) are open: a client prints an
  unknown value and goes on.

## Related {#related}

- [The server venue](the-server-venue.md)
- [Push, pull and the sync tree](push-and-pull.md)
- [Streams and previews](streams-and-previews.md)
- [Kapi Desktop](../surfaces/kapi-desktop.md#runs-go-through-the-up-venue)
- [Block state and the decision record](../context/block-state-and-decisions.md#stale-and-rejected-blocks-are-work)

## Implementation notes {#implementation-notes}

- [The server venue wire](../../implementation/server/server-wire.md#convergence): the estimate, run, event and stream-state routes.

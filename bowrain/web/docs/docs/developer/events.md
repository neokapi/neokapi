---
title: Event System
sidebar_position: 13
---

# Event System and Automation

Architecture: [Events and automation](/developer/architecture/events) and [Server runs](/developer/architecture/convergence).

The event system provides pub/sub for reacting to content changes, triggering
automation rules, and delivering webhooks. In a deployment the bus runs on
Redis Streams (`BOWRAIN_EVENT_BACKEND=redis`), shared by the server and the
worker; the in-process `ChannelEventBus` below backs single-process
development and tests.

The run events and stream states a client reads follow the server
protocol in [the server run contract](https://neokapi.github.io/next/contribute/architecture/server/server-convergence).

## EventBus {#eventbus}

The `ChannelEventBus` is an in-process pub/sub implementation. Each subscriber has a
goroutine and a queue of its own, so a slow handler delays neither the publisher nor
another subscriber:

```go
bus := event.NewChannelEventBus()

// Subscribe to specific event types
sub := bus.Subscribe(platev.EventBlockUpdated, func(e platev.Event) {
    fmt.Printf("Block %s updated in project %s\n", e.Data["block_id"], e.ProjectID)
})

// Subscribe to all events
allSub := bus.SubscribeAll(func(e platev.Event) {
    fmt.Printf("Event: %s\n", e.Type)
})

// Unsubscribe
bus.Unsubscribe(sub)
```

A consumer group (`SubscribeGroup`) whose handler returns an error has the
event delivered again: four retries over about twenty seconds, beside the
subscriber's queue so later events keep flowing. An event that still fails is
a dead letter. It is logged at error level, reported to Sentry with the event
id, and counted in `bowrain_events_dead_lettered_total`. The retries are only
in memory, so a restart loses them; the Redis bus keeps them across restarts.

A queue grows with the events that wait in it, up to a fixed bound. Past the bound,
the bus drops an event, logs a warning and counts it in
`bowrain_events_dropped_total`.

The event types are declared in `bowrain/core/event` (imported as `platev`
above); the bus, the emitting store decorator, the automation engine and
webhook delivery live in `bowrain/event`.

## Event Types {#event-types}

| Event                        | Emitted when                                   |
| ---------------------------- | ---------------------------------------------- |
| `block.created`              | A block is stored for the first time           |
| `block.updated`              | Blocks are updated. A write of many blocks sends one event per 1,000 blocks, listing them in `block_ids` with their number in `block_count`; a one-block event also has its id in `block_id` |
| `block.deleted`              | A block is deleted                             |
| `project.created`            | A project is created                           |
| `project.updated`            | A project is updated                           |
| `project.deleted`            | A project is deleted                           |
| `version.created`            | A version snapshot is created                  |
| `collection.created` / `collection.updated` / `collection.deleted` | A collection changes |
| `item.created` / `item.deleted` | An item is added or removed                 |
| `item.retired`               | A push to `main` found files gone from the source and retired their items. One event per push: `items` lists them and `count` is their number |
| `connector.pull.completed`   | A pull from a connector completes              |
| `connector.push.completed`   | A push or the sync of a repository completes. `items` lists the files it changed. A sync that is [too large to start work by itself](/developer/architecture/connectors#where-connectors-run) has `files_left_out` instead |
| `connector.push.sent_for_review` | A push stores no content and sends source approvals for review |
| `source.preview.pushed`      | A preview push lands in an overlay stream, which drafts with AI only once drafting is turned on |
| `connector.sync.completed`   | A connector sync completes                     |
| `push.automations.completed` | Every automation for a push has completed      |
| `convergence.activity.summarized` | A stream goes quiet, or an hour passes while it stays busy: one summary of its runs since the last one |
| `content.publish_requested`  | A member asked for a stream's translations bundle to be published now |
| `content.revoke_requested`   | A project's translations bundles are to be taken off the delivery bucket: its members turned publishing off, it stopped being public, it was archived or deleted, or its workspace was deleted |
| `work.drafted`               | Drafts were queued on a stream since its last summary |
| `work.check_failed`          | Rechecks failed and became drafts              |
| `work.held`                  | Work was held, with the hold reasons in `reasons` |
| `work.needs_person`          | Drafts kept leaving work owed, and the rows are left to a person |
| `work.tried_again`           | A person sent work that needed a person back to drafting |
| `work.rechecked`             | A person asked for a stream's translations to be checked again |
| `item.converged`             | Items were found current                       |
| `language.passed_check` / `language.fell_behind` | A language has no work left on a quiet stream, or has work again |
| `flow.started`               | A flow begins execution                        |
| `flow.failed`                | A background job fails for good, after any retries; it drives the [job-failure notice](/server/automation#when-a-job-fails) |
| `flow.completed`             | Declared; no execution path emits it, so no automation trigger fires on a flow finishing |
| `extraction.completed`       | Term extraction completes                      |
| `quality.gate.pass` / `quality.gate.fail` | A language's ship-gate result changes |
| `review.completed`           | A project's review queue is emptied            |
| `review.decided`             | One block's target is approved, rejected, or un-reviewed |
| `review.bulk_approved`       | An approve-passing pass promotes a language's passing targets |
| `review.push_decided`        | A push moves review states in a language: one event per push and language, with the count per decision in `decisions` and the push's `correlation_id` |
| `source.approval.proposed`   | A push contains source approvals the pusher may not make, and they are sent to a reviewer. A push sends one event per 200 approvals, listing them in `proposals` with their number in `proposal_count`; a one-approval event also has its id in `proposal_id` |
| `source.approval.accepted` / `source.approval.declined` | A reviewer accepts or declines a proposed source approval |
| `source.approval.lapsed`     | The source of a proposed approval changes before anyone decides it. A write that lapses many sends one event per 200, listed in `proposals` like `source.approval.proposed` |
| `source.proposal.settled`    | A write gives a text the wording of an open proposal. The proposal is closed, and the actor is who wrote it, or `system` when the text already had the wording as somebody approved the proposal. The data is that of `source.approval.lapsed` |
| `content.changed`            | A change set is committed to a stream: who sent it, from which surface, and the correlation id of its history rows |
| `content.access_changed`     | A block moves along the access ladder (open, restricted, published) that controls who may edit it |
| `context.recorded`           | A push, an answer or a voice edit changes a project's context: one event per write. `counts` has the number of items by kind and operation, where `propose` is an operation that waits for a decision. An approval lists the user ids of the members who proposed the change in `proposed_by` |
| `context.answered`           | The answers of a push concern changes that wait for review. The open changes that hold them are then updated, replaced or closed |
| `voice.check.started` / `voice.check.completed` | A voice check runs            |
| `voice.drift` / `voice.corrected` / `voice.profile.updated` | A voice profile drifts, is corrected or is updated |
| `forge.draft_label.refused` | Someone who may not turn drafting on adds the `bowrain:draft` label to a pull request. The data has `repo`, `pr`, `pr_url`, `sender` (the GitHub login), `stream` and `workspace_slug`. The project's managers are notified |
| `stream.created` / `stream.merged` / `stream.deleted` / `stream.locked` / `stream.unlocked` / `stream.tagged` | A stream changes |
| `member.*`, `role.template.*`, `invite.*`, `token.*`, `auth.*`, `authz.denied` | Membership and access |
| `rollback.performed`, `platform_config.changed`, `account.internal_changed` | Administration |

The canonical list is the `EventType` constants in
`bowrain/core/event/event.go`. The automation editor offers only the types an
execution path emits.

An overlay stream contains a proposed change over main: a GitHub pull request
(named `pr/<n>`), a GitLab merge request (`mr/<iid>`), or a preview a person
named. An event about an overlay has `stream_kind: overlay` in its data, and
`source.preview.pushed` also has the overlay's origin as
`overlay_origin_kind` and `overlay_origin_ref`, such as
`github_pull_request` and `owner/repo#142`. An event about an overlay files
no activity-feed entry and notifies no one, because an overlay is shown where
it came from. No `quality.gate.*` event is published for an overlay.
`forge.draft_label.refused` has the overlay in `stream` but no `stream_kind`:
it notifies the members who manage the project, and only them, because the
check on the pull request lists none of them.

When a pull request merges into the tracked branch, a reviewer's decisions on
recycled translations in its overlay become decisions on main, attributed to
the reviewer. A decision on content that main does not have yet, such as a
string in a file the pull request added, waits until main's next push brings
the content and content memory recycles the same translation there. Main then
takes it through the same checks as a decision made on main. A decision main
has not taken after 14 days is dropped.

## EventEmittingStore {#eventemittingstore}

The `EventEmittingStore` decorator wraps a `ContentStore` and emits events on all mutations:

```go
cs, err := sqlitestore.NewSQLiteStore("working-copy.db")
if err != nil {
    log.Fatal(err)
}
bus := event.NewChannelEventBus()
emittingStore := event.NewEventEmittingStore(cs, bus)
```

## Automation Rules {#automation-rules}

The automation engine evaluates rules triggered by events. It takes the bus and
an `ActionExecutor`, which runs a rule's actions (`run_flow`, `notify`, and
the rest) when a rule matches:

```go
engine := event.NewAutomationEngine(bus, executor)
engine.AddRule(event.AutomationRule{
    Name:      "auto-draft-on-push",
    EventType: platev.EventPushCompleted,
    Conditions: []event.Condition{
        {Field: "project_id", Operator: "equals", Value: "proj-1"},
    },
    // Actions are executed by the ActionExecutor.
})
engine.Start(ctx)
```

### Loop Prevention {#loop-prevention}

Automation chains are tracked via `CausationID`. If a chain exceeds the maximum depth (default 5), it is automatically broken to prevent infinite loops.

## Quality gate events {#quality-gate-events}

The server publishes `quality.gate.fail` and `quality.gate.pass` from the ship
gate (`bowrain/server/shipgate_events.go`). After a write that changes what a
project's ship states are derived from, and when a run or a background pass
over its translations ends, it compares each language's gates
(`store.ShipGateResults`) with the failures it has already announced, which the
content store keeps in `ship_gate_failures`. Reading a page or the ship feed
publishes nothing.

- An unmet gate with no announced failure, or whose `not_checked` value
  changed, publishes `quality.gate.fail` and is recorded.
- An announced failure whose gate is met again publishes `quality.gate.pass`
  and is cleared.
- Translations that fail because the server's checks changed publish nothing.
  A verdict has the revision of the checks that made it (`shipGateAlgorithm`).
  When a translation passed another revision and was not written since, its
  verdict is marked `found_by_new_checks` until the translation passes. A
  `checks` gate that is unmet only because of marked translations opens no
  failure.
- Any other result publishes nothing. A gate the derivation did not evaluate,
  such as the checks below full coverage, opens and clears nothing. The `checks`
  and `terms` gates of a language with translations that still wait to be judged
  are announced when the pass over them ends.

The gates are `translated`, `checks`, `terms`, `stale` and `rejected`. Each
event contains the project in `ProjectID` and this data:

| Key | Value |
| --- | --- |
| `gate_name` | The gate |
| `locale` | The language |
| `stream` | The stream the content is on |
| `actual` | Translated blocks for `translated`, and blocks at fault for every other gate |
| `required` | Total blocks for `translated`, and `0` for every other gate |
| `not_checked` | `true` when the gate is unmet because the language has no content or a check has no result |
| `ship_state` | The language's derived ship state |
| `workspace_id`, `workspace_slug` | The project's workspace |

A failure notification has the group key
`quality-gate:<project>:<stream>:<gate>:<locale>` (`event.QualityGateGroupKey`),
and the pass for the same gate marks it read. The events block no operation.

## Notification links {#notification-links}

Every notification stores the address of the page it is about in `link_url`: a
path of the web app, or the full address of another site such as a pull
request. The web app opens the path, and an email puts `BOWRAIN_APP_PUBLIC_URL`
in front of it. A server without that setting emails no notifications, because
every one of those emails contains the link to the settings that turn it off.
`bowrain/applink` builds the paths, one function for each page, and its test
compares them with the web app's routes.

## Webhooks {#webhooks}

Webhook delivery with HMAC-SHA256 signing and retry is a library primitive in
`bowrain/event`; no workspace-facing surface configures outbound webhooks.

```go
wh := event.WebhookDelivery{
    URL:    "https://example.com/webhook",
    Secret: "shared-secret",
}
err := wh.Deliver(ctx, eventData)
```

Signature verification on the receiving end:

```go
valid := event.VerifySignature(payload, signature, secret)
```

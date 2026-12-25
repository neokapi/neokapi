---
title: Automation
sidebar_position: 11
description: Bowrain's two layers of automation, server-side rules that respond to events across a workspace, and local rules declared in kapi.yaml for kapi-driven CLI and CI workflows.
---

import { ThemedImage } from "@neokapi/docs-shared";

# Automation

Automation runs flows, opens review tasks and sends notices without anyone
starting them by hand. Bowrain has two layers:

- **Server-side rules**, set in the web app, respond to events across the
  workspace.
- **Local rules**, declared in `kapi.yaml`, run around kapi commands in
  CLI and CI workflows.

## Server-side automation {#server-side-automation}

Server-side automations are event-driven rules of one project. You set them in the
web app, in **Settings** under **Automations**. They respond to events on the server and
trigger actions such as running flows or sending notifications. Because they
react to events on the server, they apply to content from **any connector**.

The Automations page has three tabs: **Runs** (run history), **Rules**
(trigger, conditions and actions) and **Flows** (the flow canvas; see
[Server-side flows](/server/flows)). The Flows and Rules tabs share one editor,
so you write a `run_flow` action and the flow it runs in one place.

<ThemedImage
  alt="The Automations page with the Runs, Rules and Flows tabs"
  sources={{
    light: "/img/web-app/light/automations.png",
    dark: "/img/web-app/dark/automations.png",
  }}
/>

### Triggers {#triggers}

A rule fires on one of these events:

| Trigger | Fires when |
| --- | --- |
| `connector.push.completed` | Content is pushed, from a checkout or a repository |
| `project.updated` | Project settings change |
| `quality.gate.fail` | A language stops meeting a ship gate |
| `push.automations.completed` | Every automation for a push has completed |
| `source.review.completed` | A source review task is completed |

No trigger covers an upload or a fetch, so a rule cannot react to them. They
[start a run](/server/staying-up-to-date#who-starts-a-run) without a rule. No
event fires when a flow finishes, so a rule cannot chain on a flow's completion.

### Creating rules {#creating-rules}

1. Pick the project, open **Automations** in **Settings**, and select **Rules**
2. Click **New Rule**
3. Select a trigger event
4. Add optional conditions (filter by project, locale, or event data)
5. Add one or more actions. A `run_flow` action picks a flow from the project's
   flow registry (the built-in catalog plus any project flows authored on the
   Flows tab); the same flow applies to content from any connector
6. Save and enable the rule

Rules and the flow definitions they reference are persisted through the
project-scoped REST API: `/api/v1/:ws/:id/automations` for rules and
`/api/v1/:ws/:id/flows` for flow definitions. Rules can be reordered, disabled,
and duplicated from the editor. Bowrain checks a rule when you save it: every
action must be one the server runs, and a `run_flow` action must name a flow
the project can see. A rule that saves will fire.

### Actions {#actions}

| Action                 | What it does                                                                 |
| ---------------------- | ---------------------------------------------------------------------------- |
| `run_flow`             | Runs a flow over the project's stored content and writes the results back    |
| `auto_translate`       | Starts translation jobs for the pushed items in every target language        |
| `create_review_tasks`  | Opens a review task per target language for the project's reviewers          |
| `create_source_review` | Opens a source review task                                                    |
| `notify`               | Tells the project's members in the app that the rule ran                     |

A `run_flow` action takes these parameters:

| Parameter        | Meaning                                                                                                   |
| ---------------- | --------------------------------------------------------------------------------------------------------- |
| `flow`           | The flow to run: a built-in flow or one authored on the project's Flows tab. Required.                    |
| `stream`         | The stream to read and write. Defaults to the event's stream, or `main`.                                  |
| `items`          | Comma-separated item names. Defaults to the event's items (a push's files), or every item.                |
| `target_locales` | Comma-separated target locales, one pass each. Defaults to the project's target languages.                |

The flow runs in the background over one item at a time, and the run's step
records what it wrote. A flow the project cannot see, a flow whose tool this
server lacks, or a tool that fails part way marks the step failed with the
reason, in the run history and in the execution history.

### Run history {#run-history}

The **Runs** tab of **Automations** records every server-side automation run, with
its trigger, its steps, the outcome of each step, and per-step logs. A run in
progress updates in place as each step starts and finishes. Check it when a rule
did not do what you expected.

## Local automation (CLI) {#local-automation-cli}

Local automations run in kapi with the bowrain plugin. You declare them at the
top level of your project's `kapi.yaml`. They run actions before or
after a push or a pull, for developer and CI workflows.

### Configuration {#configuration}

Add an `automations:` section to `kapi.yaml`:

```yaml
automations:
  - name: checks-before-push
    trigger: pre-push
    actions:
      - type: run_flow
        config:
          flow: qa

  - name: checks-after-pull
    trigger: post-pull
    actions:
      - type: run_flow
        config:
          flow: qa
```

### Trigger types {#trigger-types}

| Trigger     | Fires when                                           |
| ----------- | ---------------------------------------------------- |
| `pre-push`  | Before `kapi push` sends content to the server       |
| `post-push` | After `kapi push` completes successfully             |
| `pre-pull`  | Before `kapi pull` fetches content from the server   |
| `post-pull` | After `kapi pull` writes files locally               |

### Action types {#action-types}

| Action     | Description                                                               |
| ---------- | ------------------------------------------------------------------------- |
| `run_flow` | Run a flow by name over the project's collections, as `kapi run <flow>` does with no `--input` |
| `pull`     | Pull results from the server                                              |
| `push`     | Push local content to the server                                          |

`kapi up` runs the `pre-push` and `post-pull` rules. To push, wait for the
server's run and pull the results, use [`kapi up`](/connect/commands#up): no rule
waits for the server.

A local `run_flow` action takes these parameters:

| Parameter       | Meaning                                                                                              |
| --------------- | ---------------------------------------------------------------------------------------------------- |
| `flow`          | The flow to run: one declared under `flows:` in `kapi.yaml`, or a built-in flow such as `qa`. Required. |
| `fail_on_error` | `true` aborts the command when the flow's check steps report findings, or when its checks did not run: the flow has no check step, or its check steps read no content. Default `false`: report and continue. |

The flow runs as `kapi run <flow>` runs it inside the project:

- over every file the project's collections match;
- one pass per target language the flow applies to;
- with the project's voice profile and terms bound;
- with the results committed to the project store, and target files left as
  they are.

Its output, including the findings table from its check steps, prints with the
output of the command that triggered it. Under `--json` it goes to stderr, so
the command's JSON document stays intact. A flow that cannot run, because the
name is unknown or a tool fails, aborts the command whatever the value of
`fail_on_error`.

### Example: a check gate before push {#example-a-check-gate-before-push}

Prevent pushing content that fails the checks:

```yaml
automations:
  - name: checks-gate
    trigger: pre-push
    actions:
      - type: run_flow
        config:
          flow: qa
          fail_on_error: true
```

If `qa` reports findings and `fail_on_error` is `true`, the push is aborted
before anything is sent, with the findings summary and the exit code
`kapi check` uses for a failed gate. Without `fail_on_error` the findings are
reported and the push goes ahead.

A flow can end without a verdict in two ways, and both count as checks that did not
run:

- A check step over no content block, for example when every matched file is
  empty, reports the cause `nothing_to_check`.
- A flow with no check step, such as `pseudo-translate`, reports the cause
  `content_not_checked`. With `fail_on_error` the push is aborted with
the cause and the exit code `kapi check` uses when a check did not run. Without
it, the command prints the cause and the push goes ahead.

### A run after every push {#catching-up-on-every-push}

Bringing a project up to date after a push needs no automation rule. The project's
`server.converge` setting controls it. With the default, `on-push`, the server
starts a [run](/server/staying-up-to-date) after every push, and anyone can watch
it:

```yaml
# kapi.yaml
server:
  url: https://bowrain.example.com/my-team/abc123
  converge: on-push        # on-push (default) | manual
```

`kapi push` from CI only pushes, and the server then brings the project up to
date on its own. `kapi up` pushes, *watches the run*, then pulls. See
[How content stays up to date](/server/staying-up-to-date).

The policy is sent with every push to the project's default stream. Setting
`converge: manual` in `kapi.yaml` takes effect on the next such push by anyone
who may push the project, a CI token included. Returning to `on-push` starts
server runs again automatically, so it takes a push from a workspace owner or
admin. See
[Settings a push carries](/connect#settings-a-push-carries). You can also change
the policy [in the web app](/server/staying-up-to-date#draft-at-once-or-wait),
and the next `kapi pull` writes it into `kapi.yaml`.

Every run, started by a push, by `kapi up`, or manually, appears on the
project's **Runs** page, with its state (*Running*,
*Up to date*, *Waiting for review*), its trigger, the pass count, and a per-locale summary
such as "3 shippable · 1 waiting for review". A **Run now** button starts a run from the
app, and an in-flight run can be canceled. Translations waiting for review land in the
project's [review](/server/review).

## Quality gate events {#quality-gate-events}

Bowrain derives each target language's ship state from these gates:

| Gate | What it covers |
| --- | --- |
| `translated` | Coverage |
| `checks` | The checks |
| `terms` | Terminology, where terms apply to the language |
| `stale` | Decisions on source that has changed |
| `rejected` | Wording a reviewer rejected |

When a language stops meeting a gate, Bowrain
publishes `quality.gate.fail` for that gate and language. When it meets the gate
again, Bowrain publishes `quality.gate.pass`. An unchanged result publishes
nothing, and a language whose first result meets every gate publishes no pass.
When a new version of Bowrain checks more than the one before, the app shows what
it finds in your translations, and nothing is published until another one fails.
A fail event for a gate that is unmet because a check has no result states
that reason.

Bowrain looks for changes after each push, edit and review decision, and when a
run finishes. If many translations have to be checked again, the `checks` and
`terms` events follow once that is done.

The events report state and block nothing. A rule on `quality.gate.fail` can run
a flow, and a failed gate notifies the project's members in the app and by
email, with a link to the project's languages. Each person can
[turn the email off](/server/workspaces#emails). To stop content that does not
meet a bar, gate where it is produced: `kapi check --ship` exits non-zero when a
ship gate is unmet, and a local `run_flow` action with `fail_on_error: true`
aborts the command on the flow's findings.

## When a job fails {#when-a-job-fails}

A background job that stops for good, after any retries, sends a notice. The
person who started the work receives it: whoever ran the push or the
translation. Work that Bowrain started itself, such as a run after a push or an
automation's translation jobs, sends its notice to the workspace's owners and
admins.
The notice appears in the app at once and links to the project's run history.
An email follows a couple of minutes later.

Failures are grouped by cause. Jobs in one workspace that fail for the same
reason within an hour, for example because the workspace has reached its
monthly AI usage limit, produce one notification per person. The notification
shows a running count ("40 translation jobs did not finish") and the shared
reason. The email for a group is sent once and gives the count at the time it
was written. A job that fails alone is a group of one, and its notice shows the
file and language it was processing.

Each person receives at most three job-failure emails per workspace in any
hour, whatever the causes. Failures beyond that still appear in the app. To
keep the notifications and stop the emails, turn off **Work that stopped** in
[your settings](/server/workspaces#emails).

When the workspace reaches its monthly AI usage limit or runs out of credits,
Bowrain keeps completed translations and holds the remaining work. When the
hold clears, Bowrain opens a run or adds the work to the active run. See
[Held work](/server/runs#held-work) for what to do if a manual run finishes
before it picks up that work.

## Loop prevention {#loop-prevention}

Bowrain tracks which event caused each automation. If a chain of rules goes
more than five levels deep, Bowrain stops it and logs a warning, so circular
rules cannot run forever.

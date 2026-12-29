---
title: Automation
sidebar_position: 11
description: Make a rule that starts a flow, opens a review task or notifies people when something happens in a project, and see what each rule did.
---

import { ThemedImage } from "@neokapi/docs-shared";

# Automation

A rule starts work by itself when something happens in a project. It can run a flow,
open a review task or notify people.

<span id="catching-up-on-every-push"></span>You don't need a rule to keep languages up
to date. Bowrain checks and drafts new content on its own, at once or
[when you start it](/server/staying-up-to-date#draft-at-once-or-wait). Make a rule for
what comes on top of that.

<ThemedImage
  alt="The Automations page with the tabs Runs, Rules and Flows"
  sources={{
    light: "/img/web-app/light/automations.png",
    dark: "/img/web-app/dark/automations.png",
  }}
/>

<span id="local-automation-cli"></span><span id="configuration"></span><span id="trigger-types"></span><span id="action-types"></span><span id="example-a-check-gate-before-push"></span>Rules
that run on a developer's machine around `kapi push` and `kapi pull` are in the
project's `kapi.yaml`. See
[Rules that run on your machine](/connect/kapi-yaml#local-rules).

## Make a rule {#creating-rules}

<span id="server-side-automation"></span>You need the **Developer** or **Project Admin**
role in the project, or to be an owner or an admin of the workspace.

1. In **Settings**, open **Automations** for the project, and select **Rules**.
2. Select **New Rule**, and give it a name.
3. Under **Trigger**, choose [what starts it](#triggers).
4. Under **Actions**, choose [what it does](#actions). You can add several.
5. If the rule should run only in some cases, add a [condition](#conditions).
6. Select **Create**.

The switch beside a rule turns it off and on.

### What can start a rule {#triggers}

| Trigger | It fires |
| --- | --- |
| **When content is pushed** | After a push from a repository or a computer |
| **When all automations for a push complete** | When every rule for that push has ended |
| **When project settings change** | When somebody changes a setting of the project |
| **When a quality gate fails** | When a language [stops meeting a requirement](#quality-gate-events) |

An upload, a fetch from a website or a design, and the end of a flow start no rule.

### What a rule can do {#actions}

| Action | What it does |
| --- | --- |
| **run flow** | Runs a [flow](#flows) over the project's content, and saves the results |
| **auto translate** | Drafts the files of a push in every language. It needs a trigger that is a push. After a sync of a [connected repository](/server/connectors/github) it does nothing: the project's setting for new content applies there |
| **create review tasks** | Opens a review task for each language in which something waits |
| **create source review** | Opens a task to review the original |
| **notify** | Notifies the project's members in the app |

A review task for a push goes to the members who review its language and its part of the
content. An [editor](/server/members-and-roles#editors) gets it only when no other member
can do it, and a workspace owner only when no editor can. When a push touches several parts,
such as two brands, each part gets its own people, and a person gets one task.

<span id="from-an-automation-rule"></span>For **run flow**, choose the flow. These
settings are optional:

| Setting | Without it |
| --- | --- |
| `stream`: the stream to read and write | The stream of the event, or `main` |
| `items`: names of documents, separated by commas | The files of the push, or every document |
| `target_locales`: languages, separated by commas | Every language of the project |

### Conditions {#conditions}

A condition compares a field of the event with a value: `equals`, `contains` or
`exists`. If a rule has several, all must be true.

| Trigger | Fields |
| --- | --- |
| A push | `items`: the names of the files. `workspace_slug` |
| A quality gate | `locale`: the language. `gate_name`: the requirement. `stream`, `actual`, `required` |

## Flows {#flows}

<span id="from-the-web-app"></span><span id="composing-multi-step-work"></span>A flow is
a series of steps, such as reuse, draft and check. The **Flows** tab lists the built-in
flows and your project's own. You add steps and connect them on a canvas, and can use
the flow in a rule. Built-in flows can't be changed.

- One flow can't start another. Put all steps in one flow.
- A flow works on content from any [connector](/server/connectors).
- A step that hides private text covers the steps after it in the same flow. It
  doesn't cover drafts that a run makes, or that somebody asks for on the Translate
  page. See [what the AI provider receives](/server/configuration#worker-environment-variables).
- A step works on the stored content. It can't start a program, run a script, use a
  file, or call an AI provider at an address of your own. For that, run the flow
  [with kapi](https://neokapi.github.io/framework/flows).
- The flows in a repository's `kapi.yaml` run with `kapi run`, on the developer's
  machine. The server uses only the flows saved here.

## See what a rule did {#run-history}

The **Runs** tab lists each time a rule ran, with its steps and their logs. A run in
progress updates as you watch. Look here first when a rule didn't do what you expected.

A step that failed shows the reason: the flow was deleted, this server lacks one of its
tools, a tool stopped part of the way, or the workspace has
[too few AI credits](/server/billing-and-credits#when-credits-run-out) for the next file.

## When a language stops meeting a requirement {#quality-gate-events}

The trigger **When a quality gate fails** fires once for each language and
requirement, when it is no longer met:

| Requirement | It fails when |
| --- | --- |
| `translated` | A block has no translation |
| `checks` | A block fails a check, or breaks a rule about terms |
| `terms` | The terms of a translation haven't been checked |
| `stale` | Somebody decided on a block, and the original changed afterwards |
| `rejected` | A reviewer rejected a translation, and there is no new one yet |

Bowrain looks after each push, edit and decision, and at the end of a run. The
project's members also get a notice in the app and an email, which each person can
[turn off](/server/notifications#emails).

This stops nothing. To stop a release until the requirements are met, run
`kapi check --ship` [in your build](/connect/ci).

The trigger doesn't fire for a preview of a pull request, or for what a new version of
Bowrain finds in translations that were fine before. The app shows both.

## When work stops {#when-a-job-fails}

Bowrain tries work in the background again when it fails. If it still fails, the person
who started it gets a notice in the app at once, and an email a few minutes later. For
work Bowrain started, the owners and admins get them.

Failures with the same cause within an hour give one notice, with their number. Nobody
gets more than three of these emails in an hour from one workspace. To get none, turn off
**Work that stopped** in [your settings](/server/notifications#emails).

When the workspace has used its AI credits, nothing is lost. The work waits, and
[starts again](/server/runs#held-work) when there are credits.

## Limits {#loop-prevention}

- One rule can start another. Bowrain stops after five in a row, so rules can't run in
  circles.
- An action stops after 10 minutes.

## The API {#managing-flow-definitions}

<span id="how-a-server-side-flow-runs"></span><span id="triggering-flows"></span><span id="as-part-of-a-run"></span><span id="event-flow"></span>Each
address begins with `/api/v1/<workspace>/<project>`. The same people as above may
change rules and flows.

| Call | What it does |
| --- | --- |
| `GET`, `POST /automations` | Lists the rules, or adds one |
| `PUT`, `DELETE /automations/<rule>` | Changes or deletes a rule |
| `GET /automations/runs` | Lists what ran |
| `GET`, `POST /flows` | Lists the flows, or adds one |
| `GET`, `PUT`, `DELETE /flows/<flow>` | Reads, replaces or deletes a flow |

A rule isn't saved if Bowrain doesn't have its action, or the project doesn't have its
flow. A flow is saved as `nodes` and `edges`, as the canvas draws it. Get an
existing one to see the shape.

In a rule, the names are these:

| | Names in the API |
| --- | --- |
| Triggers, in the order above | `connector.push.completed`, `push.automations.completed`, `project.updated`, `quality.gate.fail` |
| Actions, in the order above | `run_flow`, `auto_translate`, `create_review_tasks`, `create_source_review`, `notify` |

## Related {#related}

- [How content stays up to date](/server/staying-up-to-date): what happens without a
  rule
- [How drafting goes](/server/runs): follow a run

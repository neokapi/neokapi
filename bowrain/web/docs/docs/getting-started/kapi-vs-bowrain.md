---
sidebar_position: 6
title: How Bowrain and kapi fit together
sidebar_label: Bowrain and kapi
description: kapi processes local project files. Bowrain shares context across projects and adds collaborative review, connectors and server automation.
keywords: [kapi, bowrain, context graph, reach, connectors, governed review, open source]
---

import { AxisLadderDiagram } from "@neokapi/docs-shared";

# How Bowrain and kapi fit together

Each project has a [content context](/getting-started/the-context-graph):
the coordinates that set voice, terms and rules for a particular audience,
surface, market and moment. Both products resolve that context and apply it to
real files. They differ in how many projects share it.

> **kapi stores the context graph for one project. Bowrain stores the same graph
> for many projects.**

## What each product does

[kapi](https://neokapi.github.io/) is an Apache-2.0 content toolchain. It reads and
writes local files, resolves project context, runs checks, drafts text and
translates. It works without a Bowrain server or account.

Bowrain runs the same content engine for a shared workspace. Projects can reuse
voice profiles, terms and content memory. Bowrain also provides:

- **Collaborative review.** Members can review changes, record approvals and
  inspect the audit trail. See [Review](/server/review),
  [Voice and corrections](/server/context-voice) and
  [Members and roles](/server/members-and-roles).
- **Cross-project context.** Workspace terms, profiles and approved wording
  can apply to content from several projects. See the
  [Context hub](/server/context).

## From one machine to a workspace

Kapi Desktop shows where a project's context is shared, as three rungs in the
project's **Share** section. Every rung stores the same kinds of context: rules,
terms, voice profiles, content memory and the suggestions assistants recorded.
The rungs differ in who can read the context and where people make decisions
about it.

<AxisLadderDiagram
  rungs={[
    { grade: "1", name: "On this Mac", gloss: "every checkout on one machine" },
    { grade: "2", name: "Shared with your team", gloss: "a git ref, a folder or an S3 bucket" },
    { grade: "3", name: "Managed on Bowrain", gloss: "one place on the server for every project" },
  ]}
  caption="The same context, read by more people at each rung."
/>

- **On this Mac.** kapi stores the context in a workspace on your machine.
  Every clone and worktree of the project on that machine reads it. No other
  machine does.
- **Shared with your team.** The recipe sets a shared location: a git ref in
  the project's own repository, a folder, or an S3 bucket. `kapi context sync`
  downloads what others shared and uploads what your machine recorded, so every
  machine that syncs reads the same context. Each person still makes decisions
  on their own machine.
- **Managed on Bowrain.** A Bowrain workspace stores every project's context in
  one place, on the server. A project connects to it through the `bowrain:`
  block in its recipe and the kapi-bowrain plugin. Kapi Desktop then shows the
  server and the project's name there.

A shared location gives every machine the same context. A workspace also gives
the team one place to make decisions about it, and adds the following:

- **Roles.** Who may review, approve and change the context is set per member.
  See [Members and roles](/server/members-and-roles).
- **Review on the record.** A named reviewer approves, and the decision stays
  in the audit trail. See [Review](/server/review).
- **Connectors.** Content from content platforms, design tools and
  repositories is checked against the same context as your checkouts. See
  [Connectors](/server/connectors).
- **Server automation.** Rules run on events across the workspace, for
  content from any connector. See [Automation](/server/automation).
- **The loop on the server.** `kapi up` on a connected project runs the loop
  on the server, on the organization's keys and its shared content memory and
  terms. See [`kapi up`](/cli/commands/up).

## kapi in two roles

- **The engine underneath.** Bowrain's server runs the same format handling,
  checks and flows. Content from a content platform and content from a
  repository get the same treatment.
- **One connector into the platform.** With the bowrain plugin installed, kapi
  connects a developer's checkout to a workspace. This is the developer and CI
  route described in [the kapi connector](/server/connectors/kapi), one
  connector beside the content-platform, design and repository connectors.

## Where each one writes

**kapi writes the local files and the project configuration.** The `kapi.yaml`
recipe, with its content collections, flows, plugins, languages, coordinates,
voice binding and `bowrain:` block, is stored in the repository and versioned
with everything else. Changes from Bowrain are applied in your working tree,
for you to commit. When a person
approves an axis that a [context scan](/server/context-scan) proposed, the next
`kapi pull` edits `defaults.coordinates` in your working tree, and you review
and commit the change like any other.

**The Bowrain desktop app caches server data for local use.**
The Bowrain desktop app is a working copy of the server: a content cache, an
offline edit queue, and mirrors of the memory and terms. It reads and writes
server data only. To source content from a filesystem or a git checkout, use a
[connector](/server/connectors), which runs *server-side* on the host the
server runs on.

## At a glance

| | **kapi** | **Bowrain** |
| --- | --- | --- |
| Scope of the graph | One project | Every project in the workspace |
| Shape | A CLI + desktop app you install | A server + web, desktop and mobile clients |
| Who decides | You, in a commit | A reviewer, on the record |
| Where context is stored | A local workspace, shared by project checkouts | On the server, with a desktop cache |
| How guidance is updated | Corrections and decisions are recorded in the workspace context store | Corrections aggregate into candidate rules a reviewer promotes |
| Content sources | Local files you own | Every [connector](/server/connectors): content platforms, design tools, repositories, checkouts |
| Automation | Local recipe rules | Server-side, event-driven |
| Cost | Free, open source | Hosted plans / self-host |

## Which one to use

Use kapi to process local project files from a terminal, the desktop app, CI or
an AI assistant over [MCP](/cli/mcp).

Use Bowrain when you need shared context across projects,
[connectors](/server/connectors) for external content systems,
[collaborative editing](/server/collaboration), or reviewed and audited decisions.

See the [introduction](/introduction) for what the platform does, and
[Connectors](/server/connectors) for every route into it.

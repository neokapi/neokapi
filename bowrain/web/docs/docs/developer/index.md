---
title: Developer
sidebar_label: Overview
slug: /developer
description: Where to start when you connect your own code to Bowrain, run a server, or work on Bowrain itself.
---

# Developer

These pages are for people who connect their own code to Bowrain, run a server or
work on Bowrain itself. To use Bowrain, start at [Introduction](/introduction).

| You want to | Start at |
| --- | --- |
| Read and change content from your own code | [Server API](/developer/server) |
| Connect a repository | [Connect a repository](/connect) |
| Connect an AI agent | [Connect an agent](/connect/mcp) |
| Run your own server | [Self-hosting](/server/self-hosting) |
| Know how Bowrain is built | [System architecture](/developer/architecture) |
| Run Bowrain from its source and change it | [Local development](/developer/local-development) |

## Find a contract and its implementation {#contracts}

| Change you are making | Architecture decision | Implementation notes |
| --- | --- | --- |
| Connect a service or expose an API | [System](/developer/architecture) | [Server API](/developer/server) |
| Resolve a member's authority or meter usage | [Workspace access](/developer/architecture/workspace-access) | [Request authority, audit and accounting](/developer/workspace-access) |
| Change how a term reaches reviewers | [Context and review](/developer/architecture/context-and-review) | [Workspace views](/developer/context-storage), [plans and decks](/developer/review) |
| Apply an edit or sync a branch | [Content and streams](/developer/architecture/content-and-streams) | [Content store](/developer/content-store), [how changes are applied](/developer/changes) |
| Decide what to run next | [Server runs](/developer/architecture/convergence) | [Reconciler](/developer/convergence) |
| Execute a job or invoke a module | [Background execution](/developer/architecture/execution) | [Queues and runtimes](/developer/execution) |
| React to a change | [Events and automation](/developer/architecture/events) | [Event system](/developer/events) |
| Read from a content system | [Connectors](/developer/architecture/connectors) | [Interfaces and registration](/developer/connectors) |
| Publish a translation bundle | [Delivery](/developer/architecture/delivery) | [Publication](/developer/delivery) |
| Build a client | [Application shells](/developer/app-shells) | [Adapters and sessions](/developer/clients) |

## What is written where {#the-groups}

- **An architecture page** describes what a part of Bowrain is for, its boundaries
  and its contracts with the other parts.
- **An implementation page** has the tables, queues, routes and limits of the code
  that does it. You find it beside the text of its architecture page.
- **What any server must do** for kapi to work with it is in the
  [server protocol](https://neokapi.github.io/next/contribute/architecture/server/server-protocol)
  in the kapi docs. These pages link to it and don't repeat it.

Maintainers release Bowrain with the steps in
[`RELEASE.md`](https://github.com/neokapi/neokapi/blob/main/RELEASE.md).

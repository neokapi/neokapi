---
title: Developer
sidebar_label: Overview
slug: /developer
description: How the Developer section is organized. Self-hosting, Bowrain's architecture, its implementation detail, and how to work on it.
---

# Developer

This section is for engineers who run Bowrain or work on it. To use Bowrain,
start at [Introduction](/introduction) instead.

End-user pages say what you do and what you get. Architecture pages give
Bowrain's components, their boundaries and how they talk to each other, and
implementation pages hold the schemas, tables, queues, routes and tuning.
Neither repeats the server contracts in the kapi docs, which say what any
server must do: they link to them and describe only how Bowrain is built.

## Find a contract and its implementation {#contracts}

| Change you are making | Architecture decision | Implementation notes |
| --- | --- | --- |
| Connect a service or expose an API | [System](/developer/architecture) | [Server API](/developer/server) |
| Resolve a member's authority or meter usage | [Workspace access](/developer/architecture/workspace-access) | [Request authority, audit and accounting](/developer/workspace-access) |
| Change how a term reaches reviewers | [Context and review](/developer/architecture/context-and-review) | [Workspace views](/developer/context-storage), [plans and decks](/developer/review) |
| Apply an edit or sync a branch | [Content and streams](/developer/architecture/content-and-streams) | [Content store](/developer/content-store) |
| Decide what to run next | [The update loop](/developer/architecture/convergence) | [Reconciler](/developer/convergence) |
| Execute a job or invoke a module | [Background execution](/developer/architecture/execution) | [Queues and runtimes](/developer/execution) |
| React to a change | [Events and automation](/developer/architecture/events) | [Event system](/developer/events) |
| Read from a content system | [Connectors](/developer/architecture/connectors) | [Interfaces and registration](/developer/connectors) |
| Publish a translation bundle | [Delivery](/developer/architecture/delivery) | [Publication](/developer/delivery) |
| Build a client | [Application shells](/developer/app-shells) | [Adapters and sessions](/developer/clients) |

## The groups {#the-groups}

- **Self-hosting**: run your own Bowrain, from the
  [overview](/server/overview) to [configuration](/server/configuration).
- **Architecture**: start with [System architecture](/developer/architecture),
  then one page per subsystem. Each ends with a list of its implementation
  pages.
- **Implementation**: the detail behind each subsystem, such as the
  [Server API](/developer/server) or the [Content Store](/developer/content-store).
  Each names the architecture page it serves.
- **Working on Bowrain**: [local development](/developer/local-development)
  and the [release process](/developer/release).

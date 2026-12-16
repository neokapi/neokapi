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

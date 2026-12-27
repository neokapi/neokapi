---
sidebar_position: 7
title: How Bowrain and kapi fit together
sidebar_label: Bowrain and kapi
description: kapi works on the files on your computer. Bowrain is where a team decides and shares. See which one you need, and how a decision gets from one to the other.
keywords: [neokapi, kapi, bowrain, context, connectors, review, open source]
---

import { SwimlaneDiagram } from "@neokapi/docs-shared";

# How Bowrain and kapi fit together

**kapi** works on the files on your computer. **Bowrain** is where a team decides
together. Use either one alone, or connect them.

## Which one to use {#which-one-to-use}

| You want to | Use |
| --- | --- |
| Check and translate files on your own computer | kapi |
| Work without an account or a connection | kapi |
| Decide on words and translations with other people | Bowrain |
| Work in the browser or on a phone | Bowrain |
| Translate a repository or a website without installing anything | Bowrain, with a [connector](/server/connectors) |
| Get your team's decisions into the files you work on | Both, [connected](/connect) |

## What each product does {#what-each-product-does}

| | kapi | Bowrain |
| --- | --- | --- |
| **Is** | A command-line tool, with a desktop app of its own | A server with a web app, a desktop app and a phone app |
| **Keeps your context** | On your computer | In a workspace your team shares |
| **Needs an account** | No | Yes |
| **Open source** | Yes | Yes. Use the hosted service or [run it yourself](/server/overview) |

Both read files and check them with the same engine,
[neokapi](https://neokapi.github.io/).

## How a decision reaches the team {#from-one-machine-to-a-workspace}

A writer's article contains the text "Open the dashboard." The reviewer needs to know
which screen that is before choosing the French word.

<SwimlaneDiagram
  actors={[
    { label: "Writer", sub: "files and kapi", role: "io" },
    { label: "Bowrain", sub: "the workspace", role: "translate" },
    { label: "Reviewer", sub: "browser or phone", role: "qa" },
  ]}
  messages={[
    { from: 0, to: 1, label: "send the article" },
    { from: 1, to: 2, label: "show the word on its page" },
    { from: 2, to: 1, label: "keep dashboard", detail: "the summary screen" },
    { from: 2, to: 1, label: "keep tableau de bord", detail: "French" },
    { from: 1, to: 0, label: "pull the terms" },
    { from: 0, to: 0, label: "check the French article" },
  ]}
  caption="The reviewer decides on the word and on its French. The writer pulls both and checks the article against them."
/>

## What goes where {#where-each-one-writes}

| | Where it is kept |
| --- | --- |
| `kapi.yaml` and your content files | In git. Review what a pull changes in them, as you do with other changes |
| Terms, rules and decisions | On your computer, shared by the checkouts of the project. In a connected project, also in Bowrain, for everybody |
| Caches and sync state | On your computer, one set for each checkout, outside the repository |

## Related {#related}

- [Connect a repository](/connect): the steps, with kapi
- [Review a term in each language](/server/terminology#review-a-term)
- [Install the apps](/installation)

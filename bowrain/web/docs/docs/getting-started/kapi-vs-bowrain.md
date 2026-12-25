---
sidebar_position: 7
title: How Bowrain and kapi fit together
sidebar_label: Bowrain and kapi
description: Choose where to work on files, where reviewers decide on terms, and how a connected checkout receives their decisions.
keywords: [neokapi, kapi, bowrain, context, connectors, review, open source]
---

import { SwimlaneDiagram } from "@neokapi/docs-shared";

# How Bowrain and kapi fit together

You can check a help article on your machine with kapi. If a colleague
decides how to translate a term in Bowrain, you can bring that decision
back to the same checkout and check the article again.

## What each product does {#what-each-product-does}

[neokapi](https://neokapi.github.io/) is the Go framework. It reads files,
matches terms and checks content. Both kapi and Bowrain use it.

**kapi** is the command-line client for working with local files. You can
also work on the same projects in kapi-desktop. You can use both without
an account. Each project has its own context in a workspace on your machine.

**Bowrain** runs the engine on a server. Workspace members can share terms
across projects, decide who may review them and see who made a decision.
You can use the hosted service or [run the open-source server
yourself](/server/self-hosting). The web and mobile apps connect to that
server. Bowrain Desktop opens the web app in a native window.

## From one machine to a workspace {#from-one-machine-to-a-workspace}

Suppose a help article says “Open the dashboard.” A reviewer needs to know
which screen *dashboard* means before choosing the French wording.

<SwimlaneDiagram
  actors={[
    { label: "Writer", sub: "checkout", role: "io" },
    { label: "Bowrain", sub: "workspace", role: "translate" },
    { label: "Reviewer", sub: "project", role: "qa" },
  ]}
  messages={[
    { from: 0, to: 1, label: "send the article" },
    { from: 1, to: 2, label: "show the term in context" },
    { from: 2, to: 1, label: "keep dashboard", detail: "the summary screen" },
    { from: 2, to: 1, label: "keep tableau de bord", detail: "French" },
    { from: 1, to: 0, label: "pull the reviewed terms" },
    { from: 0, to: 0, label: "check the French article" },
  ]}
  caption="The reviewer decides the source meaning and French wording separately. The writer pulls the terms into the connected project."
/>

[Review a term in each language](/server/terminology#review-a-term) shows
what to do if a translation is missing or a name must stay unchanged.

## Connecting a checkout {#kapi-in-two-roles}

[Connect the checkout](/connect) to work with files in
your repository. The `kapi-bowrain` plugin connects the project and transfers
content. A writer can push new source and pull reviewed results. When the
files live in a content system, a [server-side connector](/server/connectors)
can bring them in directly.

## Where each one writes {#where-each-one-writes}

Commit `kapi.yaml` and the content files you want to share through git.
Review changes that a pull makes to those files. For example, approving
a new axis in a [context scan](/server/context-scan) can produce a change
to `kapi.yaml` on the next pull.

The project's terms and decisions live in its context store. Two checkouts
using the same project identity and local workspace share that context.
Each checkout has its own cache and sync state outside the repository.
Connecting the project lets people on other machines share decisions
through the server.

## At a glance {#at-a-glance}

| Task | Where to do it |
| --- | --- |
| Check a draft while working offline | kapi or kapi-desktop, with the context available on your machine |
| Review a suggested translation of a term | **Suggestions**, under [**Review**](/server/review) in Bowrain, in the browser or on your phone |
| Inspect a concept's history or extend it to other projects | **Terms**, under **Context**, in Bowrain |
| Control who may change terminology | [Members and roles](/server/members-and-roles) in Bowrain |
| Deliver changes to a content system | The project's [connector](/server/connectors) |

## Which one to use {#which-one-to-use}

Start with the files you need to change. Use kapi for a local project.
Choose Bowrain when people need to share decisions, review content together
or automate delivery. Use both when your team reviews changes in Bowrain
and you need the results in a working tree.

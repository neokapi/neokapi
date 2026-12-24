---
id: shared-project-screens
sidebar_position: 9
title: "Shared project screens"
description: "How a desktop checkout, a connected preview and a web client can show the same project and offer different actions."
keywords: [project screens, ProjectScreensPort, Overview, Reader, Decide, architecture decision]
---

import { SwimlaneDiagram } from "@neokapi/docs-shared";

# Shared project screens

## Summary {#summary}

A reviewer opens a file and sees a finding about a product name. On a
checkout the reviewer can apply a fix. On a server the same action can
submit a proposal. In a read-only preview the reviewer can inspect the
finding. All three use the same Reader.

The shared screens define what people see and which actions they can
request. The application that embeds a screen supplies the data, connects
actions to its backend and decides where a link opens.

## Context {#context}

A file needs the same verdict wherever a person reads it. A check that
did not run must remain distinguishable from one that passed. A proposed
change must remain distinguishable from an edit to the file. The screens
need these distinctions even when a client cannot run a check or write
a file itself.

## Decision {#decision}

### Share the answers {#answers}

| Screen | Question | What a client receives |
| --- | --- | --- |
| Overview | What needs attention in this project? | Counts, files, suggestions and next steps |
| Reader | Why did this file get this verdict? | Ordered blocks, findings, applicable rules and refused fixes |
| Decide | What should become a rule, and which change to a voice should take effect? | Questions, the places each answer would affect, evidence and the available answers |
| Kept rules | Which decisions are in force? | Rules and the actors who kept them |

The Go types in `host/screens/screentypes` describe the answers. The
views in `@neokapi/project-screens` consume corresponding TypeScript
types. These are read models for particular tasks. A client that wants
to reconstruct a document still needs its [content model](../foundations/content-model.md)
and format writer.

The result of an answer on Decide counts what it recorded. On a host that
holds changes for review, it also names the members whose change to the
rule still waits. The answer is then a suggestion, and the screen keeps the
question open and says so.

### Separate rendering from access {#access}

A host that loads its own data passes it to a view together with the
actions it can carry out. For example, the desktop's local Reader passes
the current file and a callback for a fix.

A host can also implement `ProjectScreensPort`. The screen then reads the
data and passes it to the view. A port supplies the Overview, Reader
and Decide reads. It also reads a [passage](passages.md), so that a screen
can show an item in its document. The kept rules read and the actions are
optional. A host can offer a read-only preview by supplying only reads.

A Decide answer carries addresses and no text around them: the first blocks
a check would report for each option, beside the number of all of them, and
the place the suggestion was seen in. The screen reads the passage of one
address at a time. A place that cannot be given has a reason instead: the
project has no such file, the file no longer says it, or the file says it
more than once.

A question stands for every time its author suggested the same thing, and says
how often and when last. A question about a voice carries every field the change
would alter, before and after, the `revision` an answer that accepts it states,
and why the change cannot be accepted when that is so. [What a person is asked](../context/context-operations.md#what-a-person-is-asked)
says which suggestions become questions.

<SwimlaneDiagram
  actors={[
    { label: "Reader", sub: "shared screen", role: "io" },
    { label: "Host", sub: "project port", role: "tool" },
    { label: "Server", sub: "project stream", role: "translate" },
  ]}
  messages={[
    { from: 0, to: 1, label: "Open a file", detail: "Project-relative path" },
    { from: 1, to: 2, label: "Read an item", detail: "Item name in this stream" },
    { from: 2, to: 1, label: "File and findings" },
    { from: 1, to: 0, label: "Show the file" },
    { from: 0, to: 1, label: "Request a fix", detail: "Only when offered" },
    { from: 1, to: 2, label: "File a proposal" },
    { from: 2, to: 1, label: "Proposal or refusal" },
    { from: 1, to: 0, label: "Show the outcome" },
  ]}
  caption="A web host can offer a fix as a proposal. The Reader keeps showing the file that was read until the change takes effect."
/>

### Keep the host responsible for actions {#actions}

- The host chooses the project, stream and credentials. It must check
  permissions at the point where it performs an operation. Hiding a
  control only describes what the client offers.
- A fix returns the file after an edit or a record of proposals filed.
  Both can include refused fixes. A failed request is an error. The view
  must not report a successful edit in any of these other cases.
- `ScreenTarget` names a destination such as the Reader at a particular
  block. A block is named by its id or by the key an address gives it. `ScreenNavigation` maps that destination to a route or tab.
  A host with limited navigation declares which targets it can open.
- When the host changes the project behind a screen, a late answer for
  the previous project must not replace the new project's data.

## Consequences {#consequences}

A new host can start with just the reads it needs for a preview. A new
screen field needs agreement between the Go producer and the TypeScript
consumer. Their tests read the same example replies. A change in the
presentation alone can stay in the view.

See [the desktop](kapi-desktop.md), [the review model](context-centric-review.md)
and [the server read routes](../../implementation/server/server-wire.md#read-views).

## Implementation notes {#implementation-notes}

- [Project screen bindings](../../implementation/surfaces/project-screen-bindings.md) traces a local read, a connected preview and a server-backed action.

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
checkout the reviewer can apply a fix. On a server the same fix is written, or
proposed to somebody who may write it. In a read-only preview the reviewer can
inspect the finding. The finding and the rules behind it are the same in all
three.

The shared screens define what people see and which actions they can
request. The application that embeds a screen supplies the data, connects
actions to its backend and determines where a link opens.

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
| Overview | What is in this project? | Counts, files, suggestions and next steps, for a preview |
| Home | What needs me? | The count of each kind of entry in Review, and where AI drafting is paused, with the reason |
| Reader | Why did this file get this verdict? | Ordered blocks, findings with their fixes, applicable rules and rejected fixes |
| Decide | What should become a rule, and which change to a voice should take effect? | Questions, the places each answer would affect, evidence and the available answers |
| Kept rules | Which decisions are in force? | Rules and the actors who kept them |
| Review | What waits for my decision? | One list of entries of every kind, each an address and one line, with the count per kind and language |

The Go types in `host/screens/screentypes` describe the data of each screen. The
views in `@neokapi/project-screens` consume corresponding TypeScript
types. These are read models for particular tasks. A client that reconstructs a
document still needs its [content model](../foundations/content-model.md)
and format writer.

Review shows one list for every kind of decision, and beside it the entry that
is open. An entry refers to its item and contains no copy of it, so the host reads
the item when it opens and draws the pane where a person decides it. The
question of Decide is one of those panes. The screen shares the filters, the
order of the buttons and the keys, so each kind is decided in the same place.

The result of an answer on Decide counts what it recorded. On a host where
changes wait for review, it also lists the members whose change to the rule
still waits. The answer is then a suggestion, and the screen keeps the question
open and shows this.

A question about an English word can contain other forms of that word, with
what to write for each and the effect of keeping the rule with all of them
([terms](../context/terms.md)). The screen shows each form, and a person can take
one out. The answer contains the forms that were shown and left in, and a host
records no other form. An answer with no forms keeps the word alone.

### Separate rendering from access {#access}

A host that loads its own data passes it to a view together with the
actions it can perform. For example, the desktop passes the files of a
project and a callback that opens one of them.

Home counts the entries that Review lists, from the same response, so its
numbers add up to the number beside Review.

A host that still reads a project for the first time marks both responses as
`looking`. A client then shows that the project is being read, and does not
show an empty list as the answer.

A first step of the Overview is done when somebody did it, or when the project
shows that it was done before. The host computes this for each step
(`screens.OverviewSteps`), so every client marks the same steps. A list with
nothing in it is not a done step.

A host can also implement `ProjectScreensPort`. The screen then reads the
data and passes it to the view. A port supplies the reads of Decide and of a
document's findings and rules. `OverviewPort` adds the read of the Overview,
for a host that shows it. A port also reads a
[passage](passages.md), so that a screen can show an item in its document. The
kept rules read and the actions are optional. A host can offer a read-only
preview by supplying only reads.

Every host opens a document in the same view. The view draws the document as a
passage, with each fix at the text it changes, where the host has fixes. The
data from the read of its findings and rules is beside it: the findings of
the whole document, and the rules at its place for text in the language on the
page.

A response for Decide contains addresses and no text around them: the first
blocks a check would report for each option, beside the number of all of them,
and the place the suggestion was seen in. The screen reads the passage of one
address at a time. A place that cannot be given has a reason instead: the
project has no such file, the file no longer has the text, or the file has it
more than once.

Counting those blocks reads every text of the project. A host for which that
takes a while returns the questions first, marked as uncounted, and the counts
apart. The screen shows such a question at once, at the place the suggestion was
seen in, and shows that it is counting, or that the number is unknown when the
count failed. That place comes first among the blocks counted, so the text a
person is reading stays where it is. A question can be answered without its
count, with one exception: the count is what selects a side of a disagreement,
so until it is there the person picks one.

A question covers every time its author suggested the same thing, and shows
how often and when last. A question about a voice contains every field the change
would alter, before and after, the `revision` an answer that accepts it states,
and why the change cannot be accepted when that is so. [What a person is asked](../context/context-operations.md#what-a-person-is-asked)
lists which suggestions become questions.

<SwimlaneDiagram
  actors={[
    { label: "Document", sub: "shared view", role: "io" },
    { label: "Host", sub: "project port", role: "tool" },
    { label: "Server", sub: "project stream", role: "translate" },
  ]}
  messages={[
    { from: 0, to: 1, label: "Open a file", detail: "Project-relative path" },
    { from: 1, to: 2, label: "Read an item", detail: "Item name in this stream" },
    { from: 2, to: 1, label: "File and findings" },
    { from: 1, to: 0, label: "Show the file" },
    { from: 0, to: 1, label: "Request a fix", detail: "Only when offered" },
    { from: 1, to: 2, label: "Write it, or propose it" },
    { from: 2, to: 1, label: "Written, proposed or rejected" },
    { from: 1, to: 0, label: "Show the outcome at the text" },
  ]}
  caption="A web host writes a fix for a member who may edit the text, and proposes it for one who may review. A proposed fix leaves the text as it is until somebody approves it. On the desktop the person at the keyboard writes it."
/>

### Keep the host responsible for actions {#actions}

- The host provides the project, stream and credentials. It must check
  permissions at the point where it performs an operation. Hiding a control only
  changes what the client shows.
- A fix has one of three outcomes: it is written, it is proposed, or it is
  rejected with a reason. Several fixes sent together can be written or proposed
  in part. A failed request counts as rejected. The view must not report a
  written fix in any of the other cases.
- `ScreenTarget` is a destination, such as a document at a particular block. A
  block is identified by its id or by its key in an address. `ScreenNavigation`
  maps that destination to a route or tab. A host with limited navigation
  declares which targets it can open.
- When the host changes the project behind a screen, a late response for the
  previous project must not replace the new project's data.

## Consequences {#consequences}

A new host can start with just the reads it needs for a preview. A new
screen field needs agreement between the Go producer and the TypeScript
consumer. Their tests read the same example replies. A change in the
presentation alone can stay in the view.

See [the desktop](kapi-desktop.md), [the review model](context-centric-review.md)
and [the server read routes](../../implementation/server/server-wire.md#read-views).

## Implementation notes {#implementation-notes}

- [Project screen bindings](../../implementation/surfaces/project-screen-bindings.md) traces a local read, a connected preview and a server-backed action.

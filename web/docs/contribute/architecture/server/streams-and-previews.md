---
id: streams-and-previews
sidebar_position: 3
title: "Streams and previews"
description: "Architecture decision: a server stores a project's content per stream. Main is the default stream. Every other stream has a parent and a branch point. A preview push writes a preview stream that stores a proposed change on top of main. The server drafts nothing with AI in a preview stream unless a member turns drafting on, and removes the stream when its pull request or merge request ends."
keywords: [stream, main, branch point, base cursor, release tag, preview stream, preview push, pull request, merge request, drafting, forge, server protocol, architecture decision, neokapi]
---

import { StreamDiagram } from "@neokapi/docs-shared";

# Streams and previews

## Summary {#summary}

A server stores a project's content per **stream**. `main` is the stream for
a team's finished work. Every other stream has a **parent** and a **branch
point** on that parent. A checkout selects its stream from a flag, the
environment, `kapi.yaml` or its git branch.

A **preview push** writes a **preview stream**. A preview stream is a layer on top of
main and stores only the items a proposed change alters. A read of a preview
stream returns its own items on top of main's, minus the items the change
removes. In a preview stream, the server recycles from content memory and runs
checks. It drafts nothing with AI until a member turns drafting on. The server
removes a preview stream when its pull request or merge request ends.

## Context {#context}

Content changes on branches before it reaches main. Before a branch merges, a
team needs to see its effect on every language: the new strings, the strings
that recycle, and the checks that fail. The team should not pay for AI drafts
of strings that may never merge. A branch's unfinished source must also stay
out of main's translations.

A stream gives a branch its own content on the server. A preview stream is the
smallest kind of stream. Its cost is proportional to the change, and it returns
main's content for everything the change does not touch.

## Decision {#decision}

### Stream selection {#choosing-a-stream}

A checkout resolves its stream once per command, in this order:

1. the `--stream` flag;
2. the `KAPI_STREAM` environment variable;
3. the `stream:` field of the project manifest's server block, unless it is `$auto` or empty;
4. the CI environment or the git branch of the checkout;
5. `main`.

A branch named `master` maps to `main`, and ref prefixes are trimmed. If the
order reaches git and HEAD is detached, kapi rejects the command. A bisect, a
tag checkout or a single-commit CI fetch has no branch. Treating it as `main`
would send the work of an arbitrary commit to the team's stream.

Every route that reads or writes content includes the stream as a path segment,
so one client can send requests for several streams.

### Parent and branch point {#parent-and-branch-point}

A project has its main stream from the moment it is created. Every stream except
main records its **parent** and its **base cursor**. The
base cursor is the parent's content position when the stream was created. The
server keeps both for as long as the stream exists.

A stream created with `kapi stream create` starts as a copy of its parent's
content, translations and approvals. It can be compared with its parent,
merged into it and archived. A comparison reads what the two contain now: each text
and each translation that differs, or that only one of them has, with its place in
the document. An archived stream keeps its history. The stream
also takes its parent's [content-model epoch](../foundations/identity.md#two-producers-two-vintages), and a
merge raises the parent's to that of the stream. Each stream
has its own freshness ref and pull cursor
([Freshness and the composite ref](../context/freshness.md#streams)).

The copy is complete: the texts keep their order, each decision keeps every part
of its record, and the server has the writer of each translation that the stream
took over. A merge is possible only while the parent has not changed
since the stream was created. It replaces the parent's content, translations
and decisions with those of the stream. The parent keeps its history of edits,
its proposals and its open conflicts. The stream's own join them. A proposal to
approve a source text lapses if the merge replaced that text. A text has one
open conflict at a time: where the parent has one, it stays, and the next push
of the other wording to the parent opens a conflict again.

The limits and the rules by place in `kapi.yaml` come from main and apply to
every stream, preview streams included. A stream has the collections that main
declares. If a push to a stream declares a collection differently, the change
applies to that stream only. A merge brings the collections that the parent does
not have. The others stay as main declares them until a push to main sends the
new `kapi.yaml`.

A deleted stream leaves nothing for a later stream of the same name.

A **release tag** marks a stream's state at one moment. The server stores a
copy of the stream's translations with the tag, and `kapi pull --at <tag>` reads
that copy ([Push, pull and the sync tree](push-and-pull.md#the-pull)). If a
server created a tag without the copy, no pull can read the tag, and kapi
reports the problem.

### Preview streams {#preview-streams}

<StreamDiagram
  title="read of preview stream pr/142"
  ariaLabel="How a read of a preview stream is assembled"
  items={[
    { kind: "preview items", detail: "items the change wrote", role: "block" },
    { kind: "removed paths", detail: "main's items the change deletes", role: "meta", note: "hidden from the read" },
    { kind: "main", detail: "every other item, live", role: "layer" },
  ]}
  caption="A preview stream stores only the items its change alters. All other items are read from main's current state."
/>

The first **preview push** to a preview stream creates it (`kapi push
--preview`). The server records its stream kind as `overlay`. A preview push
contains content only. It contains no declared context, governance, decisions,
edition writes, terms or context operations. It specifies the preview stream,
an **origin**, and the **head** commit its content was built from.

| Origin kind | Reference | Stream name kapi gives it |
| --- | --- | --- |
| `preview` | none | the name a person passes with `--stream` |
| `github_pull_request` | `owner/repo#<number>` | `pr/<number>` |
| `gitlab_merge_request` | `group/project!<iid>` | `mr/<iid>` |

In a CI job for a pull request or a merge request, kapi reads the origin and
the head from the job's environment. The server records the origin when it
creates the preview stream and never changes it.

The server rejects the following before any upload. Each rejection has a
stable code in its `code` field, beside the sentence in `error`:

- a preview push to main, or to a stream that is not a preview stream
  (`preview_target`);
- an ordinary push to a preview stream (`overlay_needs_preview`);
- a preview push whose origin is invalid or differs from the stream's
  (`preview_target`);
- a preview push that contains anything other than content
  (`preview_content_only`).

A preview stream stores only the items that differ from main. A preview push
compares against the **preview tree**. The preview tree is main's tree with the
stream's items on top. For a stream that no preview push has created yet, it is
main's tree alone. The server does not store an item that equals main's. When
the stream receives an item for the first time, the item starts as main's copy.
The blocks the change does not touch therefore keep main's translations. The
server records main's items that the preview no longer declares in the
stream's **removal list**. A read of the preview stream returns its own items
on top of main's current items, minus the removal list.

### Drafting in a preview stream {#drafting-in-a-preview-stream}

The server processes a preview stream like any other stream, except that it
drafts nothing with AI by default. Content memory recycles matching
translations, and the checks run. Work that needs a draft is put on hold with the
reason `drafting_off`
([The update loop on the server](server-convergence.md#stream-state)). Work
on hold for this reason uses no attempts and never becomes work for a person.

A member with permission to manage the project's streams can turn drafting on
for a preview stream. The server then starts a run. A tool token cannot turn
drafting on. For a pull request from a fork, drafting runs only while the
stream's head is the head a member approved. A new head from the fork suspends
drafting.

### End of a preview stream {#when-a-preview-stream-ends}

The server never merges a preview stream, and it rejects a request to do so. The
stream contains only the items its change alters. When its pull request merges, the
push of the merged source to main marks the work on main. The server copies the
decisions reviewers made in the preview stream to main. When the pull request
closes, merged or not, the server removes the preview stream. The server also
removes a preview stream that receives no preview push for a period the server
configures.

### Forge integration {#forge-integration}

The contract between kapi and a server covers only the preview push: the
origin, the head and the rejections above. Any communication between a server
and a forge is outside the contract. For example, a server can post a check on
the pull request's head that reports each language of the preview stream. It
can also treat a label as a member's request to turn drafting on. kapi does not
send or read any of this.

### Unified stream kind {#one-kind-of-stream}

Streams created by `kapi stream create` and preview streams are two separate
kinds. Differences between streams are meant to be properties set when a stream
is created, and not separate kinds. Every stream keeps its base cursor, and all
reads of a parent go through one resolver. So the contract also leaves room for
a long-lived maintenance line, in which reads of the parent return its state at
the branch point while main changes.

:::note[Not built yet]
The two kinds become one. A push to a new stream other than main then creates a
stream that stores a delta over a live parent, with drafting off unless turned
on. Full-copy streams and `kapi stream merge` are retired
([#4487](https://github.com/neokapi/neokapi/issues/4487), stage 8).
:::

## Consequences {#consequences}

- A pull request shows its effect on every language for the cost of content
  memory and checks. AI spending starts when a member requests it or when the
  change reaches main.
- A preview stream stays small. Its storage and its reads scale with the
  change, and main's later changes are visible through it.
- A checkout cannot send a branch's work to main by accident. A detached HEAD
  resolves to no stream, and a preview stream rejects an ordinary push.
- A server can integrate with any forge. kapi depends only on the origin kinds
  and their reference forms.

## Related {#related}

- [Push, pull and the sync tree](push-and-pull.md)
- [The update loop on the server](server-convergence.md)
- [Freshness and the composite ref](../context/freshness.md)

## Implementation notes {#implementation-notes}

- [The server protocol wire](../../implementation/server/server-wire.md#streams): the stream and tag routes, and how long an idle preview stream lives.

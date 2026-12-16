---
id: streams-and-previews
sidebar_position: 3
title: "Streams and previews"
description: "Architecture decision: a server holds a project's content per stream. Main is the default; a stream has a parent and a branch point; a preview push writes a preview stream that holds a proposed change over main, drafts nothing with AI unless a member turns drafting on, and ends with the pull request or merge request it came from."
keywords: [stream, main, branch point, base cursor, release tag, preview stream, preview push, pull request, merge request, drafting, forge, server venue, architecture decision, neokapi]
---

import { StreamDiagram } from "@neokapi/docs-shared";

# Streams and previews

## Summary {#summary}

A server holds a project's content per **stream**. `main` is the stream a
team's finished work lives on. Every other stream has a **parent** and a
**branch point** on it. A checkout picks its stream from a flag, the
environment, the recipe or its git branch.

A **preview push** writes a **preview stream**: a stream over main that holds
what a proposed change alters, and nothing else. A read of a preview stream is
its own items over main's, minus the items the change removes. The server recycles from
content memory and checks in a preview stream, and drafts nothing with AI until
a member turns drafting on. A preview stream ends when the pull request or merge
request it came from ends.

## Context {#context}

Content changes on branches before it reaches main. A team wants to see what a
branch does to every language before it merges: which strings are new, which
recycle, which checks fail. It does not want to pay for AI drafts of strings
that may never merge, or to let a branch's half-finished source leak into
main's translations.

A stream gives a branch its own content on the server. A preview stream is the
smallest such stream: it costs what the change costs, and reads as main
wherever the change is silent.

## Decision {#decision}

### Choosing a stream {#choosing-a-stream}

A checkout resolves its stream once per command, in this order:

1. the `--stream` flag;
2. the `KAPI_STREAM` environment variable;
3. the recipe's venue `stream:` field, unless it is `$auto` or empty;
4. the CI environment or the git branch of the checkout;
5. `main`.

A branch named `master` maps to `main`, and ref prefixes are trimmed. A detached HEAD
is refused when the chain reaches git: a bisect, a tag checkout or a
single-commit CI fetch names no branch, and reading that as `main` would send
the work of an arbitrary commit to the team's stream.

Every route that reads or writes content names the stream as a path segment,
so one client can serve requests for several streams.

### Streams have a parent and a branch point {#parent-and-branch-point}

Every stream except main names its **parent** and the parent's content
position when it was made, its **base cursor**. A server that holds a stream
keeps both for as long as the stream exists.

A stream made with `kapi stream create` starts as a copy of its parent's
content, translations and approvals. It can be compared with its parent,
merged into it and archived; an archived stream keeps its history. The freshness
ref and the pull cursor are per stream
([Freshness and the composite ref](../context/freshness.md#streams)).

A **release tag** names a stream's state at one moment. The server keeps a copy
of the stream's translations with the tag, and `kapi pull --at <tag>` reads that
copy ([Push, pull and the sync tree](push-and-pull.md#the-pull)). A server that made a tag without
the copy has made a tag no pull can read, and kapi reports it.

### Preview streams hold a proposed change {#preview-streams}

<StreamDiagram
  title="read of preview stream pr/142"
  ariaLabel="How a read of a preview stream is assembled"
  items={[
    { kind: "preview items", detail: "what the change wrote", role: "block" },
    { kind: "removed paths", detail: "main's items the change deletes", role: "meta", note: "hidden from the read" },
    { kind: "main", detail: "every other item, live", role: "layer" },
  ]}
  caption="A preview stream holds only what its change alters. Everything else reads from main as main stands now."
/>

A preview stream is made by the first **preview push** to it (`kapi push
--preview`). The server records its stream kind as `overlay`.
A preview push carries content only: no declared context, governance, decisions,
edition writes, terms or context operations. It names the preview stream, an
**origin**, and the **head** commit its content was built from.

| Origin kind | Reference | Stream name kapi gives it |
| --- | --- | --- |
| `preview` | none | the name a person passes with `--stream` |
| `github_pull_request` | `owner/repo#<number>` | `pr/<number>` |
| `gitlab_merge_request` | `group/project!<iid>` | `mr/<iid>` |

In a CI job for a pull request or a merge request, kapi finds the origin and
the head from the job's environment. The server records the origin when the
preview stream is made and never changes it.

The server refuses, before any upload:

- a preview push to main, or to a stream that is not a preview stream;
- an ordinary push to a preview stream;
- a preview push whose origin is invalid or differs from the stream's;
- a preview push that carries anything but content.

A preview stream holds only the items that differ from main. A preview push
diffs against the **preview tree**: main's tree with the stream's items over it,
and main's tree alone for a stream no preview has made yet. An item equal to
main is not stored in the stream; an item the stream takes for the first time
starts as main's copy, so the blocks the change leaves alone keep main's
translations. Main's items the preview no longer declares are kept as the
stream's **removal list**. A read of the preview stream is its own items over main's items as main stands now, minus the
removal list.

### Drafting in a preview stream {#drafting-in-a-preview-stream}

The server works a preview stream like any stream, with one difference: it drafts
nothing with AI by default. Content memory recycles what it holds and the
checks run. Work only a draft could answer is held with the reason
`drafting_off` ([Convergence on the server](server-convergence.md#stream-state)). Held work of
that kind costs no attempt and never becomes work for a person.

A member who may manage the project's streams turns drafting on for a preview stream,
and the server then starts a run. A tool token cannot. For a pull request from
a fork, drafting runs only while the stream's head is the head a member
approved; a new head from the fork suspends it.

### When a preview stream ends {#when-a-preview-stream-ends}

Nothing in a preview stream is merged. When its pull request merges, the push of the
merged source to main marks main's work, and the decisions reviewers made in the
preview stream are carried onto main. When the pull request closes, merged or
not, the preview stream is removed. A preview stream that receives no preview push for a period the
server sets is removed too.

### Forge integration {#forge-integration}

The contract between kapi and a server ends at the preview push: the origin,
the head and the refusals above. What a server tells a forge is its own. A
server may, for example, post a check on the pull request's head that reports
each language of the preview stream, and accept a label as the member's request to
turn drafting on. kapi neither sends nor reads any of it.

### One kind of stream {#one-kind-of-stream}

Streams made by `kapi stream create` and preview streams are two kinds today. A
decision records that they become one: a push to a new stream other than main
makes a stream that holds a delta over a live parent, with drafting off unless
turned on, and full-copy streams and `kapi stream merge` retire (#4487, stage 8).

A long-lived maintenance line, whose parent reads as it stood at the branch
point while main moves on, is not built. The contract keeps it possible: every
stream keeps its base cursor, reads of a parent go through one resolver, and
what differs between streams is a property set when the stream is made rather
than a kind.

## Consequences {#consequences}

- A pull request shows its effect on every language for the cost of content
  memory and checks. AI spend starts when a member asks for it or when the
  change reaches main.
- A preview stream stays small: its storage and its reads scale with the change, and
  main's later changes show through it.
- A checkout cannot send a branch's work to main by accident: a detached HEAD
  names no stream, and a preview stream refuses an ordinary push.
- A server is free to integrate with any forge; kapi depends only on the origin
  kinds and their reference forms.

## Related {#related}

- [Push, pull and the sync tree](push-and-pull.md)
- [Convergence on the server](server-convergence.md)
- [Freshness and the composite ref](../context/freshness.md)

## Implementation notes {#implementation-notes}

- [The server venue wire](../../implementation/server/server-wire.md#streams): the stream and tag routes, and how long an idle preview stream lives.

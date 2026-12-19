---
sidebar_position: 3
title: Overview, Reader and Rules
sidebar_label: Overview, Reader and Rules
description: A project opens on its Overview. The Reader shows one file with its findings, and Rules shows the team queue and who kept each rule.
---

import { SwimlaneDiagram, ThemedImage } from "@neokapi/docs-shared";

# Overview, Reader and Rules

A project opens on its **Overview**. The project's sidebar lists **Overview** first, then
**Languages**, **Rules** and the other sections. Bowrain Desktop shows the same
screens, read from the server, so your team works from one record of what
assistants suggested and what people decided.

## Keeping a checkout's context on Bowrain {#keeping-a-checkouts-context-on-bowrain}

The Overview and Rules read the project's context: the suggestions assistants
recorded and the decisions people made about them. When that context is stored
on the server, every checkout of the project reads the same decisions. A workspace
connection uses the `server` backend by default when the recipe omits
`context`. You can also name it explicitly.

```yaml
context:
  backend: server
server:
  url: https://app.bowrain.cloud/my-team/abc123
```

<SwimlaneDiagram
  actors={[
    { label: "Your checkout", sub: "recipe and local context", role: "io" },
    { label: "Bowrain", sub: "the project's context", role: "qa" },
    { label: "A teammate", sub: "browser or desktop", role: "annotate" },
  ]}
  messages={[
    { from: 0, to: 1, label: "send what this machine recorded", detail: "kapi push or kapi up" },
    { from: 2, to: 1, label: "decide in Rules", detail: "Keep · Not a rule · Later" },
    { from: 1, to: 0, label: "read what the team decided", detail: "the next kapi pull or kapi up" },
  ]}
  caption="Every checkout of the project sends its suggestions to Bowrain and reads back the decisions people made in Rules."
/>

To connect a checkout:

1. `kapi share --via server <server-url>` connects the project, moves its
   context to Bowrain from wherever it was kept, and syncs. `kapi share` then
   reports the place as *Managed on Bowrain*.
2. `kapi pull` reads what the team decided, `kapi push` sends what this machine
   recorded, and `kapi up` does both. `kapi context sync` exchanges the context
   without the content.

The fields and the sign-in rules are in
[The project model](/cli/project-model#sharing-the-projects-context-on-bowrain).

## Overview {#overview}

<ThemedImage
  alt="A project on its Overview, with counts, open suggestions and the file list"
  sources={{
    light: "/img/web-app/light/project-overview.png",
    dark: "/img/web-app/dark/project-overview.png",
  }}
/>

| Part | What it shows |
| --- | --- |
| Counts | Files, blocks, rules and findings. **Rules** opens the kept rules; **findings** reads *Not checked yet* until a check has run. |
| **Decide** | The number of suggestions waiting for a person. Opens Rules. |
| **Run on everything** | Checks every file on the server as one job, and the counts update when it finishes. Needs the `review` permission. |
| **Suggestions** | One row per suggestion nobody has decided: its kind, the rule, a quote from your files, and how many blocks and files it was seen in. **Decide** on a row opens Rules at that question. |
| **Files** | One row per file with its findings. A row opens the file in the Reader. |

## Reader {#reader}

The Reader shows one file: its blocks, each finding under the block it is in,
and in the margin the rules that hold at that file.

- **Fix** on a finding files a source proposal. The file stays as it is until
  someone approves the proposal.
- **Fix N in this file** files one proposal per block with a fixable finding.
  It shows only while no fix on the page has been filed.
- **Proposed** replaces **Fix** once it is filed, with the proposal's id as
  its title; it opens **Source change proposals**.
- **Approve & re-draft** in that list applies the change and keeps every
  inline code. Approving needs the `edit_source` permission; filing needs
  `review`.
- **Edit by hand** marks a finding that no automatic fix resolves.
- **Overview** returns to the Overview.

## Rules {#rules}

Rules shows the team queue above **Kept by**.

<ThemedImage
  alt="Rules with the team queue above the Kept by list"
  sources={{
    light: "/img/web-app/light/project-rules.png",
    dark: "/img/web-app/dark/project-rules.png",
  }}
/>

| Part | What it shows |
| --- | --- |
| The queue | One row per suggestion waiting for a decision, beside the question about the selected one. |
| **Assigned to** | The member a question is assigned to, or a dash. The picker in the question lists the workspace's members and **Nobody**. |
| **Assigned to me** | A filter on the queue: the questions assigned to you. |
| **Keep**, **Not a rule**, **Later** | The answers. **Keep** and **Not a rule** record the decision as you, in the project's context. **Later** records nothing and keeps the assignee. |
| **Kept by** | One row per active rule: its kind, the rule, who kept it, the day and where it applies, newest first. |

Answering a question needs the permission for its kind: `manage_terms` for
a name or a word, `manage_voice` for a note, and `manage_memory` for a
memory pair. Without one of them, Rules shows the queue with no answers.

The workspace's [review inbox](/server/review) counts **Rules waiting** per
project, with how many are assigned to you. A project's row opens Rules,
filtered to **Assigned to me** when you hold assignments there.

## Related {#related}

- [The project model](/cli/project-model): the recipe and the `context:` block
- [Members and roles](/server/members-and-roles): the permissions named above
- [Review](/server/review): the session and the inbox

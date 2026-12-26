---
title: Pull request previews
sidebar_label: Pull request previews
description: See what a pull request means for a project's content before it merges. Bowrain reports the impact as a check, can preview the change in a stream of its own, drafts it only when you ask, and carries review onto main at merge.
keywords: [pull request, preview, stream, github, check, bowrain:draft, drafting, merge, kapi push --preview]
---

# Pull request previews

A pull request that changes content changes the work owed in every target
language. Bowrain shows that work on the pull request itself, so a reviewer
sees it before the change merges rather than after.

Two reports appear on a pull request:

- **The impact report**, the `Bowrain` check. It counts the blocks the pull
  request adds, changes and removes, and per target language how many need
  translating and how many content memory already covers. It lists the new and
  changed texts, each with its link. It needs nothing but the GitHub App.
- **The preview**, the `Bowrain preview` check. Your CI pushes the pull
  request's content into a stream of its own, and Bowrain translates what
  content memory holds and checks the result there, without touching main.

Neither check ever fails. Pending translations never block a pull request.

## Before you start {#before-you-start}

The repository must be connected through the
[Bowrain GitHub App](/connect/github-app), with its installation in your
workspace, and bound to the project. The reports cover pull requests into the
branch the connection tracks.

## The impact report {#the-impact-report}

When a pull request into the tracked branch opens or receives a push, Bowrain
reads the files it changes at the head commit and compares their blocks with
what the project's stream holds. Nothing is drafted and no run starts, so the
report costs no credits.

The check's title shows the result, such as *No content changes* or
*12 blocks to translate*. Its summary counts the changes per collection and per
language. A table then lists the first 20 new and changed texts, in the order of
the pull request:

| Column | What it holds |
| --- | --- |
| **Text** | The text in the pull request. The link of a changed text opens the text the project holds now, in its document |
| **Change** | *New* or *Changed* |
| **File** | The file it is in. The link opens the document in the project |
| **To translate into** | The languages in which content memory does not cover the text |
| **Words to avoid** | The words in the text that should not be used, according to a term rule of the project. The column appears in a private repository, when there is such a word |

Whoever can open the project in Bowrain can open the links. What the report shows
beyond the repository's own texts depends on the repository and on where the pull
request comes from:

| Pull request | Covered by content memory, **To translate into** | **Words to avoid** |
| --- | --- | --- |
| In a private repository | Yes | Yes |
| In a public repository, from one of its branches | Yes | No |
| In a public repository, from a fork | No | No |

Each push writes the report again from the latest commit, a force push included.
A text that is no longer in the pull request leaves the table. The report shows how
many texts there are after the first 20.

The report can also be posted as a comment. Choose when for each project in
**Settings**, on the **Connections** tab, under **Pull request comment**:

| Setting | Behaviour |
| --- | --- |
| **When the check has something to report** (default) | Comments while the pull request has content work, and edits the comment to a one-line note once it has none |
| **On every pull request** | Always comments |
| **Never** | Reports in the check only |

Bowrain keeps one comment per pull request and edits it on each push.

## The preview {#the-preview}

A preview shows the pull request's content as it would land: translated from
content memory and checked against the project's terms and voice profile. Add a
preview push to the CI job that runs on pull requests:

```bash
kapi push --preview
```

Inside a GitHub Actions or GitLab CI job for a pull or merge request, the
preview's name comes from the number of the request, such as `pr/142`. Elsewhere,
name it with `--pr 142` (or `--pr owner/repo#142`), or give any name with `--stream`. A
preview push carries the content only. Terms edits, recorded decisions and
`kapi.yaml` settings travel with an ordinary push, never with a preview.

Bowrain keeps the preview as a **stream** over main. The stream holds only the
files the pull request changes. Reading it shows main as it is now, with the
pull request's changes in place.

The `Bowrain preview` check shows the preview's standing:

- The title shows what is left, such as *Translated from content memory, checks
  pass*, *8 blocks left for main* or *2 blocks fail a check*.
- The summary has a row per language: blocks translated, blocks left, and
  blocks that fail a check.
- **Open the preview** links to the stream in the project.

A preview named with `--stream` and no pull request is shown on its page in
the project only.

## Drafting is off until you ask {#drafting}

By default a preview drafts nothing with AI. Content memory fills what it
holds, and every other block is left for main: it is translated once the
change merges. A pull request that is abandoned, or rewritten ten times, costs
no credits.

Drafting spends the workspace's credits, so only a workspace member with the
**manage project** permission turns it on. There are two ways:

- **With a label.** Add the `bowrain:draft` label to the pull request. The
  label counts only when the GitHub account that adds it is linked to such a
  member. Link yours under **Account settings**, in the **GitHub account**
  card: you sign in to GitHub once, and Bowrain records the account. Removing
  the label turns drafting off, whoever removes it.
- **With the API.** A member with the **manage project** permission sends
  `PUT /api/v1/<workspace>/<project>/streams/<stream>/drafting` with
  `{"on": true}` or `{"on": false}`. An API token used by a tool cannot turn
  drafting on: a person decides.

When anyone else adds the label, the preview stays held with drafting off.
The check shows who added the label, and a note that only a project manager
with a linked GitHub account can turn drafting on with it. The managers' names
are not in the check, because anyone who can read the pull request can read it.
Instead, each member who
manages the project gets a notification in Bowrain, under the **Project**
category, with the pull request and who added the label. To turn drafting on,
link your GitHub account if you have not, then remove the label and add it
again. Each time the label is added, the managers get one notification.

With drafting on, the preview drafts like main does. The workspace's credits,
AI usage limit and rate limits apply to it, and the check shows who turned
drafting on: the GitHub login of a member who added the label, or "a
workspace member" when drafting was turned on through the API.

In a pull request from a fork, only the head commit that was labelled is
drafted. A later push to the fork suspends drafting, and you see that in the
check. Remove the label and add it again to draft the new commit.

## When the pull request closes {#when-the-pull-request-closes}

When a pull request is merged or closed, Bowrain deletes its preview stream.
A preview that receives no push for **14 days** is also deleted. That covers
named previews nobody closes, and pull requests whose close event never reached
Bowrain.

## Review carries onto main {#review-carries-onto-main}

Reviewers can approve or reject translations in a preview. When the pull
request merges into the tracked branch, those decisions carry onto main, so
nobody reviews the same translation twice:

- Only decisions on translations recycled from content memory carry over.
  Translations the preview drafted are drafted again on main.
- A decision carries when main holds the same source and translation, the
  reviewer is still in the workspace and may review that language on main,
  and main has no newer decision on it.
- The carried decision is recorded under the reviewer's name.

Main receives the content itself with its next push. A decision on a block
that push has not brought yet waits, and is applied once the block arrives.
Decisions that find no match within 14 days are dropped.

## Related {#related}

- [The GitHub App](/connect/github-app): installing the app and connecting a repository
- [`kapi push`](/connect/commands#push): the preview options
- [How drafting goes](/server/runs): why a stream drafts nothing, and what to do about it
- [Review](/server/review): reviewing translations, in a preview or on main

---
title: Pull request previews
sidebar_label: Pull request previews
description: See on a pull request what it means for your content, before it merges. Which blocks are new, what content memory covers, and how the change looks in every language.
keywords: [pull request, preview, stream, github, check, bowrain:draft, drafting, merge, kapi push --preview]
---

# Pull request previews

A pull request that changes a block also creates work in every language. Bowrain shows that
work on the pull request, before you merge.

| Check | It shows | You need |
| --- | --- | --- |
| **Bowrain** | Which blocks are new or changed, and how much is left to translate | The [GitHub App](/connect/github-app) |
| **Bowrain preview** | The change in every language, as it will look after the merge | One line in your CI job |

Neither check ever fails, so a missing translation never blocks a pull request.

## The impact report {#the-impact-report}

It appears when a pull request into the tracked branch opens, and is written again at each
push. It costs no credits. The title gives the result, such as *12 blocks to translate*, and
a table lists the first 20 blocks, with the number of the others:

| Column | What it shows |
| --- | --- |
| **Text** | The text in the pull request. For a changed block, the link opens what the project has now |
| **Change** | *New* or *Changed* |
| **File** | The file, with a link to the document in the project |
| **To translate into** | The languages in which content memory does not cover the text |
| **Words to avoid** | Words in the text that a term rule forbids |

The links work for people who can open the project in Bowrain.

For a project with [redaction rules](/server/connectors/github#redaction-rules), the check
shows *Content impact not available*. Bowrain reads no content of the pull request, and
writes no comment.

- The rules on the base branch apply until the pull request is merged, also when the pull
  request removes them.
- They apply to a file at its path in the pull request, and at the path it had before.
- When the pull request adds a file, they also apply to each file it removes, because a file
  that moved can be listed as removed and added.

These files are not read. The report lists them under **Not read here**, with the reason:

- a file that is a symbolic link
- each added file, when the pull request changes more files than the report lists, or removes
  files from more folders than it checks

:::info[What a public repository shows]
Everyone can read a pull request in a public repository, so the report leaves something
out:

| Pull request | **To translate into**, and what content memory covers | **Words to avoid** |
| --- | --- | --- |
| In a private repository | Yes | Yes |
| In a public repository, from its own branch | Yes | No |
| In a public repository, from a fork | No | No |

:::

### Which files count {#which-files-count}

The report covers the files the pull request changes. Which of them count, and how Bowrain
reads them, depends on where the project's content comes from:

| Content from | Files that count | How a file is read |
| --- | --- | --- |
| `kapi push` | The files a content item in your `kapi.yaml` matches | With the format and the settings in `kapi.yaml` |
| The connection | The files that match the patterns of the connection, in a folder with content of the project. Files of a package manager, such as `package.json`, never count | With the standard reader for the file type |

- When the pull request changes `kapi.yaml`, the report uses the changed version. It still
  covers only the files the pull request changes.
- Files under `exclude`, and files declared with `comments: {only: true}`, do not count.
- When `kapi.yaml` in the pull request is not valid, the report uses the one of the last push
  and has a note about it. Before the first push, the files are selected and read as in the
  second row.
- A file that needs a plugin or your own build is listed under **Not read here**. To include
  it, use [the preview](#the-preview).

### Post it as a comment {#comment}

Pick the project, open **Connections** in **Settings**, and set **Pull request comment**:

| Setting | What happens |
| --- | --- |
| **When the check has something to report** (default) | A comment while there is something to translate. It becomes one line when there is nothing left |
| **On every pull request** | Always a comment |
| **Never** | Only the check |

There is one comment for each pull request, and each push updates it.

## The preview {#the-preview}

Add this to the CI job that runs on pull requests:

```bash
kapi push --preview
```

Bowrain then fills in what content memory has, checks it against your terms and voice, and
shows what is left. **Open the preview** in the check opens it in the project. Your main
content is not touched: the preview shows it as it is now, with the change in place.

- In GitHub Actions and GitLab CI, the preview gets its name from the pull request, such as
  `pr/142`. Elsewhere, use `--pr 142`, `--pr owner/repo#142`, or `--stream` with a name.
- A preview with a name and no pull request is shown only in the project.
- It sends content only. Terms, decisions and settings in `kapi.yaml` need an ordinary
  push.

### Draft it with AI {#drafting}

A preview drafts nothing with AI, so an abandoned pull request costs no credits. Blocks
that content memory does not cover are translated after the merge.

To see drafts before the merge, somebody who manages the project turns drafting on:

1. Link your GitHub account once, in **User Settings**, under **GitHub account**.
2. Add the label `bowrain:draft` to the pull request. Removing it turns drafting off,
   whoever removes it.

The preview then uses the workspace's credits and limits, and the check shows the
GitHub name of whoever turned it on.

| What you see | Why, and what to do |
| --- | --- |
| The label is there, but drafting is off | Whoever added it does not manage the project, or has not linked their account. Link it, remove the label and add it again. Project managers get a notice each time the label is added |
| Drafting stopped in a pull request from a fork | Only the commit you labelled is drafted. After a new push, look at it, remove the label and add it again |

<details>
<summary>Turn it on with the API</summary>

Send `{"on": true}` or `{"on": false}` to
`PUT /api/v1/<workspace>/<project>/streams/<stream>/drafting`. This takes the permission to
manage the project. An API token of a tool cannot do it.

</details>

## After the merge {#when-the-pull-request-closes}

Bowrain deletes the preview when the pull request is merged or closed, or after **14 days**
without a push.

### Approvals come along {#review-carries-onto-main}

You can approve or reject translations in a preview. After a merge into the tracked branch,
these decisions apply to your main content, under the same name, so nobody reviews a block
twice. There are limits:

- Only decisions on recycled translations come along. What the preview drafted with AI is
  drafted again.
- The text and its translation must be the same on main, without a newer decision, and the
  reviewer must still be allowed to review that language.
- A decision waits up to 14 days for its block to arrive on main, and is then dropped.

## Related {#related}

- [The GitHub App](/connect/github-app): connect a repository
- [`kapi push`](/connect/commands#push): all options for a preview
- [Review](/server/review)

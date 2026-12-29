---
title: GitHub and GitLab
sidebar_label: GitHub and GitLab
sidebar_position: 4
description: Reference for the connector that follows a repository. What it reads, what a delivery writes, its settings, and how your own build delivers files through it.
keywords: [github, gitlab, forge, connector, pull request, merge request, webhook, github app]
---

# GitHub and GitLab

This connector reads the content files on one branch of a repository, and keeps one
pull request (on GitLab, a merge request) open with the translations. Your branch
changes only when you merge.

On GitHub, start with [The GitHub App](/connect/github-app): you connect a repository
in the browser, with no token. This page is the reference behind it, and shows how to
connect GitLab, or GitHub with a token.

## What Bowrain reads {#what-it-syncs}

Bowrain reads the files that match `patterns` on the branch, at each push to it. It
ignores pushes to every other branch, so its own deliveries start nothing.

The language in the path of a source file becomes the other language:
`locales/en/app.json` gives `locales/fr/app.json`. In a path with no language, it is
added to the name of the file.

### A project with redaction rules {#redaction-rules}

A project can list values that must not reach an AI model, under `redaction` in its
[`kapi.yaml`](https://neokapi.github.io/framework/redaction#redaction-and-a-connected-project).
Bowrain stores the text of the files it reads, and applies no such rule to it. For a
project that has one, the sync therefore stops before it stores anything. The same
happens when Bowrain cannot read the redaction setting.

The `kapi.yaml` can be in the folder of a file Bowrain reads, or in any folder above it.
The reason is on the connector, under **Connections** in **Settings**.

| If | Do this |
| --- | --- |
| Bowrain may store the text | Remove the rules, or set `enabled: false`, and push. The push starts a sync |
| Bowrain may not store the text | Remove the connector, and use kapi without the server for this project |

When you add rules to a project that is already connected, the next sync stops. What
earlier syncs stored stays in the project until you delete it.

### The first import {#first-import}

The first import of a repository stores its files and translates none of them. Bowrain
shows what the translation takes, on the page where you connected the repository:

| Line | It shows |
| --- | --- |
| **Files** | The files that were imported. They are also read for [names and terms](#names-and-terms) |
| **Blocks to translate** | How many blocks, in how many languages, and how many of them content memory has |
| **Credits** | About how many [credits](/server/billing-and-credits#what-consumes-credits) AI needs for the rest, and how many you have. A translation on your workspace's own AI uses none |

Without credits, you can start only when content memory has some of the blocks. The rest is
drafted [when there are credits again](/server/runs#held-work).

Press **Translate now** to start, or **Later**. The question stays until somebody starts
the translation, and nothing is lost. You find it on the project's **Home**, and next to
the connector under **Connections** in **Settings**. You need to be allowed to
[translate in the project](/server/permissions). [`kapi up`](/connect/commands#up) starts
this translation too, and in a [pipeline](/connect/ci) it starts without a question, also
on a schedule.

What you push after the first import is translated by itself, unless the project
[waits for you](/server/staying-up-to-date#draft-at-once-or-wait). A push that changes a
file of the first import translates that file, and the others go on waiting.

### Names and terms in the files {#names-and-terms}

After a sync, an AI reads the files that changed and suggests the names and terms it
finds, as after `kapi push`. This uses [credits](/server/billing-and-credits#what-consumes-credits),
or your own AI key. A file you moved without changing its text is not read again.

Two kinds of sync wait for you, because they can bring a lot of files at once:

- the first import of a repository, whatever its size
- a sync in which more than 50 files changed, such as after you added a folder to `patterns`

**Translate now** reads the files of a [first import](#first-import) too. For the others,
**Delivery** on the project's **Home** shows how many files are not read for names and
terms, and so does the connector under **Connections** in **Settings**. Press **Read
them** to start. You see the number of files again before anything is spent. You need to
be allowed to [translate in the project](/server/permissions).

A file that changes later is read then, also if you never started the others. After a
sync that failed, you can start the reading once a sync succeeds.

## What a delivery writes {#what-a-delivery-writes}

Each translated file is a copy of its source file on the branch, with the
translations in it. Markup, comments, key order and spacing stay as they are.

| In the source file | In the translated file |
| --- | --- |
| A block with a translation | The translation |
| A block with no translation yet, or changed since it was translated | The source text |
| A block whose translation a reviewer rejected | The source text, until there is a new translation |
| A link or an image | The address in the source file now. An address you changed for the language stays |
| A link that changed after the translation was made | The source text, until somebody approves the translation again or there is a new one |

Bowrain reads the branch when the delivery starts. A source file you deleted or
renamed gets no translation, and isn't put back.

If your team generates the source file and commits only the translations, Bowrain
updates the translated file in place. This works for files whose entries have keys, as
in JSON, YAML, PO and Android XML. It changes an entry only when the translation
belongs to the current source text, and adds none.

### Files that are left out {#files-left-out}

The pull request lists the files a delivery left out, and so does **Delivery** on the
project's **Home**. A file is left out when:

- the repository has neither the source file nor a translation Bowrain can update
- the source file can't be read, or its format can't be written
- the source file no longer has any of the translated blocks
- the source file is a PO, XLIFF or other bilingual file with translations into
  another language
- the translated file, or a folder above it, is a symbolic link

If a project has several repositories, each gets the translations of its own files.
When nothing changed, Bowrain opens no pull request and leaves an open one as it is.

## Connect with a token {#setup-with-a-token}

GitLab always uses a token. On GitHub you need one only on a server with no GitHub
App. An owner or an admin of the workspace adds the connector through
[the API](/server/connectors#api):

```bash
curl -X POST "$SERVER/api/v1/$WORKSPACE/connectors" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{
    "type": "forge",
    "config": {
      "name": "website",
      "repo": "https://gitlab.com/acme/website.git",
      "branch": "main",
      "project_id": "<project>",
      "token": "<token of the repository>",
      "webhook_secret": "<a random secret>",
      "patterns": "src/locales/**/*.json"
    }
  }'
```

The answer has the connector's `id`. In the repository's settings, add a webhook for
pushes to `$SERVER/api/webhooks/forge/<id>`, with the same secret.

| | The token must allow |
| --- | --- |
| GitHub | A fine-grained token with write access to contents and pull requests |
| GitLab | A project access token with the `api` scope |

## Settings {#settings}

| Setting | Default | What it sets |
| --- | --- | --- |
| `repo` | _(required)_ | The `https` address of the repository, without a user name or a password |
| `project_id` | _(required)_ | The project it belongs to |
| `branch` | `main` | The branch Bowrain reads, and delivers to |
| `patterns` | All HTML, JSON, YAML, Properties, Markdown and MDX files | The files to read, separated by commas |
| `auth` | _(empty)_ | <span id="github-app-mode-no-tokens-no-per-repo-webhooks"></span>`app` uses the [GitHub App](/connect/github-app) installed on the repository. It needs no `token` and no `webhook_secret` |
| `token`, `webhook_secret` | _(empty)_ | The token and the webhook's secret, without `auth` |
| `forge` | From the address | `github` or `gitlab` |
| `delivery_branch` | `bowrain/translations` | The branch Bowrain writes to. It must be another than `branch` |
| `pr_title` | `Update translations` | The title of the pull request |
| `pr_labels` | _(empty)_ | Its labels, separated by commas |
| `delivery_only` | _(empty)_ | `true` for a connector that [only delivers your build's files](#delivering-files-your-ci-produced) |

With the GitHub App, a repository belongs to one project. To move it, remove its
connector and connect it again.

If you run your own server, first register
[a GitHub App of your own](/server/your-own-github-app).

## Deliver files from your own build {#delivering-files-your-ci-produced}

When `kapi up` runs in your build, the translated files are already there. This lets
the GitHub App open the pull request with them, so that its checks start as they do
for a person's. Bowrain then does nothing else with the repository.

Set `"auth": "app"` and `"delivery_only": "true"`. The app must be installed on the
repository, by your workspace. Your build then sends the changed files, and the commit
it started from:

```bash
curl -X POST "$SERVER/api/v1/<workspace>/connectors/<id>/deliveries" \
  -H "Authorization: Bearer $KAPI_SERVER_TOKEN" -H "Content-Type: application/json" \
  -d '{"base": "<commit>", "title": "Updated translations",
       "files": [{"path": "locales/fr/app.json", "content": "<base64>"},
                 {"path": "locales/fr/old.json", "delete": true}]}'
```

One request can be up to 50 MB.

Bowrain delivers in the background. Ask for the state until it is `done` or `failed`:

```bash
curl "$SERVER/api/v1/<workspace>/connectors/<id>/deliveries/<delivery>" \
  -H "Authorization: Bearer $KAPI_SERVER_TOKEN"
```

| Field | What it shows |
| --- | --- |
| `state` | `running`, `done` or `failed` |
| `written`, `files` | How many files are written, of how many |
| `outcome` | `opened` a pull request, `updated` the open one, or `unchanged` because your branch already has these files |
| `pull_request` | Its `number` and `url` |
| `error`, `refused` | Why it failed. `refused` is `true` when your request was the cause, such as a commit that isn't on the branch |

| Answer | Why | What to do |
| --- | --- | --- |
| `202` | Accepted | Ask for the state, with the `id` |
| `400` | The request is wrong, such as a path outside the repository | Correct it |
| `408` | The files took longer than 60 seconds to arrive | Send again |
| `409` | A delivery of this connector is running. Its id is in `delivery` | Wait until it ends, then send yours |
| `503` | The server runs as many deliveries as it can | Send again after the seconds in `Retry-After` |

## Related {#related}

- [The GitHub App](/connect/github-app): connect a repository in the browser
- [Pull request previews](/server/pull-request-previews): the report on the pull
  requests your team opens
- [Connect a repository](/connect): the same work with kapi

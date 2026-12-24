---
title: GitHub / GitLab
sidebar_position: 4
description: The forge connector turns a repository into a connected project with no CI configuration. A push webhook triggers the server, and results are delivered as one open pull/merge request.
keywords: [github, gitlab, forge, connector, pull request, merge request, webhook, github app]
---

# GitHub / GitLab connector

The `forge` connector keeps a repository's content up to date without anyone
running a command. It monitors a repository branch. When content changes, it
catches the repository up on the server and delivers the results as **one open
pull/merge request**, which every later delivery updates in place. The tracked
branch changes only when you merge.

The repository needs no pipeline, nobody installs a CLI, and there is no
scheduled job. To run the same work from a developer's machine,
[connect the checkout with kapi](/connect). Both can run side by side against
one project.

:::note

For a static-token setup, create the connector through the workspace
connectors API (**manage connectors** permission), because the web app's
add-connector dialog leaves it out. With the server's GitHub App installed,
you bind repositories to a project in **Settings**, under **Connections** (below).

:::

## What it syncs {#what-it-syncs}

Content files matching the connector's glob `patterns` on the tracked branch.
Target files land at the conventional per-locale path: a path segment or
filename stem equal to the source language becomes the target language
(`locales/en/app.json → locales/fr/app.json`); other layouts get the language
suffixed to the stem.

When a run leaves work waiting for review, the pull/merge request description
states that. Approvals made in the project's [review](/server/review)
are included in a later delivery.

## What a delivery writes {#what-a-delivery-writes}

Each translated file is a copy of its source file on the tracked branch with the
translations in it. Markup, comments, key order and spacing stay as they are in
the source file. A text with no translation yet stays in the source language. So
does a text that has changed since its translation was made, and one whose
translation a reviewer rejected, until there is a new translation.

A link or an image in a translation leads where it leads in the source file on
the branch, even if somebody corrected it there after the translation was made.
An address you changed for the language stays. If the link in the source file
changes afterwards, the text goes back to the source language until you approve
the translation again or there is a new one.

A project can hold more than one repository. Each repository gets the
translations of the source files on its own branch. Bowrain looks at the branch
as it is when the delivery starts, so a source file you deleted or renamed gets
no translation and is not put back.

Some teams generate the source file and commit only the translations. Bowrain
updates such a file in place when its entries have keys, as in JSON, YAML, PO or
Android XML. It changes an entry only when the translation belongs to the
current source text. It leaves the other entries as they are and adds none.

A file is left out of the delivery when:

- the repository has neither the source file nor a translation Bowrain can
  update
- the source file can't be read, or its format can't be written back
- the source file no longer holds any of the translated texts
- the source file is a PO, XLIFF or other bilingual file with translations into
  another language
- the translated file, or a folder above it, is a symbolic link

The pull/merge request lists the files that were left out. The **Languages** page
shows the last delivery to each repository under **Delivery**, with the number
of files left out and the first few names. A file that went to another repository
of the project is not counted. A delivery that changes nothing opens
no pull/merge request and leaves an open one as it is.

## Setup with a token {#setup-with-a-token}

Create the connector, then point a webhook at the server:

```bash
curl -X POST "$SERVER/api/v1/$WORKSPACE/connectors" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{
    "type": "forge",
    "config": {
      "name": "website",
      "repo": "https://github.com/acme/website.git",
      "branch": "main",
      "project_id": "<project-id>",
      "token": "<forge API token>",
      "webhook_secret": "<random secret>",
      "patterns": "src/locales/**/*.json"
    }
  }'
```

Then add a **push webhook** in the repository settings pointing at
`$SERVER/api/webhooks/forge/<connector-id>` with the same secret. GitHub signs
the payload (secret field), GitLab sends it as the secret token. The token needs
pull/merge-request write access: a GitHub fine-grained PAT with contents +
pull-requests write, or a GitLab project access token with api scope.

Optional config: `forge` (`github` | `gitlab`; default inferred from the repo
host, self-managed GitLab included), `delivery_branch` (default
`bowrain/translations`), `pr_title`, `pr_labels`.

Credentials are encrypted at rest like every connector secret. The connector
ignores pushes to other branches, including the delivery branch, so its own
deliveries never start another run.

## GitHub App mode (no tokens, no per-repo webhooks) {#github-app-mode-no-tokens-no-per-repo-webhooks}

On Bowrain Cloud the GitHub App is already registered, so connectors on GitHub
need neither a token nor a webhook secret. GitHub routes every installed
repository's pushes to the app, and the server uses short-lived tokens for the
installation. A connector in app mode sets `auth` to `app`:

```json
{
  "type": "forge",
  "config": {
    "name": "website",
    "repo": "https://github.com/acme/website.git",
    "branch": "main",
    "project_id": "<project-id>",
    "auth": "app",
    "patterns": "src/locales/**/*.json"
  }
}
```

A self-hosted server registers its own app once. The events, permissions and
server settings it needs are listed under
[Self-hosting: register the app](/connect/github-app#self-hosting-register-the-app).

The only per-repository step is to install the app on the repository. GitHub
then returns you to Bowrain's setup page. An installation joins your workspace
when an owner of the GitHub account it sits on signs in with GitHub there. The
page lists the installation's repositories, and one selection binds each to a
project, with no curl and no tokens.

A visitor who arrives at the setup page without a Bowrain account signs in or
creates one, and the installation is kept through login. They get a workspace
if they have none, and can create a project from the repository on the same
page. **Connections**, in **Settings**, offers the same binding under "GitHub", and the
workspace connectors API covers automation.

Static tokens keep working alongside app mode. GitLab always uses a project
access token.

The App feeds one project from a repository. To move a repository to another
project, remove its connector first. Running the setup again for the same
project keeps the connector and imports the repository again.

See [The GitHub App](/connect/github-app) for the steps in the browser.

## Delivering files your CI produced {#delivering-files-your-ci-produced}

When `kapi up` runs in your CI, the files it brings home are already in the
CI checkout. A delivery-only connector carries them to the repository as a
pull request the App opens, so the pull request's checks start the way they
would for a person's. Add `"delivery_only": "true"` to the app-mode config
above. Bowrain then does nothing else with the repository: a push ingests
nothing, and a run on the server delivers nothing through it.
Creating an app-mode connector needs your workspace to own the App's
installation on that repository.

Your CI sends the changed files, against the commit it checked out:

```bash
curl -X POST "$SERVER/api/v1/<workspace>/connectors/<connector-id>/deliveries" \
  -H "Authorization: Bearer $KAPI_SERVER_TOKEN" -H "Content-Type: application/json" \
  -d '{"base": "<commit sha>", "title": "Updated translations",
       "files": [{"path": "locales/fr/app.json", "content": "<base64>"},
                 {"path": "locales/fr/old.json", "delete": true}]}'
```

The App commits the files on the delivery branch, on top of `base`, and opens
or refreshes the one pull request from that branch, so the pull request merges
them into the branch as it stands. `base` must be a commit of the tracked
branch. The token's member needs to manage connectors on the project the repository belongs to.

Bowrain answers `202 Accepted` with the delivery's `id` and delivers the files
in the background, so a large delivery is not cut short by a timeout on the
request. A delivery it can refuse from the request alone, such as a path
outside the repository, gets `400` at once. Poll the delivery until its
`state` is `done` or `failed`:

```bash
curl "$SERVER/api/v1/<workspace>/connectors/<connector-id>/deliveries/<id>" \
  -H "Authorization: Bearer $KAPI_SERVER_TOKEN"
```

While it runs, `written` counts the files written so far out of `files`. Once
it is `done`, `outcome` says what it did: `opened` the pull request,
`updated` the open one, or `unchanged` when the files match `base` and
nothing was committed. `pull_request` gives its `number` and `url`. A
`failed` delivery carries its `error`, and `refused: true` when the request
itself was the cause, such as a `base` the tracked branch does not hold.

A connector runs one delivery at a time. While one runs, a new delivery gets
`409 Conflict`, with the running delivery's id in `delivery` and in the
`Location` header. Poll that one, and send yours again once it ends. The
server runs a few deliveries at once, and fewer for any one workspace. Past
either limit, the answer is `503` with `Retry-After`: send again after that
many seconds. A request whose body does not arrive within 60 seconds is
answered `408`.

## Related {#related}

- [Connectors](/server/connectors): the full connector row
- [Connect a repository](/connect): the same repository, from a checkout or a pipeline
- [How content stays up to date](/server/staying-up-to-date): what a delivery contains

---
sidebar_position: 2
title: First login and first project
sidebar_label: First login and first project
description: A step-by-step guide to your first login, creating a workspace, establishing the context, and bringing a first project's content in from the browser.
---

import { ThemedImage } from "@neokapi/docs-shared";

# First login and first project

Sign in, create a workspace, set up the context your content is written in,
and create a first project. The steps below use the browser. The
[desktop app](/server/desktop-app) follows the same flow after its own
[first sign-in](/server/desktop-app#first-sign-in).

## Prerequisites {#prerequisites}

You need access to a Bowrain server: a hosted workspace at
[app.bowrain.cloud](https://app.bowrain.cloud) or one your team runs. Open
your server URL in a browser to begin. (Running your own server? See
[For developers: self-hosting](/server/installation).)

## Logging in {#logging-in}

The web UI redirects you to the identity provider for authentication. On the
hosted service that is a managed sign-in; a self-hosted server uses whatever
OIDC provider it is configured with, so you may see a username and password
form, self-registration, or social sign-in.

<ThemedImage
  alt="Sign-in page with identity provider options"
  sources={{
    light: "/img/web-app/light/login.png",
    dark: "/img/web-app/dark/login.png",
  }}
/>

After authenticating, you are redirected back to the Bowrain web UI with an
active session.

## Personal workspace {#personal-workspace}

Bowrain creates a **personal workspace** for you on your first login. It is
named after your display name, and you can use it right away.

## Creating a team workspace {#creating-a-team-workspace}

To collaborate with others, create an additional workspace:

1. Open the workspace menu at the top left and choose **Create workspace**
2. Enter a **Name** (for example "My Team"); the slug is derived from it
3. Adjust the **Slug** if needed (URL-safe identifier)
4. Click **Create**

You are added as the workspace **owner** and switched to the new workspace.

## Setting up the context {#establishing-the-context}

Set up the context before you add content. Open **Context**, then **Voice**.

1. **Scan what you already publish.** A [context scan](/server/context-scan)
   reads pasted text, public pages, uploaded documents or a public repository. It
   drafts a voice, suggests terms, and points out how your content differs, with the
   evidence for each.
2. **Correct the draft**, and select the terms you want.
3. **Approve it.** Nothing applies before that. Most workspaces call their first
   voice profile *brand*. A workspace that writes for several audiences adds more.

A short profile is enough to start. Further rules come from the corrections
people make to real output, through the
[review of corrections](/server/context-voice).

## Creating a project {#creating-a-project}

1. On **Home**, click **New Project**
2. Enter the **Project name**
3. Select the **Source language** (for example English)
4. Optionally select **Target languages**. A project with none is source-only:
   runs read it, check it against the context, and write nothing back. You can
   add a language later, when you ship in it.
5. Click **Create**

The project opens on its [Home](/server/project-overview#overview).

## Bringing content in {#bringing-content-in}

Content is imported into a project through a [connector](/server/connectors),
or by upload:

1. Open **Content** and **drag and drop** files onto **Documents**, or click
   **Upload** to choose them. The server detects the format; the
   [format reference](https://neokapi.github.io/formats) lists what it reads.
2. Or open **Connections** in **Settings**, with the project picked, and connect
   the system that already stores the content.

Bowrain drafts new content at once, in every language the project translates into.
You click nothing more, and the drafts use
[AI credits](/server/billing-and-credits#what-consumes-credits). To bring content in
now and draft it later, pick the project, open **General** in **Settings**, and set
**When new content arrives** to **Wait until somebody starts a run**.

**Documents** lists each file with its number of words and, for each language,
how much of it is translated. An amber number counts the translations that wait
for approval. Select a file to open [its page](/server/project-overview#document),
or a language in its row to open it there.

## Drafting and checking {#drafting-and-checking}

A [run](/server/staying-up-to-date) brings new content up to date. Uploading or
fetching new content starts one, unless you
[set the project to wait](/server/staying-up-to-date#draft-at-once-or-wait). You
can also start one with [**Run now**](/server/runs#run-now) on the project's **Home**. A run
checks the source against the context and drafts any target languages with AI,
using the voice profile and terms that apply at each point. It checks what it
produced and sets aside for review the items a person has to decide.

To work on one file, open it from **Documents**. The
[editor](/server/translation-editor) shows the source, the target if there is
one, and beside each block the checks, the memory matches and the terms that
apply. Press **Enter** on a block to edit it, **Enter** again to save and
advance, **Escape** to cancel. **AI draft** in the toolbar drafts a file's
targets on demand; **Pseudo** generates pseudo-translations for layout testing.

## Reviewing {#reviewing}

Items that a run sets aside appear in the project's [review](/server/review).
Approve, reject or edit each block, or approve everything that passes the
checks and the voice bar in one action. Approving the last pending block starts
the run that delivers the results. **Languages** on the project's **Home** shows
the [ship state](/server/review#ship-states) of each language: what can go out today.

## Where the translations go {#where-the-translations-go}

- A [connected repository](/server/connectors/github) gets them as a pull request.
- A file you uploaded comes back from its page, with
  [**Download translation**](/server/project-overview#download-the-translation).
- In a [connected folder](/connect) that holds the original files, `kapi pull`
  writes the translated ones.
- A script or a build of your own reads them
  [over the API or from a published bundle](/server/connectors#taking-translations-out).

## Inviting team members {#inviting-team-members}

Invite colleagues to your workspace:

1. Pick **All projects** and open **People** in **Settings**
2. Click **Invite**
3. Enter the email address of the person to invite
4. Select a role:
   - **Admin**: manage projects and members
   - **Member**: contribute and review content
   - **Viewer**: read-only access
5. Click **Send invitation**

Bowrain emails the invitation, and you can copy its link from the list. On a
server that sends no emails the button says **Create link**, and you send the
link yourself. The invited person signs in or
registers and joins the workspace with the assigned role. Members are not
metered, so you can invite everyone who reads the content.

The same page lists pending invitations, and you can revoke any you
don't need. Per-project roles, bound to a language or a
point, are covered in [Members and roles](/server/members-and-roles).

## CLI connection {#cli-connection}

Connect kapi to your server for command-line workflows:

```bash
kapi auth login    # the hosted service is the default; --server for self-hosted
```

Complete sign-in in the browser that opens. On a machine without a browser,
[login](/connect/commands#auth) offers a code to enter on another
device. You can now [connect a checkout](/connect#set-it-up)
to a workspace project.

### Claiming anonymous projects {#claiming-anonymous-projects}

If you created an anonymous project on this server, run `kapi auth claim`
in its checkout after signing in. The saved claim token moves that project
into your personal workspace. A local project created without `--server`
has no claim token. [Connect it to a workspace or an existing project](/connect#set-it-up).

## What's next {#whats-next}

- [A project's pages](/server/project-overview): Home, a document, the open questions and the rules
- [Context](/server/context): the voice, the terms and where each applies
- [Review](/server/review): deciding on translations, and what can ship
- [The editor](/server/translation-editor): Visual and Table views, toolbar, keyboard shortcuts, context panel
- [Walkthroughs](/server/walkthroughs): step-by-step workflows

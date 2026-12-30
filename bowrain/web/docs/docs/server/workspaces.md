---
title: Workspaces
sidebar_position: 9
description: A workspace contains your projects, your people and what they share. Create one, find its settings, change its address, archive a project, and delete a workspace.
keywords: [workspace, settings, handle, archive, switch workspace, bowrain]
---

import { ThemedImage } from "@neokapi/docs-shared";

# Workspaces

A workspace contains your projects and the people who work
on them. Its projects share one set of terms, voices and
approved wording, and one plan.

**One workspace or two?** Use one for everything that should sound the same. Create
another one when the wording of a project must stay with its own members, because
[approved wording is shared](/server/translation-memory#one-memory) inside a workspace
and never between two.

## Create a workspace, or switch {#creating-a-workspace}

Open the menu at the top left. It lists your workspaces, and **Create workspace** adds
one. Then [invite people](/server/members-and-roles#inviting-members).

## Find a setting {#workspace-settings}

**Settings** shows the workspace while **All projects** is picked, and one project when you
pick it. **Workspace settings** takes you back.

| Tab | For the workspace | For a project |
| --- | --- | --- |
| **General** | Name and description, languages, archived projects, versions | Name and languages, archive, voice profile, what runs |
| **People** | Members, invitations, roles, governance and the audit log | Who works on the project, and with which role |
| **Connections** | AI and translation providers, API tokens, coding assistants | The project's connectors |
| **Automations** | Pick a project first | Runs, rules and flows |
| **Billing** | The plan and its credits | The same page |

<ThemedImage
  alt="Workspace settings with name, slug, description and your role"
  sources={{
    light: "/img/web-app/light/settings.png",
    dark: "/img/web-app/dark/settings.png",
  }}
/>

An owner or admin can change the name and the description. Your own emails are under
[Notifications](/server/notifications#emails).

## Archive a project {#archiving-a-project}

Pick the project, open **General** in **Settings** and select **Archive project**. To
restore it, open **General** for the workspace, which lists the archived projects.

**Delete**, beside an archived project, deletes it for good, with its content, files,
translations, decisions and tasks. You can't undo it. These stay in the workspace:

- The terms and the voice, which its other projects use
- The content memory, also the translations that came from this project
- The audit log, and the usage that the project had

## Change the address of your personal workspace {#change-handle}

Its address contains your handle. To change it, open your user settings and click **Change
handle**.

:::warning[Links and repositories use the old address]
Links to the old address stop working. `kapi push` and `kapi pull` stop too, also in a
pipeline, until you change the address in `kapi.yaml`:

```yaml title="kapi.yaml"
server:
  url: https://app.bowrain.cloud/new-handle/abc123
```

:::

For 30 days, the old handle stays reserved for you and the error message of kapi shows the
new address. Connections to GitHub, GitLab and websites go on as they are, and so do API
tokens. The workspace keeps everything it has.

## Delete a workspace {#deleting-a-workspace}

Only an owner can do this, also in a [read-only](/server/billing-and-credits#read-only)
workspace. Download what you want to keep first.

1. Open **General** in **Settings** and select **Delete…** at the end of the page.
2. Read what goes, and type the name of the workspace.
3. Select **Delete workspace**.

Nobody can undo this, and it takes effect at once:

| What | What happens |
| --- | --- |
| Projects, files, terms, voice, content memory and history | Deleted, with the audit log |
| Members, invitations, API tokens and connections | They have no access from now on |
| [Published translations](/server/content-delivery#when-bowrain-publishes) | Taken down |
| The subscription | Ends today, and the card is removed. The rest of the month is not paid back. Stripe keeps the invoices |
| The address | Free for another workspace, which starts empty |
| Your account, and your other workspaces | They stay |

The files in your own repositories and in the systems you connected stay as they are.
`kapi push` and `kapi pull` stop until you change the address in `kapi.yaml`.

If it was your last workspace, Bowrain shows a page where you can create one.

## Related {#related}

- [Members and roles](/server/members-and-roles)
- [Billing and credits](/server/billing-and-credits)
- [Set up your context](/server/context): what the projects share

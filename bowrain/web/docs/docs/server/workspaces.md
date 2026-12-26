---
title: Workspaces
sidebar_position: 9
description: A workspace is the top-level unit in Bowrain. It groups projects, members, terms, and content memory, much like a GitHub organization or a Slack workspace.
---

import { ThemedImage } from "@neokapi/docs-shared";

# Workspaces

A workspace is the top-level organizational unit in Bowrain. It groups projects, members, terms, and content memory together, similar to a GitHub organization or Slack workspace. Every project belongs to exactly one workspace.

## Concepts {#concepts}

### Workspace contents {#workspace-contents}

A workspace contains:

- **Projects**: projects with content, content memory, and terms
- **Members**: users with role-based access
- **Connectors**: configured content sources shared across projects
- **Settings**: workspace-level configuration

### Roles {#roles}

Each workspace member has a role that determines their permissions:

| Role       | Description             | Permissions                                    |
| ---------- | ----------------------- | ---------------------------------------------- |
| **Owner**  | Workspace creator       | Full control, delete workspace, manage billing |
| **Admin**  | Workspace administrator | Manage members, settings, all projects         |
| **Member** | Regular team member     | Create and edit projects, push and pull content |
| **Viewer** | Read-only access        | View projects and their content                |

### Before you connect {#before-you-connect}

Until the desktop app is connected to a Bowrain server, its workspace menu shows
a single placeholder "Personal" workspace. To work on local-file projects, use
[kapi](/getting-started/kapi-vs-bowrain). Once you connect, the workspaces you
have been invited to appear in the menu, and the desktop app opens their
server-hosted projects.

## Managing workspaces {#managing-workspaces}

### Switching workspaces {#switching-workspaces}

The workspace menu at the top left shows all workspaces you belong to. Choose a workspace to switch to it.

### Creating a workspace {#creating-a-workspace}

Open the workspace menu and choose **Create workspace**.

### Inviting members {#inviting-members}

Open **People** in **Settings** and click **Invite**. Enter the email address and choose a role. Bowrain emails the invitation. On a server that sends no emails, copy the link from the list and send it yourself. The recipient creates an account if they do not already have one.

### Choosing which emails you get {#emails}

Click your picture and choose **Settings**. **Notifications from** the workspace
has a switch for each kind of email that Bowrain sends at once:

| Switch | When the email is sent |
| --- | --- |
| **Changes to approve, and tasks** | A change waits for your approval, you get a task marked high or urgent, or your task is almost due |
| **Quality gates** | Content in one of your projects does not pass a quality gate |
| **Work that stopped** | Work you are responsible for did not finish |

All of them are on until you turn them off. The app shows you the same things
either way, and a change you can approve waits in **Review**. Each workspace has
its own switches, and the last line of each email links to them.

**Email digest** is off until you choose **Daily** or **Weekly**. The digest holds
what you haven't read since the last one, and nothing is sent when there is nothing
new. Each workspace has a digest of its own, with the workspace's name in it. Each
line opens what it is about, and the digest leaves out what you can no longer open.
You can set hours in which no digest is sent.

### Workspace settings {#workspace-settings}

**Settings** has five tabs. With **All projects** picked they hold the settings of the workspace. With a project picked they hold the settings of that project, and its name is in the heading. **Workspace settings** takes you back.

| Tab | For the workspace | For a project |
| --- | --- | --- |
| **General** | Name and description, languages, archived projects, versions | Name and languages, archive, voice profile, what runs |
| **People** | Members, invitations, roles, governance and the audit log | Who works on the project, and with which role |
| **Connections** | AI and translation providers, API tokens, coding assistants | The project's connectors |
| **Automations** | You choose a project first | Runs, rules and flows |
| **Billing** | The plan and its credits | The same page |

**General** shows the workspace's name, slug and description, and your role. An owner or admin can change the name and the description.

Your personal workspace has your handle as its slug. To change it, open your user settings and click **Change handle**. The workspace keeps everything it has, and links to the old address stop working. The old handle stays reserved for you for 30 days.

A repository connected with kapi has the address of the workspace in its `kapi.yaml`. Change it there after you change the handle:

```yaml title="kapi.yaml"
server:
  url: https://app.bowrain.cloud/new-handle/abc123
```

Until then `kapi push` and `kapi pull` stop, in a pipeline too. For 30 days the message holds the new address to put there. Connections to GitHub, GitLab and websites, and API tokens, go on as they are.

<ThemedImage
  alt="Workspace settings with name, slug, description and your role"
  sources={{
    light: "/img/web-app/light/settings.png",
    dark: "/img/web-app/dark/settings.png",
  }}
/>

### Archiving a project {#archiving-a-project}

Pick the project, open **General** in **Settings** and select **Archive project**. The workspace's own **General** tab lists the archived projects, and you can restore one there at any time.

## Next Steps {#next-steps}

- [Installation](/server/installation)
- [Self-hosting](/server/self-hosting)
- [Connectors](/server/connectors)
- [Automation](/server/automation)

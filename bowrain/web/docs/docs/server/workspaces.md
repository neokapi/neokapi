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

Open **Members** in **Settings** and click **Invite**. Enter the email address and choose a role. The invitation is sent by email; the recipient creates an account if they do not already have one.

### Workspace settings {#workspace-settings}

Open **General** in **Settings**. It shows the workspace's name, slug and description, and your role. An owner or admin can change the name and the description.

<ThemedImage
  alt="Workspace settings with name, slug, description and your role"
  sources={{
    light: "/img/web-app/light/settings.png",
    dark: "/img/web-app/dark/settings.png",
  }}
/>

## Next Steps {#next-steps}

- [Installation](/server/installation)
- [Self-Hosting](/server/self-hosting)
- [Connectors](/server/connectors)
- [Automation](/server/automation)

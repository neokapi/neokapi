---
title: Members and roles
description: Invite people to your workspace, choose what each of them may do, limit somebody to a language or a brand, and decide who may approve their own work.
sidebar_position: 10
keywords: [members, invite, roles, reviewer, translator, editor, separation of duties, bowrain]
---

import { ThemedImage } from "@neokapi/docs-shared";

# Members and roles

Invite the people who work on the content, and give each of them a role: what they may do
in the workspace, and more exactly in one project.

## Invite somebody {#inviting-members}

Pick **All projects**, open **People** in **Settings** and choose **Invite**. Enter the
email address and pick a role.

<ThemedImage
  alt="Workspace members and their roles"
  sources={{
    light: "/img/web-app/light/members.png",
    dark: "/img/web-app/dark/members.png",
  }}
/>

Bowrain emails the invitation. You can also copy its link from the list, which is the only
way on a server that sends no emails. An invitation expires, and you can revoke it until
it is used.

## Choose a role {#workspace-roles}

| Role in the workspace | For somebody who | They can |
| --- | --- | --- |
| **Viewer** | Reads along | Read projects and their content |
| **Member** | Works on the content | Create and edit projects, and push and pull content |
| **Admin** | Runs the workspace with you | Manage members, settings, tokens and all projects. Takes an [editor seat](/server/billing-and-credits#editors) |
| **Owner** | Answers for it | Everything, with billing and deleting the workspace |

You change a role, or remove somebody, in the same list. Only an owner can
change an owner or make one, and a workspace always keeps at least one.

When you remove somebody, their roles in the projects go too. If you invite them again,
you give those roles again. Their [teams](/server/permissions#finer-control) stay the
same, so the roles and deny rules of a team apply again when they come back.

## Hand over the workspace {#hand-over}

You can make another member the owner in your place. Only an owner can do this.

- **In the trial, on Team and on Enterprise**, choose **Owner** as their role, and then change
  your own. On Team, a new owner takes an [editor seat](/server/billing-and-credits#editors).
- **In a [read-only workspace](/server/billing-and-credits#read-only) without a plan**, choose
  **Owner** as their role. A dialog shows the roles that both of you get. Select **Hand over**, and both
  change at the same time: they become the owner, and you become a **Member**. In a project
  where you are an admin or an editor, you become a **Developer**. The audit log has one
  entry for the hand-over, with both names.

After that, only the new owner can make you an owner again.

To leave Bowrain altogether, [delete your account](/server/security-and-privacy#delete-your-account).
Hand over the workspaces that other people use first.

## Give somebody a role in one project {#project-level-members}

A role in a project is more exact than the one in the workspace. Pick the project, open
**People** in **Settings** and choose **Add member**.

| Role in a project | They can |
| --- | --- |
| **Observer** | Read |
| **Translator** | Write translations |
| **Reviewer** | Write translations, and approve or reject them |
| **Editor** | What a reviewer can, and change the terms and the voice |
| **Developer** | Write translations, edit the original, and manage files, runs, connectors and automation |
| **Project Admin** | Everything in the project. Takes an [editor seat](/server/billing-and-credits#editors) |

The list of roles shows what a role costs before you give it.

Then limit it, if you want:

- **To languages.** A reviewer for French sees and decides on French only. An empty list
  is all languages.
- **To a part of the content**, such as `brand=acme` or `brand=acme,channel=support`. The
  person then reviews, or changes terms, only there. Outside that part, their change is a
  suggestion that somebody else decides.

A workspace that already had a role of its own with the name `editor` keeps that role in
place of the built-in one.

To change what a role gives, or to make your own, select **Edit roles** under **People**.
[Permissions](/server/permissions) lists what each one covers.

## Choose who looks after the voice and the terms {#editors}

<a id="custodians-and-points"></a>

An **editor** may change the voice or the terms. The owner, the admins of the workspace and
the admins of a project are editors. To make somebody else one, give them the role
**Editor** in the project. To let them look after one part of the content, such as a brand,
limit the role to it.

- An editor of a part changes the terms there. For the rest of the content they suggest a
  change, and somebody else decides.
- An editor also reviews, and gets a [review task](/server/automation#actions) of a push
  when no other member can do it.
- A voice profile belongs to the whole workspace, so [changing one](/server/permissions#voice-permission)
  takes an editor without a limit in every project.
- Only editors take [a seat](/server/billing-and-credits#editors), and one is enough for
  several parts. Translators, reviewers and everybody else are free.
- For a part without an editor of its own, an editor of all the content decides, such as the
  owner.

Choose at least two people, counting yourself, so that
[changes that need a second person](/server/changes) do not wait.

## Decide who may approve their own work {#governance-controls}

Select **Edit governance** under **People** and set **Separation of duties**:

| Setting | When somebody approves a block they wrote, or keeps their own term or voice rule |
| --- | --- |
| **Off** | It counts |
| **Warn** | It counts, and a warning is recorded |
| **Block** | It is rejected. Another person has to approve |

It also covers **Approve all that pass**: the blocks it stops stay in the list and are
counted. A [change](/server/changes) needs a second person under every setting. What
counts as a person's own work, also for drafts by AI, is in
[Review rules](/server/review-rules#machine-authorship) and in
[Who can keep a term](/server/terminology#who-can-keep-a-term).

The same page has teams, deny rules and changed workspace roles, for a workspace that
needs [finer control](/server/permissions#finer-control).

## When you cannot give or remove a role {#changing-a-role}

You can only give what you have yourself: the permissions, the languages and the part of
the content. If your access is limited to Norwegian, you give access to Norwegian.

Somebody you remove from a project still has their workspace role there. If that role
allows more than yours, you cannot remove them. Give them a narrower role in the project,
or ask a workspace admin.

## Related {#related}

- [Permissions](/server/permissions): the full list, API tokens, teams and deny rules
- [Changes that need a second person](/server/changes)
- [Billing and credits](/server/billing-and-credits)

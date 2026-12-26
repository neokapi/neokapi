---
title: Members and roles
description: Administering a Bowrain workspace, from inviting members and the roles they hold to project role templates, grants bound to a point in the context space, custodians, API tokens, and the governance controls for teams that need stricter access separation.
sidebar_position: 10
---

import { ThemedImage } from "@neokapi/docs-shared";

# Members and roles

A workspace groups the people who work on its projects. Workspace owners and
admins invite members, assign roles and project role templates, bind grants to
a point in the context space, issue API tokens, and set the governance controls
for teams that need stricter separation.

## Workspace roles {#workspace-roles}

Every workspace member holds one workspace-level role, which sets what they can
do across the whole workspace.

| Role | What it can do |
| --- | --- |
| **Owner** | Full control, including billing and deleting the workspace. Each workspace has one owner, its creator. |
| **Admin** | Manage members, settings, roles, tokens, and all projects. Cannot manage billing or delete the workspace. |
| **Member** | Create and edit projects, and push and pull content. |
| **Viewer** | Read-only access to projects and their content. |

These roles are also summarized on the [Workspaces](/server/workspaces) page.
For finer control within a single project, use
[role templates](#project-role-templates).

Members are not metered. A plan caps custodian seats, markets and brands, so
you can invite everyone who reads the content.

## Inviting members {#inviting-members}

<ThemedImage
  alt="Workspace members and their roles"
  sources={{
    light: "/img/web-app/light/members.png",
    dark: "/img/web-app/dark/members.png",
  }}
/>

Pick **All projects**, open **People** in **Settings** and choose **Invite**.
Enter the email address and pick the role to grant: Admin, Member, or Viewer. An
invitation cannot make somebody an owner.

Bowrain emails the invitation, and you can also copy its link from the list. On
a server that sends no emails, the link is the only way. The recipient creates
an account if they do not already have one, then joins the workspace with the
role you chose. Each invitation has an expiry date, and a pending invitation can
be revoked from the same page at any time before it is used.

## Changing a role, or removing someone {#changing-a-role}

**People** lists the members with a role beside each name. An owner or admin
picks another role there, or selects **Remove**. Only an owner can change an owner
or make one, and a workspace always keeps at least one. You give a role, change it
or take it away only when it holds no more in the workspace than you do, with the
[role overrides](#governance-controls) of the workspace. An API token limited to a
language or to a part of the content gives no workspace role and no invitation.

## Project role templates {#project-role-templates}

A workspace role is broad. Within a project, **role templates** set what a
member may do. A template is a named bundle of permissions.

Each new workspace is seeded with built-in templates:

| Template | Intended for |
| --- | --- |
| **Project Admin** | Full control over the project. |
| **Developer** | Manage files, run flows, manage connectors and automation, and contribute translations. |
| **Translator** | Translate content, scoped to specific languages. |
| **Reviewer** | Translate, review, and approve translations, scoped to specific languages or parts of the content. |
| **Observer** | Read-only access to project content. |

Select **Edit roles** under **People** in **Settings**. You can adjust the
permissions of a built-in template, and create custom templates of your own;
built-in templates cannot be deleted. A custom one can be deleted once no project
member and no team has it.

You change what a template gives when you hold it yourself, as it is and as you
make it, in the workspace and in every project that uses the template. Its name
and description you can always change.

A template is assembled from individual permissions grouped by area:

- **Content**: view content, edit source, translate, review. `translate` covers
  writing a translation and requesting a new draft of one. Approving and rejecting
  one need `review`, so a template without it can contribute, and only a reviewer
  decides.
  Reading a project needs `view_content`, whatever else the template holds: its
  text and translations, notes, history, previews, streams, assets, jobs and
  scores. So does reading what the projects share, such as the voice profiles,
  the connectors and the plan. A deny rule on `view_content` hides all of it.
  Lists that cover the workspace hold the projects whose content you may view:
  projects, tasks, activity, jobs, connectors, matches from the content memory
  and the number of terms. A change to the terms that waits for review is listed
  for those who may view every project it concerns, and only they get it to
  review. The live updates of an open page hold the same projects. They follow
  a change to your access within 30 seconds, and end within 30 seconds of a
  sign-out. The content memory belongs to the workspace as a whole: a run that
  drafts a project can reuse a translation from any project of the workspace,
  including one you may not view. A project whose wording has to stay with its own
  members needs a [workspace of its own](/server/translation-memory#one-memory).
- **Knowledge**: manage terms (`manage_terms`), content memory
  (`manage_memory`), voice profiles (`manage_voice`), and assets.
- **Operations**: run flows, manage files, manage streams, manage connectors,
  manage automation.
- **Administration**: manage members, manage project.

### In a document {#in-a-document}

| To do this in a [document](/server/documents) | You need |
| --- | --- |
| Read it, and read and add notes | `view_content` |
| Write a translation, fix a finding in one, or ask for a new draft | `translate` |
| Approve or reject a translation, or suggest a change to the original | `review` |
| Edit the original, or fix a finding in it | `edit_source` |
| Delete a note somebody else wrote | manage project |

A text marked **Restricted** can be changed only by its owner and by the reviewers of
its language. One marked **Published** can be changed only by a project manager.

## Project-level members {#project-level-members}

Adding someone to a project uses both of the above. Pick the project, open
**People** in **Settings** and choose **Add member**. There you assign a
workspace member a **role template** and can limit it:

- **By language.** For the language-scoped templates such as Translator and
  Reviewer, a set of **languages** they are limited to. A reviewer scoped to
  `fr` sees and acts on French work only; leaving the list empty grants all
  languages.
- **By part of the content.** The `review`, `manage_voice` and `manage_terms`
  permissions can be limited to
  [a brand, a product or a channel](/getting-started/the-context-graph), written as
  `brand=acme` or `brand=acme,channel=support`. The person then reviews, or changes
  the terms, only there. The limit is stored on their membership.
  Somebody who changes a term outside their part suggests the change, and a
  member who manages that term decides it. The same holds for approving a change
  that waits for review. A term without a brand, product or channel applies
  to the whole project, so only somebody without a limit decides it. A voice
  profile belongs to the whole workspace. To change it, somebody needs
  `manage_voice` without a limit in every project. Everybody else suggests the
  change, and the voice page shows that before they save.

One project can then have translators for different languages, a reviewer per
market, a custodian per brand and a project admin, each with the access their
job needs.

You can give only what you hold in the project yourself: the permissions of the
template, the languages and the part of the content. Someone whose access is
limited to `nb` gives access to `nb`, and never to all languages. The same limit
applies when you change or remove a member, and when you change a team that has
a role in the project. An API token gives no more than its scopes. A workspace
owner or admin can give every role, unless a deny rule takes a permission from
them.

Somebody you remove from a project, or from a team, has their workspace role there
afterwards. When that role allows more in the project than you hold, you cannot
remove them. Give them a narrower template in the project instead, or ask a
workspace admin.

## Custodians {#custodians-and-points}

A **custodian** is a member who may change the voice or the terms, for the whole
workspace, or the terms of a part of the content. Giving someone `manage_voice` or
`manage_terms` makes them one. Everyone else is a contributor, reviewers included,
and contributors are not metered.

- Custodian seats are the one thing a plan meters about people. A grant that
  would exceed the plan's allowance is rejected when it is made, with the count
  and the limit.
- The workspace owner is always a custodian, without a billed seat, so an approval
  is always possible.
- A part of the content that nobody looks after is marked on its card under
  [Where it applies](/server/context#profiles). Runs and builds continue there.
- When a plan includes no custodian seats, existing custodian grants are
  suspended. They return with the next plan that has seats.

See [Billing and credits](/server/billing-and-credits#custodians) for the plan
allowances.

## API tokens {#api-tokens}

For programmatic access, such as CI pipelines, scripts, and integrations, a
workspace owner or admin can issue API tokens in **Settings**, under
**Connections**. API access is available on every plan; tokens are not metered.

When creating a token you set:

- **Name**: a label to identify where the token is used.
- **Expiration**: 7, 30, 60, or 90 days, a custom date, or no expiration.
- **Scope**: either full access, or restricted to a single action (read,
  translate, review, or manage), with translate and review optionally limited to
  specific BCP-47 languages.

An API token can move content but cannot approve it. A `kapi push` made with an
API token stores its content and records no approval, of a source or of a translation,
whatever the token's scope. A person approves with their own sign-in, in the
web app or by a push from their machine (see
[Which decisions count](/connect/troubleshooting#which-decisions-count)).

Buying credits, changing the plan and reading invoices take the owner's own
sign-in, or a token of the owner's with full access.

A token works only in the workspace it was created in. In any other
workspace, including one you belong to, requests made with it return not found.
The workspace list it gets has only its own workspace. To reach several
workspaces from one machine, create a token in each.

The token value is shown once, at creation, so copy it then. Deleting a token
revokes access at once for anything using it. From the command line,
`kapi auth token create`, `list` and `delete` do the same (see
[`kapi auth`](/connect/commands#auth)).

## Governance controls {#governance-controls}

For stricter access separation, owners and admins set the governance controls.
Select **Edit governance** under **People** in **Settings**:

- **Separation of duties**: whether a person may approve their own work. Set
  it to off, warn (record a warning but allow it), or block (reject an approval
  of content the approver wrote). It covers approving a translation block by
  block, over a selection, and through **Approve everything passing**, where a
  translation it blocks is left pending and counted. A translation written by hand on
  a laptop, with `kapi apply` or in Kapi Desktop, counts as the work of the
  person who first pushes it. So does any other translation a push brings in
  that the workspace did not hold before, unless the push records that an
  agent wrote it or a run produced it. The rule applies to an approval of it
  in that push or any later one, as in the web app. A translation an agent
  wrote or a run produced, on a laptop or on the server, was directed by the
  member who pushed it or started the run. That member may review it. With the
  setting off, or when they are the only member who can review, their approval
  counts. In a team under warn or block, their approval is recorded as a
  self-review, and another reviewer has to approve it. When the latest change of a
  translation has no author, as with one a connector brought in, anyone with review
  permission can approve it. In context review, a term or rule an agent or a tool wrote
  follows the same rule. A term or rule you wrote yourself needs another
  person, and a term from a repository counts as written by whoever pushed it.
  If you own the workspace and nobody else can approve it, your own term or rule
  takes effect when you save or push it. An agent's suggestion still waits for
  you.
  See [who can keep a term](/server/terminology#who-can-keep-a-term).
- **Teams**: group members so they can be granted project roles in bulk.
- **Deny rules**: a rule takes permissions away from a user, a workspace role or a
  team, in one project or in the whole workspace, and always overrides what they
  were given. It applies to the people it lists and nobody else. An admin who may not
  translate in one project can still invite somebody to the workspace who may. When
  the rule holds in the whole workspace, that admin gives no role that may translate.
  To stop an admin from adding people at all, take `manage_members` from them in the
  whole workspace. An owner or admin makes a rule for people whose role they could
  change, and removes one when the people it binds then hold no more than they do.
  Only an owner makes a rule that binds an owner, or adds an owner to a team that has
  a rule.
- **Workspace role overrides**: tune the default permissions of a workspace
  role when the built-in defaults do not fit. You change a role that holds no more
  than you do, before and after the change. Only an owner changes the owner's
  role, and it always keeps `manage_members`. An empty list restores the built-in
  permissions.

An owner can always see and remove the deny rules and change the role overrides,
also when a rule binds them. It takes their own sign-in, or an API token with full
access.

## Next steps {#next-steps}

- [Workspaces](/server/workspaces): the workspace concept and settings.
- [Review](/server/review): where a reviewer decides, and what a correction
  made there becomes.
- [Billing and credits](/server/billing-and-credits): plans, custodian seats,
  and AI credits.

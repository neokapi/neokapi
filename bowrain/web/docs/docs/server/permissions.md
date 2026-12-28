---
title: Permissions
description: Reference for workspace admins. Every permission and which role has it, API tokens, teams, deny rules, and the limits on what one member can give another.
sidebar_position: 11
keywords: [permissions, role templates, api token, deny rules, teams, role overrides, editor, scope, bowrain]
---

# Permissions

Reference for people who administer a workspace. To invite somebody and pick a role, see
[Members and roles](/server/members-and-roles).

## What each permission covers {#permissions}

**Project Admin** has every permission. The table lists the other roles.

| Permission | It allows | Other roles |
| --- | --- | --- |
| View content | Reading the project | All |
| Edit source | Editing the original | Developer |
| Translate | Writing a translation, asking for a new draft, and starting a [run](/server/runs) | Translator, Reviewer, Editor, Developer |
| Review | Approving and rejecting | Reviewer, Editor |
| Manage terminology | Terms. Somebody with it is an [editor](/server/members-and-roles#editors) and takes a [seat](/server/billing-and-credits#editors) | Editor |
| Manage voice | Voice profiles and rules. The same applies | Editor |
| Manage content memory | Approved wording | |
| Run flows | Running a flow from an assistant or the API | Developer |
| Manage files | Adding and removing files | Developer |
| Manage streams | Streams | Developer |
| Manage connectors | Connectors | Developer |
| Manage automation | Automation rules | Developer |
| Manage assets | Adding and removing images and other media files | |
| Manage members | Who works on the project | |
| Manage project | The project's settings, published texts, and turning drafting on in a preview | |
| Read the audit log | The [audit log](/server/security-and-privacy#the-audit-log) | |
| Roll back changes | Setting content back to an earlier value | |

<details>
<summary>Names in the API</summary>

| Permission | Name |
| --- | --- |
| View content | `view_content` |
| Edit source | `edit_source` |
| Translate | `translate` |
| Review | `review` |
| Manage terminology | `manage_terms` |
| Manage voice | `manage_voice` |
| Manage content memory | `manage_memory` |
| Run flows | `run_flows` |
| Manage files | `manage_files` |
| Manage streams | `manage_streams` |
| Manage connectors | `manage_connectors` |
| Manage automation | `manage_automation` |
| Manage assets | `manage_assets` |
| Manage members | `manage_members` |
| Manage project | `manage_project` |
| Read the audit log | `audit_read` |
| Roll back changes | `rollback_changes` |

</details>

### In a document {#in-a-document}

| To do this in a [document](/server/documents) | You need |
| --- | --- |
| Read it, and read and add notes | View content |
| Write a translation, fix a finding in one, or ask for a new draft | Translate |
| Approve or reject a translation, or suggest a change to the original | Review |
| Edit the original, or fix a finding in it | Edit source |
| Delete a note somebody else wrote | Manage project |

A text marked **Restricted** can be changed only by its owner and by the reviewers of its
language. One marked **Published** can be changed only by somebody who manages the
project.

### What somebody without access can see {#who-can-read}

- Lists that cover the workspace include only projects whose content you may view. A
  change to the terms is listed for those who may view every project it concerns.
- An open page follows a change to your access within 30 seconds, and ends within 30
  seconds of a sign-out.
- **One exception.** The [content memory](/server/translation-memory#one-memory) belongs
  to the workspace. A run can recycle a translation from a project you may not view. To
  keep a project's wording to its members, give it a workspace of its own.

### Voice profiles {#voice-permission}

A voice profile belongs to the whole workspace. To change one, somebody needs **Manage
voice** without a limit in every project. Everybody else suggests the change, and the page
shows that before they save.

## Change a role, or make one {#project-role-templates}

Select **Edit roles** under **People** in **Settings**. You can change the permissions of
a built-in role but not delete it. Your own roles can be deleted once no project member
and no team has them.

You can change what a role gives when you have it yourself, before and after the change, in
the workspace and in every project that uses it.

## API tokens {#api-tokens}

A token lets a pipeline or a script use Bowrain. An owner or admin creates it under
**API tokens** on **Connections** in **Settings**, on every plan.

| Setting | Choices |
| --- | --- |
| **Name** | Where the token is used |
| **Expiration** | 7, 30, 60 or 90 days, a date, or none |
| **Scope** | Full access, or one of read, translate, review and manage. Translate and review can be limited to languages |

- **Copy it at once.** Its value is shown only when you create it.
- **It works in one workspace.** Requests to another one return *not found*, also when
  you belong to it.
- **It cannot approve.** A `kapi push` with a token stores content and records no
  approval, whatever its scope. A person approves with their own sign-in. See
  [Which decisions count](/connect/troubleshooting#which-decisions-count).
- **It cannot pay**, unless it is the owner's own token with full access. That covers
  credits, the plan and invoices.
- **It gives no more than its scope.** A token limited to a language or a part of the
  content gives nobody a workspace role or an invitation.

Deleting a token stops it at once. In a terminal, use
[`kapi auth token`](/connect/commands#auth).

## Finer control {#finer-control}

Under **Edit governance**, for a workspace that needs it:

| Control | What it does |
| --- | --- |
| **Teams** | Give several members a role in a project at once |
| **Deny rules** | Take permissions from a person, a workspace role or a team, in one project or in the workspace. A deny rule always wins |
| **Workspace role overrides** | Change what a workspace role may do. An empty list restores the built-in permissions |

### Deny rules {#deny-rules}

- A rule applies to the people it lists and nobody else. An admin who may not translate in
  one project can still invite somebody who may. If the rule applies to the whole
  workspace, that admin gives no role that may translate.
- To stop an admin from adding people, take **Manage members** from them in the whole
  workspace.
- A deny rule on **View content** hides the project's text, translations, notes, history
  and scores.
- An owner or admin makes a rule for people whose role they could change, and removes one
  when those people then have no more than they do. Only an owner makes a rule that binds
  an owner, or adds an owner to a team that has a rule.

### Owners {#owners}

Only an owner changes the owner's role, and it always keeps **Manage members**. An owner
can always see and remove deny rules and change role overrides, also when a rule binds
them. That takes their own sign-in, or a token with full access.

### Suspended editors {#suspended-editors}

On Free, only the owner can change the voice and the terms. Other people keep a role that has
these permissions, and Bowrain rejects their changes until the workspace is on Team again. Each
rejected change adds an `authz.denied` entry with the effect `suspend` to the audit log.

## What you can give others {#what-you-can-give}

You give only what you have: the permissions, the languages and the part of the content.
This also applies when you change or remove a member, or change a team that has a role in
the project. A workspace owner or admin can give every role, unless a deny rule takes a
permission from them.

A term without a brand, product or channel applies to the whole project, so only somebody
without a limit decides it.

## Related {#related}

- [Members and roles](/server/members-and-roles)
- [Security and privacy](/server/security-and-privacy): sign-in and the audit log
- [Review rules](/server/review-rules)

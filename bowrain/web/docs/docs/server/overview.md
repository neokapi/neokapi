---
sidebar_position: 1
title: Overview
description: Bowrain Server is where a team's content and its context live. It reads content through connectors, drafts and checks it, and gives people and agents the same voice, terms and decisions.
---

# Bowrain Server

Bowrain Server stores a team's content and its context. It reads content through
[connectors](/server/connectors), from content platforms, design tools and
repositories. It drafts and checks each text against the voice and terms that apply
to it, and gives people and agents the same voice, terms and decisions, with their
history.

## What the server adds {#what-the-server-adds}

Beyond a single source system or a single local checkout, the server adds:

- **Shared context**: one voice, one set of terms and one content memory for the
  whole workspace, with a history of who decided what
- **Review**: what waits for a person in each project, and what each language can
  ship as
- **Multi-user editing**: people work in the web or desktop editor; changes
  are sent to every connected client
- **Connectors**: every route in, from content platforms and design tools to
  repositories and a developer's checkout
- **Server-side automation**: event-driven rules run flows and send
  notifications when new content is imported or a language's ship-gate result changes
- **Workspace access control**: role-based membership (owner, admin, member,
  viewer) across multiple workspaces, with access limited to a language or a part
  of the content

## Workspaces {#workspaces}

Each workspace is an isolated environment with its own projects, members,
profiles, terms and content memory. One Bowrain Server can host any number of
workspaces. For example:

| Workspace | Projects | Members |
| --- | --- | --- |
| `acme` | Website, Mobile App | alice, bob, carol |
| `contoso` | Documentation | dave, eve |

## When to run a server {#when-to-run-a-server}

Deploy Bowrain Server when more than one checkout needs the same context graph:

- several people work on the same project;
- content is spread across systems;
- terms and memory should build up across projects.

For one person working on files in one checkout, the
[kapi toolchain](/getting-started/kapi-vs-bowrain) stores the same graph with no
server.

## Deployment {#deployment}

See [Installation](/server/installation) for Docker and native binary setup, and
[Self-hosting](/server/self-hosting) for production configuration with TLS,
persistent storage, and backups.

## Next Steps {#next-steps}

- [Installation](/server/installation)
- [Configuration](/server/configuration)
- [Workspaces](/server/workspaces)
- [Connectors](/server/connectors)
- [Automation](/server/automation)

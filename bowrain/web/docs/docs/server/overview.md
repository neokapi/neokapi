---
sidebar_position: 1
title: Run your own server
sidebar_label: Run your own server
description: Who needs a Bowrain server of their own, what one consists of, and how to try it on one machine before you set it up for real.
---

import { SwimlaneDiagram } from "@neokapi/docs-shared";

# Run your own server

Run Bowrain on your own machines when your content has to stay on
infrastructure you control. Otherwise use
[Bowrain Cloud](https://bowrain.cloud), which runs the same server for you.

This page shows what a server consists of, and starts one on your own machine
to try. For real use, go to
[Set up a server for production](/server/self-hosting).

## Do you need a server? {#when-to-run-a-server}

| Your situation | What you need |
| --- | --- |
| Several people work on the same content | A server |
| Your content is in several systems | A server |
| Voice, terms and content memory apply to several projects | A server |
| One person works on files in one folder | [kapi alone](/getting-started/kapi-vs-bowrain). It keeps the same context, with no server |

<span id="workspaces"></span>One server can
have any number of
[workspaces](/server/workspaces). Each has its own projects, members, voice,
terms and content memory, kept apart from every other workspace.

## What a server consists of {#deployment}

<span id="what-the-server-adds"></span>

| Part | What it does |
| --- | --- |
| `bowrain-server` | Answers the apps, kapi and agents, and signs people in |
| `bowrain-worker` | Applies each push, and drafts and checks in a run |
| `bowrain-web` | Serves the web app |
| PostgreSQL | Stores the content, the context and the people. No other database works |
| A job queue | Passes work from the server to the worker: Amazon SQS, or a compatible queue such as ElasticMQ |
| Redis | Passes events between the two, and stores sessions |
| File storage | A folder both share, or an S3 bucket |
| An identity provider | Signs people in through OpenID Connect, for example Keycloak |
| A mail server | Sends invitations and notifications |
| An AI provider | Drafts and checks, with your own key |

<SwimlaneDiagram
  actors={[
    { label: "You", sub: "kapi · browser · desktop", role: "io" },
    { label: "bowrain-server", sub: "accepts the work", role: "translate" },
    { label: "bowrain-worker", sub: "does the work", role: "qa" },
  ]}
  messages={[
    { from: 0, to: 1, label: "push" },
    { from: 1, to: 2, label: "a job", detail: "through the job queue" },
    { from: 2, to: 2, label: "store, draft and check", detail: "PostgreSQL · file storage · AI provider" },
    { from: 2, to: 1, label: "events", detail: "through Redis" },
    { from: 1, to: 0, label: "progress" },
  ]}
  caption="The server accepts a push and passes it to the worker. The worker stores it and drafts, and you see the progress."
/>

## Try it on one machine {#one-command-local-stack}

You need Docker with Compose. The first start builds the images, which takes a
few minutes.

```bash
git clone https://github.com/neokapi/neokapi.git
cd neokapi
docker compose -f bowrain/compose.full.yaml --profile web up -d --build
```

| Open | To |
| --- | --- |
| `http://localhost:8080` | Create an account and use Bowrain |
| `http://localhost:8025` | Read the emails it sends. None leaves your machine |
| `http://localhost:8180` | Change the sign-in, as `admin` with the password `admin` |

Drafts come from `demo`, a built-in provider that needs no key
and no network. For real drafts, copy `bowrain/.env.example` to
`bowrain/.env`, name your provider and its key there, and run
the last command again.

To remove the server and everything in it:

```bash
docker compose -f bowrain/compose.full.yaml --profile web down -v
```

:::warning
This stack is for trying Bowrain only. Its passwords are public in the
repository, and it has no TLS.
:::

## Without Docker {#building-the-binaries}

The [releases](https://github.com/neokapi/neokapi/releases)
contain kapi and the desktop app, and no server. Build the
server and the worker with Go:

```bash
git clone https://github.com/neokapi/neokapi.git
cd neokapi
make -C bowrain build-server build-worker
```

You provide PostgreSQL, the job queue and Redis. Put every
[setting](/server/configuration) in one file that both services read, such as
`/etc/bowrain/bowrain.env`, and let only their user read it.

<span id="systemd-service"></span>With systemd, this is
`/etc/systemd/system/bowrain-server.service`. The worker needs a unit of its own
that starts `bowrain-worker`.

```ini
[Unit]
Description=Bowrain Server
After=network.target

[Service]
User=bowrain
EnvironmentFile=/etc/bowrain/bowrain.env
ExecStart=/usr/local/bin/bowrain-server
Restart=on-failure
RestartSec=5s

[Install]
WantedBy=multi-user.target
```

<span id="health-check"></span>The server creates its tables when it first
starts. `curl http://localhost:8080/api/v1/health` then returns
`"status":"ok"`.

## Next {#next-steps}

- <span id="self-hosting-from-published-images"></span>[Set up a server for production](/server/self-hosting):
  secrets, <span id="oidc-provider-setup"></span>sign-in, TLS and storage
- [Back up and update](/server/backup-and-update)
- [Server settings](/server/configuration), with the defaults
- [Your first document](/quickstart), once somebody can sign in

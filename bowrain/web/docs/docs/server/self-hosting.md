---
title: Self-Hosting
sidebar_position: 12
description: Run your own Bowrain instance with Docker, the cooperating services a self-hosted deployment needs and how they fit together.
---

import { SwimlaneDiagram } from "@neokapi/docs-shared";

# Self-Hosting

Run your own Bowrain instance with Docker, on infrastructure you control. A
deployment is a set of cooperating services:

- **bowrain-server**: the REST + gRPC API.
- **bowrain-worker**: the async worker; ingests pushes and runs the drafting
  jobs a run enqueues against an upstream AI provider.
- **PostgreSQL**: the authoritative store (projects, blocks, workspaces, users,
  jobs). The server requires PostgreSQL; there is no SQLite or file backend.
- A **job queue** (Amazon SQS, or an SQS-compatible broker such as ElasticMQ)
  and a **Redis** instance for the event bus (Redis Streams), shared by the
  server and worker. Push processing is asynchronous: the server enqueues, the
  worker ingests and drafts.
- **Blob storage** for in-flight push payloads: a local directory shared by
  the server and worker, or an S3 bucket (an S3-compatible gateway for a local stack).
- **bowrain-web**: the static web UI, served as its own container.
- An **OIDC identity provider** (for example Keycloak) and an **SMTP** sender.

A reverse proxy routes `/api` + gRPC to the server and everything else to the web UI.

<SwimlaneDiagram
  actors={[
    { label: "Client", sub: "kapi · browser · desktop", role: "io" },
    { label: "bowrain-server", sub: "REST + gRPC", role: "translate" },
    { label: "bowrain-worker", sub: "async jobs", role: "qa" },
  ]}
  messages={[
    { from: 0, to: 1, label: "push", detail: "through the reverse proxy" },
    { from: 1, to: 2, label: "enqueue the job", detail: "SQS or ElasticMQ" },
    { from: 2, to: 2, label: "ingest and draft", detail: "PostgreSQL · blob storage · AI provider" },
    { from: 2, to: 1, label: "events", detail: "Redis Streams" },
    { from: 1, to: 0, label: "live progress" },
  ]}
  caption="The server accepts a push and enqueues it; the worker ingests and drafts, and events flow back to the clients."
/>

## Quick Start {#quick-start}

The repository ships a complete reference stack at
[`bowrain/deploy/docker/compose.yaml`](https://github.com/neokapi/neokapi/blob/main/bowrain/deploy/docker/compose.yaml):
Traefik, PostgreSQL, ElasticMQ (SQS-compatible job queue), Redis, the server,
the worker, and the web UI, all from published images. Copy it together with
its sibling `traefik.yml`, set the required values, then start it:

```bash
docker compose -f deploy/docker/compose.yaml up -d
```

The stack requires an external OIDC provider (see
[OIDC Provider Setup](#oidc-provider-setup)). At minimum, provide:

```bash
POSTGRES_PASSWORD=...                          # database password
BOWRAIN_JWT_SECRET=$(openssl rand -base64 32)  # JWT signing secret
BOWRAIN_OIDC_ISSUER_URL=...                    # your realm's issuer URL
BOWRAIN_OIDC_CLIENT_SECRET=...                 # the bowrain client's secret
BOWRAIN_APP_PUBLIC_URL=https://bowrain.example # the URL browsers use to reach Bowrain; links in emails start with it
# Drafting runs in the worker; configure an upstream AI provider:
BOWRAIN_PLATFORM_PROVIDER=gemini               # or bedrock / openai / anthropic / ollama
BOWRAIN_PLATFORM_API_KEY=...                   # provider API key
```

Once up, the web UI is served through the proxy on port 80; new users self-register
through your OIDC provider.

Bowrain sends no emails until you name a mail server. Set `BOWRAIN_SMTP_HOST` and
`BOWRAIN_SMTP_FROM`, with a username and password if your mail server asks for
them. Until then an invitation is a link you copy from **People** in
**Settings**. See [Email](/server/configuration#email).

:::tip
For a one-command local stack that also bundles Keycloak, an S3-compatible gateway and Mailpit,
with no OIDC setup and an offline AI provider by default, see the
[Installation guide](/server/installation).
:::

## Environment Variables {#environment-variables}

### Server (`bowrain-server`) {#server-bowrain-server}

| Variable                     | Default   | Description                                                      |
| ---------------------------- | --------- | ---------------------------------------------------------------- |
| `BOWRAIN_DATABASE_URL`       |           | PostgreSQL connection string (`postgres://…`), **required**      |
| `BOWRAIN_JWT_SECRET`         |           | JWT signing secret, required for auth                            |
| `BOWRAIN_OIDC_ISSUER_URL`    |           | OIDC issuer URL (internal, reachable from the server)            |
| `BOWRAIN_OIDC_PUBLIC_URL`    |           | Browser-facing URL of the identity provider, if it differs from the issuer URL |
| `BOWRAIN_APP_PUBLIC_URL`     |           | The URL browsers use to reach Bowrain; sets the CORS and WebSocket origin allowlists, and links in emails start with it. Without it, no emails that need a link are sent |
| `BOWRAIN_FORCE_SECURE_COOKIES` | `true`  | Marks session cookies `Secure` regardless of the request scheme  |
| `BOWRAIN_OIDC_CLIENT_ID`     | `bowrain` | OIDC client ID                                                   |
| `BOWRAIN_OIDC_CLIENT_SECRET` |           | OIDC client secret                                               |
| `BOWRAIN_QUEUE_BACKEND`      |           | `sqs` selects the SQS job-queue backend                          |
| `SQS_ENDPOINT`               |           | SQS endpoint override for ElasticMQ/LocalStack; empty on AWS     |
| `BOWRAIN_EVENT_BACKEND`      |           | `redis` runs the event bus on Redis Streams                      |
| `BOWRAIN_REDIS_URL`          |           | Redis URL (event bus, caching, session state)                    |
| `BLOB_STORAGE_BACKEND`       | `local`   | `local` or `s3` for in-flight push payloads                      |
| `BLOB_STORAGE_LOCAL_DIR`     |           | Local blob directory (shared with the worker)                    |
| `S3_BLOB_BUCKET`             |           | Bucket for the `s3` backend (setting it selects `s3`)            |
| `BOWRAIN_SMTP_HOST`          |           | SMTP server `host:port` for transactional emails                 |
| `BOWRAIN_SMTP_FROM`          |           | Sender email address for transactional emails                    |
| `BOWRAIN_PORT`               | `8080`    | HTTP port to listen on                                           |
| `BOWRAIN_HOST`               | `0.0.0.0` | Address to bind to                                              |

### Worker (`bowrain-worker`) {#worker-bowrain-worker}

| Variable                    | Description                                                                                          |
| --------------------------- | ---------------------------------------------------------------------------------------------------- |
| `BOWRAIN_DATABASE_URL`      | Same PostgreSQL connection string as the server                                                      |
| `BOWRAIN_QUEUE_BACKEND` / `SQS_ENDPOINT` | Same job-queue selection as the server (the two must agree on the broker)               |
| `BOWRAIN_EVENT_BACKEND` / `BOWRAIN_REDIS_URL` | Same event-bus selection as the server                                             |
| `LOCAL_BLOB_DIR`            | Local blob directory; must point at the same shared volume as the server's `BLOB_STORAGE_LOCAL_DIR` |
| `BOWRAIN_PLATFORM_PROVIDER` | AI provider for platform jobs: `bedrock`, `gemini`, `openai`, `anthropic`, `ollama`, or `demo` (offline) |
| `BOWRAIN_PLATFORM_API_KEY`  | Provider API key (or a provider-specific variable such as `GEMINI_API_KEY`)                          |
| `BOWRAIN_PLATFORM_MODEL`    | Default model for the provider                                                                       |

The complete reference, including the S3 endpoint variables for MinIO, is on
the [Configuration](/server/configuration) page.

## OIDC Provider Setup {#oidc-provider-setup}

Any OIDC-compliant identity provider works with bowrain-server (Keycloak, Auth0,
Okta, Google, Azure AD, Dex, and others). The server uses standard OIDC
discovery to resolve authorization and token endpoints automatically.

### Keycloak (Recommended) {#keycloak-recommended}

Keycloak provides self-registration, email verification, social login federation,
and fine-grained access control out of the box.

Key configuration for the Keycloak client:

- **Client ID**: `bowrain`
- **Client protocol**: `openid-connect`
- **Access Type**: `confidential` (with client secret)
- **Standard Flow Enabled**: `true` (authorization code flow)
- **Valid Redirect URIs**: `https://your-domain.com/api/v1/auth/callback`
- **Web Origins**: `https://your-domain.com`

Enable self-registration in the realm settings to allow new users to create
accounts. Configure SMTP in the realm for email verification.

The `ghcr.io/neokapi/bowrain-keycloak` image is the official Keycloak image with
the Bowrain login theme and two realms already set up: `bowrain` for users and
`bowrain-admin` for the control plane. It imports both realms on first start
and reads these settings from its environment:

| Variable | Default | Sets |
| --- | --- | --- |
| `OIDC_CLIENT_SECRET` | `bowrain-secret` | Secret of the `bowrain` client; match `BOWRAIN_OIDC_CLIENT_SECRET` |
| `BOWRAIN_SVC_CLIENT_SECRET` | random | Secret of the `bowrain-svc` service account the server uses for email changes |
| `BOWRAIN_ADMIN_INITIAL_PASSWORD` | random | Password of the `admin@bowrain.cloud` control-plane user |
| `KC_SMTP_HOST`, `KC_SMTP_PORT` | `mailpit`, `1025` | Mail relay for both realms |
| `KC_SMTP_FROM` | `noreply@bowrain.cloud` | Sender address |
| `KC_SMTP_SSL`, `KC_SMTP_STARTTLS` | `false` | Transport security |
| `KC_SMTP_AUTH`, `KC_SMTP_USERNAME`, `KC_SMTP_PASSWORD` | `false`, empty | Relay sign-in; set `KC_SMTP_AUTH=true` with the other two |

Keycloak applies them only when it first imports a realm. To change one later,
edit the realm in the Keycloak admin console.

### Other Providers {#other-providers}

For other OIDC providers, create an OAuth2/OIDC application with:

- **Redirect URI**: `https://your-domain.com/api/v1/auth/callback`
- **Scopes**: `openid profile email`
- **Grant type**: Authorization code flow

Set `BOWRAIN_OIDC_ISSUER_URL` to the provider's issuer URL (found in the
`.well-known/openid-configuration` endpoint).

## Production Tips {#production-tips}

### JWT Secret {#jwt-secret}

Generate a strong random secret for `BOWRAIN_JWT_SECRET`:

```bash
openssl rand -base64 32
```

Never use the default development secret in production.

### Persistent Storage {#persistent-storage}

Two volumes hold durable state. Back both with named volumes or bind mounts so
they survive container restarts:

- **PostgreSQL**: the authoritative store, in `postgres-data`
  (`/var/lib/postgresql/data`).
- **Blob storage**: in-flight push payloads shared by the server and worker,
  in `blob-data` (`/data`) for the `local` backend, or an S3 bucket.

```yaml
volumes:
  - /opt/bowrain/postgres:/var/lib/postgresql/data # bind mount
  # or
  - postgres-data:/var/lib/postgresql/data # named volume
```

### Reverse Proxy {#reverse-proxy}

For production, put the stack behind a reverse proxy (Nginx, Caddy, Traefik) to
handle TLS termination. The reference compose uses Traefik; with another proxy,
route `/api` and gRPC (`/neokapi.*`) to bowrain-server and everything else to
bowrain-web. A minimal Nginx server block fronting Traefik (or the services):

```nginx
server {
    listen 443 ssl;
    server_name bowrain.example.com;

    ssl_certificate /etc/ssl/certs/bowrain.crt;
    ssl_certificate_key /etc/ssl/private/bowrain.key;

    location / {
        proxy_pass http://localhost:80;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

When using a reverse proxy, set `BOWRAIN_APP_PUBLIC_URL` and the OIDC client's
redirect URI to the public HTTPS URL. Set `BOWRAIN_OIDC_PUBLIC_URL` too if the
browser connects to your identity provider under a different name than the server
does.

Keep `BOWRAIN_FORCE_SECURE_COOKIES` at its default, `true`. TLS terminates at
the proxy, so without it the `Secure` flag would depend on the
`X-Forwarded-Proto` header above arriving on every request.

A server runs in production mode unless `BOWRAIN_ALLOW_INSECURE_DEV=1` is set,
so a self-hosted deployment gets the strict origin policy by default. Set that
flag only on a local development box, never on anything reachable from the
internet.

## Docker Image Tags {#docker-image-tags}

A deployment uses three images, `bowrain-server`, `bowrain-worker`, and
`bowrain-web`, published under `ghcr.io/neokapi/`:

| Tag      | Description |
| -------- | ----------- |
| `latest` | The last release, rebuilt each week so its base images include their security fixes |
| `X.Y.Z`  | A specific release (for example `0.5.0`), never changed after it ships |
| `main`   | The latest build of the main branch, which may change several times a day |

`latest` moves only with a release or with the weekly rebuild of that release.
To control when your deployment changes, pin a version instead.

If you ran `latest` before 2026-11-24, you ran builds of the main branch, not
a release. Your database already has main's migrations applied. Pin `main` or the
image digest you run now, and don't move to a release tag until a release
includes those migrations.

Pull a specific version (keep server, worker, and web on the same tag):

```bash
docker pull ghcr.io/neokapi/bowrain-server:0.5.0
docker pull ghcr.io/neokapi/bowrain-worker:0.5.0
docker pull ghcr.io/neokapi/bowrain-web:0.5.0
```

## Upgrading from 1.4.0 {#upgrading-from-1-4-0}

:::warning
Release 1.5.0 removes the terms and the voice profiles that 1.4.0 stored on the
server. Bowrain now keeps a record of every change to them and removes an entry
that has none, and 1.4.0 kept no such record. Expect to lose them all at the
first start. Content, translations and content memory stay.
:::

Save the terms before you upgrade, and add them again afterwards. The steps need
an [API token](/server/members-and-roles#api-tokens) with full access, created
by an owner of the workspace.

1. **Back up the database.** Release 1.4.0 doesn't start on a database that
   1.5.0 has opened, so [the backup](#backup) is the only way back.

2. **Save the terms of each workspace** while 1.4.0 still runs. The file holds the
   concepts and their terms, but not the relations between concepts. For a
   workspace whose address is `acme`:

   ```bash
   curl -fsS -H "Authorization: Bearer $TOKEN" -o acme-terms.json \
     https://bowrain.example.com/api/v1/acme/concepts/export/json
   ```

3. **Note your voice profiles.** Write down which projects and collections each
   one is bound to. If no checkout holds a profile, copy its text too.

4. **Upgrade the server, the worker and the web app together.** Set the tag of all
   three images to `1.5.0` and start the stack again.

5. **Add the terms again.** The workspace needs at least one project. The command
   removes the `revisions` field from the file first. With that field left in, the
   import reports every concept as deleted and adds none.

   ```bash
   jq 'del(.revisions) | {json_content: tojson}' acme-terms.json |
     curl -fsS -H "Authorization: Bearer $TOKEN" \
       -H "Content-Type: application/json" --data-binary @- \
       https://bowrain.example.com/api/v1/acme/concepts/import/json
   ```

   The answer counts the concepts in `imported` and lists the ones it left out in
   `conflicts`.

6. **Add the voice profiles again.** Push from a checkout that holds the profile,
   or enter it again under **Context**. Then bind it to the projects and
   collections you noted. A profile's id is now made from its name, so a
   script that uses the old id needs the new one.

The [release notes](https://github.com/neokapi/neokapi/releases) list what else
changes for the people and the scripts that use your server.

## Running an older version {#running-an-older-version}

The server and the worker fail to start against a database that a newer
release migrated. The error shows the database's schema version and the
newest version the binary supports. `bowrain-server --migrate-only` fails the
same way, before it migrates anything.

So a rollback across a schema migration does not start: the older version
rejects the database the newer one migrated. Fix such a deploy forward, with
a release that includes the migration, or restore the database from a backup
taken before the upgrade. Check the tag before you pull: `latest` points to the
last release, which can be older than a build from `main` you ran before.

## Backup & Restore {#backup--restore}

All authoritative data is stored in PostgreSQL; back it up with `pg_dump`. (The blob
store contains only in-flight push payloads; committed content is in PostgreSQL, so
the blob store does not need backing up.)

### Backup {#backup}

```bash
docker compose -f deploy/docker/compose.yaml exec -T postgres \
  pg_dump -U bowrain -Fc bowrain > bowrain-$(date +%Y%m%d).dump
```

### Restore {#restore}

```bash
docker compose -f deploy/docker/compose.yaml exec -T postgres \
  pg_restore -U bowrain -d bowrain --clean --if-exists < bowrain-YYYYMMDD.dump
```

### Scheduled Backups {#scheduled-backups}

Add a cron job for regular backups:

```bash
# Daily backup at 2 AM
0 2 * * * docker compose -f /opt/bowrain/deploy/docker/compose.yaml exec -T postgres pg_dump -U bowrain -Fc bowrain > /opt/backups/bowrain-$(date +\%Y\%m\%d).dump
```

## CLI Connection {#cli-connection}

Connect kapi to your self-hosted server:

```bash
kapi auth login --server https://bowrain.example.com
```

This starts a device authorization flow. Open the URL shown in your terminal,
authenticate with your identity provider, and the CLI receives a token
automatically.

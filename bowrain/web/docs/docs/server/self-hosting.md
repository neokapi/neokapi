---
title: Set up a server for production
sidebar_label: Set up for production
sidebar_position: 2
description: Set up your own Bowrain server for real use with Docker, from the secrets and the sign-in to TLS and file storage.
keywords: [self-host, self-hosting, install, docker, on-premises, own server, tls]
---

# Set up a server for production

These steps set up one server with Docker, from the images Bowrain publishes. To
try Bowrain first, [start it on one machine](/server/overview#one-command-local-stack).

You need:

- a machine with Docker and Compose, and a GitHub account that can read the
  Bowrain images. Without one,
  [build the binaries](/server/overview#building-the-binaries)
- an address for the server, such as `bowrain.example.com`, with a TLS
  certificate
- an [identity provider](#oidc-provider-setup), such as Keycloak
- a mail server, and a key for an AI provider

## Set it up {#quick-start}

1. **Get the two files** that describe the server, in a folder of their own:

   ```bash
   mkdir -p /opt/bowrain && cd /opt/bowrain
   curl -fLO https://raw.githubusercontent.com/neokapi/neokapi/main/bowrain/deploy/docker/compose.yaml
   curl -fLO https://raw.githubusercontent.com/neokapi/neokapi/main/bowrain/deploy/docker/traefik.yml
   ```

   Keep the folder's name. It is part of the names of the volumes
   that contain your data, so in a folder with another name the
   server starts empty. If you already run a server from another
   folder, keep using that one.

2. **Write `.env`** beside them, with the [values below](#environment-variables).
   Let only your own user read it.

3. **Register Bowrain** with your [identity provider](#oidc-provider-setup).

4. **Start it:**

   ```bash
   docker login ghcr.io
   docker compose up -d
   ```

5. **Put [TLS](#reverse-proxy) in front of it.**

6. **Check it.** `https://bowrain.example.com/api/v1/health` returns
   `"status":"ok"` and the version. `/api/v1/ready` lists each part and whether it
   is up.

7. **Sign in** and [create your first project](/quickstart).

Anybody your identity provider lets in can create a workspace. If the server is
only for your organization, close registration there.

### The values in .env {#environment-variables}

Make each secret once, and paste the result into the file. Never reuse one from
the development files in the repository.

| Value | What to give it |
| --- | --- |
| `BOWRAIN_VERSION` | A release, such as `1.5.0`. See [Image versions](/server/backup-and-update#docker-image-tags) |
| `BOWRAIN_APP_PUBLIC_URL` | The address people open, with `https://`. Links in emails start with it, and browsers may use the server from it |
| `POSTGRES_PASSWORD` | `openssl rand -hex 24`. Set it before the first start: PostgreSQL takes it only when it creates the database |
| <span id="jwt-secret"></span>`BOWRAIN_JWT_SECRET` | `openssl rand -base64 32`. It signs the sessions, so whoever has it can act as anybody |
| `BOWRAIN_SECRETS_KEY` | `openssl rand -base64 32`. It [encrypts the stored keys](#secrets-key) |
| `BOWRAIN_OIDC_ISSUER_URL` | The issuer address of your identity provider |
| `BOWRAIN_OIDC_CLIENT_ID`, `BOWRAIN_OIDC_CLIENT_SECRET` | The client you register there |
| `BOWRAIN_PLATFORM_PROVIDER`, `BOWRAIN_PLATFORM_API_KEY`, `BOWRAIN_PLATFORM_MODEL` | The AI provider that drafts, its key and the model. See [the providers](/server/configuration#worker-environment-variables) |
| `BOWRAIN_SMTP_HOST`, `BOWRAIN_SMTP_FROM`, `BOWRAIN_SMTP_USERNAME`, `BOWRAIN_SMTP_PASSWORD` | Your mail server. Without it Bowrain sends [no emails](/server/configuration#email), and you pass on invitations as links |

For any other [setting](/server/configuration), write a `compose.override.yaml`
beside `compose.yaml`. Compose reads both. The [file storage](#persistent-storage)
below is an example.

## No plans and no limits {#workspace-plan}

Your server sells no plans. With the `compose.yaml` of the current release, every workspace
is on the plan Enterprise: as many editors, markets, brands and projects as you like, and no
AI credits to count. **Billing** shows the usage and has nothing to buy.

[`BOWRAIN_WORKSPACE_PLAN`](/server/configuration) sets this.

## The key for stored secrets {#secrets-key}

Set `BOWRAIN_SECRETS_KEY` so that connector secrets and AI keys are encrypted in
the database. The server and the worker need the same key.

**Keep a copy of the key** away from the server. Without it, nobody can read the
encrypted secrets.

| Situation | What to do |
| --- | --- |
| The server ran without a key until now | Set one and run `docker compose up -d`. Everything keeps working. What is stored already stays unencrypted until you save it again: remove each connector and add it again, and enter each AI key again |
| The key was changed or removed | Set the old key again and restart. Nothing is lost |
| The key is lost | Set a new one and restart. In **Settings**, under **Connections**, enter each AI key again. Then open each project there, and select **Enter it again** at the connectors that have stopped |

A connector stops when the server can't read its secret. The others go on. The server's
log has a line for each one that stopped, with its workspace.

## Sign-in {#oidc-provider-setup}

Any provider that supports OpenID Connect works, such as Keycloak, Auth0, Okta,
Google, Microsoft Entra ID or Dex. <span id="other-providers"></span>Register
Bowrain there as a confidential client:

| Setting | Value |
| --- | --- |
| Flow | Authorization code |
| Scopes | `openid profile email` |
| Address after sign-out | `https://bowrain.example.com/`, with the slash at the end, and `bowrain://auth/signed-out` for the desktop and phone apps |
| Redirect addresses | The three below |

- The web app: `https://bowrain.example.com/api/v1/auth/callback`
- The desktop and phone apps: `https://bowrain.example.com/api/v1/auth/desktop/callback`
- kapi: `https://bowrain.example.com/api/v1/auth/device/callback`

The provider must confirm email addresses. Bowrain finds an account by its email
address, so nobody can sign in with an address that is not verified. When the address
changes at the provider, the person keeps their account, because Bowrain also stores the
id that they have there.

### Keycloak {#keycloak-recommended}

The `ghcr.io/neokapi/bowrain-keycloak` image is Keycloak with Bowrain's sign-in
page and its clients. For its database and address, follow
[Keycloak's own guide](https://www.keycloak.org/server/configuration-production).

1. Before the first start, give it
   [its own settings](/server/configuration#keycloak-image), with your mail server.
   Everybody who registers gets an email to confirm their address.
2. In its admin console, open the `bowrain` client of the `bowrain` realm. Add your
   three redirect addresses under **Valid redirect URIs**.
3. Add `https://bowrain.example.com/`, with the slash, under **Valid post logout
   redirect URIs**. Without it, sign-out stops at `Invalid redirect uri`, and the
   browser stays signed in at Keycloak.

#### A Keycloak that already runs {#keycloak-already-running}

Keycloak reads Bowrain's realm only once, when it creates it. A realm made with
Bowrain 1.5.0 or earlier doesn't send the email that confirms an address, and
whoever registers there gets `email address is not verified`. Turn the email on
once. In the folder of your Keycloak's compose file, with your own service name and
admin account:

```bash
docker compose exec keycloak /opt/keycloak/bin/kcadm.sh \
  create authentication/register-required-action \
  --no-config --server http://localhost:8080 --realm master --user admin \
  -r bowrain -s providerId=VERIFY_EMAIL -s 'name=Verify Email'
```

Enter the admin's password when `Enter password:` appears. The message
`A Required Action Provider with given alias already exists` means that the email is
on already. People who registered before get theirs at their next sign-in.

## TLS and your own proxy {#reverse-proxy}

The server listens on port 80, without TLS. Put a proxy in front of it that has
your certificate, such as Nginx or Caddy. With the proxy on the same machine, add
two lines to `.env`:

```bash
# Only this machine can reach the port.
STACK_HTTP_PORT=127.0.0.1:8000
# Docker's own networks, through which your proxy reaches Bowrain.
BOWRAIN_TRUSTED_PROXIES=172.16.0.0/12
```

For requests from the addresses in `BOWRAIN_TRUSTED_PROXIES`, Bowrain takes the
visitor's address and `https` from the headers your proxy sets. **List only your own
proxy**, never `0.0.0.0/0`: anybody listed there can pretend to be any visitor.

If sign-in fails with `Invalid parameter: redirect_uri`, the value doesn't match
your proxy. Docker can use other addresses than these.
`docker network inspect bowrain_default` shows them.

For Nginx:

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 443 ssl;
    server_name bowrain.example.com;

    ssl_certificate     /etc/ssl/certs/bowrain.crt;
    ssl_certificate_key /etc/ssl/private/bowrain.key;

    client_max_body_size 1000m;

    location / {
        proxy_pass http://127.0.0.1:8000;
        proxy_http_version 1.1;
        proxy_set_header Host $http_host;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_buffering off;
        proxy_request_buffering off;
        proxy_read_timeout 1h;
    }
}
```

The `Upgrade` and `Connection` headers, `proxy_buffering` and
`proxy_read_timeout` keep the live parts of the app working: who else has a
document open, and the progress of a run. The body size and
`proxy_request_buffering` are for pictures, video and sound. Bowrain takes files
of up to 1 GB.

To use your proxy in place of the Traefik in `compose.yaml`, send these paths to
the server and everything else to the web app:

| Path | Goes to |
| --- | --- |
| `/api/`, `/mcp/`, `/.well-known/oauth-protected-resource`, `/neokapi.` (gRPC) | `bowrain-server:8080` |
| Everything else | `bowrain-web:80` |

Two settings protect a server that others can reach:

- Leave `BOWRAIN_FORCE_SECURE_COOKIES` at `true`, so that browsers send the
  session only over TLS.
- Never set `BOWRAIN_ALLOW_INSECURE_DEV`. It turns off these protections for
  local development.

If the server reaches your identity provider under another name than browsers
do, set `BOWRAIN_OIDC_PUBLIC_URL` to the name browsers use.

## Storage {#persistent-storage}

| What | Where | What it contains |
| --- | --- | --- |
| Database | The volume `postgres-data` | The content, the context, the people and the settings |
| File storage | The volume `blob-data`, or an S3 bucket | The pictures, video and sound of your files, and each push until the worker has applied it |

`docker compose down` keeps both volumes. `docker compose down -v` deletes them,
with everything in them.

You can use an S3 bucket in place of the volume. kapi then sends the files
straight to the bucket. Decide before your first push, because Bowrain does not
move files from one to the other. In `compose.override.yaml`:

```yaml
x-files: &files
  S3_BLOB_BUCKET: acme-bowrain
  AWS_REGION: eu-north-1
  AWS_ACCESS_KEY_ID: "..."
  AWS_SECRET_ACCESS_KEY: "..."

services:
  bowrain-server:
    environment: *files
  bowrain-worker:
    environment: *files
```

The key needs to list, read, write and delete in the bucket. For another store
than Amazon's, see [File storage](/server/configuration#blob-storage).

### Files that nothing uses any more {#unused-files}

This command counts the files in the file storage, by kind and month:

```bash
docker compose exec bowrain-worker bowrain-worker report-unused-files
```

| State | What it means |
| --- | --- |
| `used` | The content of a project, a scan or a running push refers to the file |
| `unused` | Nothing refers to it any more. An `earlier picture` is an earlier version of a picture, and a `part of a push` is from a push that has ended |
| `unknown` | Bowrain gives no file such a name |

The command changes nothing. Files from the last 7 days are left out, because a file is
stored before the database refers to it. With `--keys <file>`, the command also writes the
names of the unused and the unknown files to a new file in the container. Read it with
`docker compose exec bowrain-worker cat <file>`.

Don't delete these files by hand. A push can start to use a file again at any time, when
it has the same content.

## Next {#production-tips}

- [Back up and update](/server/backup-and-update):
  <span id="backup--restore"></span><span id="backup"></span>back up before you have
  real content, <span id="restore"></span>restore,
  <span id="scheduled-backups"></span>every night,
  <span id="docker-image-tags"></span>image versions,
  <span id="updating"></span>update,
  <span id="running-an-older-version"></span>and go back
- [A GitHub App of your own](/server/your-own-github-app), if people connect
  repositories
- [Server settings](/server/configuration), with the defaults
  <span id="server-bowrain-server"></span>of the server and
  <span id="worker-bowrain-worker"></span>of the worker
- <span id="cli-connection"></span>Connect kapi with
  `kapi auth login --server https://bowrain.example.com`, then
  [push your first files](/connect)

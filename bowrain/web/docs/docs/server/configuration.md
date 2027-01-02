---
sidebar_position: 5
title: Server settings
sidebar_label: Server settings
description: The settings of bowrain-server and bowrain-worker, with the default of each and what it does.
---

# Server settings

Look up a setting of **bowrain-server** or **bowrain-worker** here. To set up a
server step by step, start at
[Set up a server for production](/server/self-hosting).

<span id="precedence"></span><span id="server-environment-variables"></span>All
settings are environment variables. The server also takes some of them as
[flags](#command-line-flags). When both are set, the variable applies. "Both" means
that the server and the worker need the same value.

## Database, queue and events {#core}

<span id="storage"></span>

| Variable | Default | What it sets |
| --- | --- | --- |
| `BOWRAIN_DATABASE_URL` | _(required)_ | Both. The PostgreSQL address, which begins with `postgres://` or `postgresql://`. PostgreSQL needs no extension |
| `BOWRAIN_QUEUE_BACKEND` | _(empty)_ | Both. `sqs` for Amazon SQS or a compatible queue. Empty keeps the queue inside one process, for development only |
| `SQS_ENDPOINT` | _(empty)_ | Both. The address of a compatible queue such as ElasticMQ. Leave it empty on AWS |
| `BOWRAIN_SQS_QUEUE_PREFIX` | _(empty)_ | Both. Goes before the name of every queue |
| `BOWRAIN_EVENT_BACKEND` | _(empty)_ | Both. `redis` passes events between the server and the worker. Empty keeps them inside one process |
| `BOWRAIN_REDIS_URL` | _(empty)_ | Both. The Redis address, for events, sessions and caches |
| `BOWRAIN_REDIS_PASSWORD` | _(empty)_ | Both. Used in place of a password in the address |

## Server {#server}

| Variable | Default | What it sets |
| --- | --- | --- |
| `BOWRAIN_PORT` | `8080` | The port, for HTTP and gRPC |
| `BOWRAIN_HOST` | `0.0.0.0` | The address to listen on |
| `BOWRAIN_DATA_DIR` | _(empty)_ | A folder for temporary files |
| `BOWRAIN_MAX_PUSH_BYTES` | `256MB` | The most that one push may send. Give the value in bytes |
| `BOWRAIN_CONNECTOR_DELIVERY_MAX` | `4` | How many deliveries to repositories run at once |
| `BOWRAIN_CONNECTOR_DELIVERY_WORKSPACE_MAX` | `2` | How many of those one workspace may run |
| `BOWRAIN_WEB_UI_DIR` | _(empty)_ | A folder with a built web app, for development only |
| `BOWRAIN_LOG_FORMAT` | _(empty)_ | Both. `text` or `json` |
| `BOWRAIN_LOG_LEVEL` | _(empty)_ | Both. `debug`, `info`, `warn` or `error` |

## Sign-in and secrets {#authentication}

| Variable | Default | What it sets |
| --- | --- | --- |
| `BOWRAIN_JWT_SECRET` | _(required)_ | Signs the sessions |
| `BOWRAIN_SECRETS_KEY` | _(empty)_ | Both. Encrypts connector secrets and AI keys in the database. 32 bytes in base64. [Keep a copy of it](/server/self-hosting#secrets-key) |
| `BOWRAIN_OIDC_ISSUER_URL` | _(empty)_ | The identity provider, as the server reaches it |
| `BOWRAIN_OIDC_PUBLIC_URL` | _(empty)_ | The identity provider, as browsers reach it, if that differs. In Docker, the server often uses an internal name, such as `keycloak:8080` |
| `BOWRAIN_OIDC_CLIENT_ID` | _(empty)_ | The client you registered there |
| `BOWRAIN_OIDC_CLIENT_SECRET` | _(empty)_ | Its secret |
| `BOWRAIN_ALLOW_UNVERIFIED_EMAIL` | `false` | Accepts a sign-in with an email address the provider has not verified. Leave it off: Bowrain finds accounts by email address, so somebody could sign in to another person's account |
| `BOWRAIN_AUTH_PROVIDER` | `keycloak` | Set it to `cognito` for Amazon Cognito. Keep the default for every other provider |
| `BOWRAIN_PASSKEYS_ENABLED` | `false` | With Cognito, lets people manage their passkeys in Bowrain, and sign in with one on Bowrain's own page |
| `BOWRAIN_SIGNIN_PAGE` | `false` | With Cognito, [people sign up and sign in on a page of Bowrain](#sign-in-page), with a code by email. Also needs `BOWRAIN_SECRETS_KEY` |
| `BOWRAIN_SIGNIN_CODE_MINUTES` | `3` | How long such a code works, from 1 to 15. Set the app client's `AuthSessionValidity` to the same number |
| `BOWRAIN_COGNITO_EMAIL_CHANGE` | `false` | With Cognito, lets people [change their email address](/server/security-and-privacy#change-your-email-address). First set the user pool to keep the old address active until the new one is verified (`AttributesRequireVerificationBeforeUpdate`), because otherwise a person can sign in with neither until they enter the code. Also needs `BOWRAIN_SECRETS_KEY` |

With Keycloak, these let people change their email address in Bowrain, and delete their sign-in with
[their account](/server/security-and-privacy#delete-your-account):

| Variable | What it sets |
| --- | --- |
| `BOWRAIN_KEYCLOAK_ADMIN_URL` | Keycloak's admin address, best on the internal network |
| `BOWRAIN_KEYCLOAK_REALM` | The realm. The default is `bowrain` |
| `BOWRAIN_KEYCLOAK_ADMIN_CLIENT_ID`, `BOWRAIN_KEYCLOAK_ADMIN_CLIENT_SECRET` | A service account with the role `realm-management:manage-users`. From Keycloak 26.8.2 its client also needs the client scope `kc-admin-api` |

The admin control plane at `/api/admin/` signs people in on its own:

| Variable | What it sets |
| --- | --- |
| `BOWRAIN_ADMIN_OIDC_ISSUER_URL` | Its issuer. Without it, the control plane is off |
| `BOWRAIN_ADMIN_OIDC_CLIENT_ID`, `BOWRAIN_ADMIN_OIDC_CLIENT_SECRET` | Its client |

### The Keycloak image {#keycloak-image}

`ghcr.io/neokapi/bowrain-keycloak` has two realms: `bowrain` for people and
`bowrain-admin` for the control plane. It reads these values only when it first
creates the realms. Change them later in Keycloak's admin console.

| Variable | Default | What it sets |
| --- | --- | --- |
| `OIDC_CLIENT_SECRET` | `bowrain-secret` | The secret of the `bowrain` client. Change it, and give the server the same |
| `BOWRAIN_SVC_CLIENT_SECRET` | random | The secret of the `bowrain-svc` account, with which the server changes email addresses |
| `BOWRAIN_ADMIN_INITIAL_PASSWORD` | random | The password of `admin@bowrain.cloud` in the control plane |
| `KC_SMTP_HOST`, `KC_SMTP_PORT` | `mailpit`, `1025` | The mail server for both realms |
| `KC_SMTP_FROM` | an address at `bowrain.cloud` | The sender. Set your own |
| `KC_SMTP_SSL`, `KC_SMTP_STARTTLS` | `false` | How it connects to the mail server |
| `KC_SMTP_AUTH`, `KC_SMTP_USERNAME`, `KC_SMTP_PASSWORD` | `false`, empty | The account there. Set `KC_SMTP_AUTH=true` with the other two |

### A sign-in page with Cognito {#sign-in-page}

With `BOWRAIN_SIGNIN_PAGE`, people need no password. Without it, and with every other
provider, they sign in on the provider's own page. Set up Cognito first:

| Where | What it needs |
| --- | --- |
| User pool | The email address as the username, and self-service sign-up |
| User pool | `EMAIL_OTP` as an allowed first factor, and `WEB_AUTHN` for passkeys |
| App client | A client secret, and the flow `ALLOW_USER_AUTH` |

If a proxy outside your private network is in front of the server, also set
`BOWRAIN_TRUSTED_PROXIES`. Otherwise everybody behind it counts as one client in the
[limits](#rate-limiting).

## Addresses and cookies {#origins-and-cookies}

| Variable | Default | What it sets |
| --- | --- | --- |
| `BOWRAIN_APP_PUBLIC_URL` | _(empty)_ | The address people open. Links in emails start with it, and a page at this address may call the server from a browser |
| `BOWRAIN_PUBLIC_SITE_URL` | _(empty)_ | A website of yours. Its pages may read from the server whether the visitor is signed in, with the name, email address and picture. Every other address of the server stays closed to them |
| `BOWRAIN_TRUSTED_PROXIES` | _(empty)_ | Your own proxy, if its address is not a private one. The server takes the client's address and `https` from it. [Never list others](/server/self-hosting#reverse-proxy) |
| `BOWRAIN_FORCE_SECURE_COOKIES` | `true` | Browsers send the session only over TLS |
| `BOWRAIN_ALLOW_INSECURE_DEV` | `false` | Turns off the start-up checks and accepts pages from any `localhost` address. **Never set it on a server that others can reach** |

## Terms of service {#terms-of-service}

Set these if people have to accept your terms before they use the server. Without them, Bowrain
shows no terms.

| Variable | What it sets |
| --- | --- |
| `BOWRAIN_TERMS_URL` | The web address of your terms of service |
| `BOWRAIN_PRIVACY_URL` | The web address of your privacy policy |
| `BOWRAIN_TERMS_VERSION` | The version of the terms, such as their date. The server records it with the time when somebody accepts them |

Set all three, or the server does not start. New people accept the terms when they create their
account. Everybody else sees them once, before their workspace opens. Without an acceptance, nobody
can buy anything.

A new version does not ask people again. Tell them about a change yourself, as your terms describe.

## File storage {#blob-storage}

The server and the worker need the same storage. It contains the pictures, video
and sound of your files, and each push until the worker has applied it. Setting
`S3_BLOB_BUCKET` selects S3.

With a folder, one picture, video or sound can have at most 1 GB. A proxy in
front of the server needs [the same limit](/server/self-hosting#reverse-proxy).

| Variable | Default | What it sets |
| --- | --- | --- |
| `BLOB_STORAGE_BACKEND` | `local` | `local` for a folder, or `s3` |
| `BLOB_STORAGE_LOCAL_DIR` | `blobs` in `BOWRAIN_DATA_DIR`, or a temporary folder | The folder. The worker also accepts it as `LOCAL_BLOB_DIR` |
| `S3_BLOB_BUCKET` | _(empty)_ | The bucket |
| `S3_BLOB_PREFIX` | `blobs` | A folder inside the bucket |
| `AWS_REGION` | _(empty)_ | The region of the bucket, and of Bedrock |
| `S3_ENDPOINT` | _(empty)_ | The address of a store other than Amazon's |
| `S3_PUBLIC_ENDPOINT` | _(empty)_ | The same store as kapi reaches it, if that differs. kapi uploads to it directly |
| `S3_FORCE_PATH_STYLE` | _(empty)_ | `true` if that store needs the bucket's name in the path |

The access key comes from the usual AWS variables or the role of the machine.

## Email {#email}

Bowrain sends no emails without a sender and `BOWRAIN_APP_PUBLIC_URL`, the address
their links start with. Then nobody gets an invitation, a welcome, a request to
approve a change or a notice about work that stopped, and nobody can change their
email address. The log has a line for each email that was not sent. You can still
invite people: copy the link from **People** in **Settings**.

| Variable | What it sets |
| --- | --- |
| `BOWRAIN_SMTP_HOST` | The mail server, as `host:port` |
| `BOWRAIN_SMTP_FROM` | The sender's address |
| `BOWRAIN_SMTP_USERNAME`, `BOWRAIN_SMTP_PASSWORD` | The account, if the mail server needs one |
| `BOWRAIN_SMTP_USE_TLS` | `true` for TLS from the start, as on port 465. Otherwise the server uses STARTTLS if it can |
| `BOWRAIN_RESEND_API_KEY` | Sends through Resend instead, with the same sender |

## AI provider and worker {#worker-environment-variables}

The worker drafts in a run. The server drafts when somebody asks for it on the
Translate page. Give both the same provider.

| Variable | Default | What it sets |
| --- | --- | --- |
| `BOWRAIN_PLATFORM_PROVIDER` | _(empty)_ | Both. `openai`, `anthropic`, `gemini`, `azureopenai`, `bedrock`, `ollama`, or `demo` for sample output without a key |
| `BOWRAIN_PLATFORM_API_KEY` | _(empty)_ | Both. The provider's key. A variable of the provider's own, such as `OPENAI_API_KEY`, also works. Bedrock uses your AWS account |
| `BOWRAIN_PLATFORM_MODEL` | _(empty)_ | Both. The model. Without one, the server uses the default model of the provider, which a new version of Bowrain can change. For Azure OpenAI, set the name of your own deployment |
| `BOWRAIN_PLATFORM_BASE_URL` | _(empty)_ | Both. The provider's address, for Azure OpenAI or your own Ollama |
| `BOWRAIN_TRANSLATION_CONCURRENCY` | `16` | Worker. How many drafting jobs it runs at once |
| `BOWRAIN_EXTRACTION_CONCURRENCY` | `4` | Worker. How many files it reads at once |
| `BOWRAIN_WORKSPACE_SHARE` | `0.5` | Worker. The share of the running drafting jobs that one workspace may have while another one waits. `1` turns the limit off |
| `BOWRAIN_HEALTH_PORT` | `8081` | Worker. The port for `/healthz`, `/readyz` and `/metrics` |

The share counts the jobs on all workers. A workspace uses them all when nobody
else waits. A job over the share stays in the queue and starts a little later.

Bowrain sends the provider your blocks and the reviewers' notes as they are stored,
and removes nothing from them. A project whose `kapi.yaml` has a
[redaction policy](https://neokapi.github.io/framework/redaction#redaction-and-a-connected-project)
can't be pushed: kapi stops before it sends anything. A sync from GitHub or GitLab
[stops too](/server/connectors/github#redaction-rules). The policy does not cover
content from other connectors, or what a reviewer writes in a note.

## Content delivery {#content-delivery}

These are settings of the worker. They turn on
[content delivery](/server/content-delivery), which needs `BOWRAIN_EVENT_BACKEND`.

| Variable | What it sets |
| --- | --- |
| `CONTENT_DELIVERY_BUCKET` | The S3 bucket for the published files. Without it, nothing is published |
| `CONTENT_DELIVERY_BASE_URL` | The public address of the bucket, such as `https://cdn.example.com` |
| `CONTENT_DELIVERY_DISTRIBUTION_ID` | The CloudFront distribution in front of it. Bowrain clears its cache after each change |
| `CONTENT_DELIVERY_S3_ENDPOINT` | The address of a store other than Amazon's |

## GitHub App {#github-app}

`GITHUB_APP_ID`, `GITHUB_APP_PRIVATE_KEY`, `GITHUB_APP_WEBHOOK_SECRET`,
`GITHUB_APP_CLIENT_ID`, `GITHUB_APP_CLIENT_SECRET` and `GITHUB_API_URL` are
explained in [A GitHub App of your own](/server/your-own-github-app).

## Audit log and monitoring {#billing-analytics-audit}

| Variable | Default | What it sets |
| --- | --- | --- |
| `BOWRAIN_AUDIT_RETENTION_DAYS` | `0`: keep everything | Deletes entries of the audit log after this many days. After an upgrade to 1.5, push every project once before you set or shorten it: the first push reads the log to find corrections made on the server |
| `BOWRAIN_AUDIT_SIEM_WEBHOOK_URL` | _(empty)_ | Sends every audit event to this address too, as NDJSON |
| `BOWRAIN_METRICS_TOKEN` | _(empty)_ | Both. The token a request for `/metrics` must have. Without it, only addresses on your own network may read them |
| `BOWRAIN_WORKER_HEALTH_URL` | _(empty)_ | The worker's address, so the control plane shows its state |
| `SENTRY_DSN`, `SENTRY_ENVIRONMENT`, `SENTRY_TRACES_SAMPLE_RATE` | _(empty)_ | Both. Error reports to Sentry |
| `POSTHOG_API_KEY`, `POSTHOG_HOST` | _(empty)_ | Both. Usage data to PostHog, only about [people who said yes](/server/security-and-privacy#analytics). Without a key, Bowrain sends none and doesn't ask |
| `BOWRAIN_WORKSPACE_PLAN` | _(empty)_; `enterprise` in `compose.yaml` | The plan of every workspace on a server that sells no plans. `enterprise`, without limits, is the only value. The server moves all workspaces to it when it starts, except those with a subscription in Stripe. Empty puts each workspace into a trial of Team. Only the first workspace of an account gets AI credits with it. The trial has no end on a server that takes no payment. The server doesn't start when a Stripe key is set as well |
| `STRIPE_SECRET_KEY`, `STRIPE_WEBHOOK_SECRET` | _(empty)_ | Billing with Stripe, in an account with Managed Payments. Your own server needs neither. The server reads the prices of the plans and of the credits from the account. The keys alone sell nothing: an administrator opens payment on the **Platform** page of the control plane |
| `STRIPE_PUBLISHABLE_KEY` | _(empty)_ | The publishable key of the same Stripe account, which starts with `pk_`. With it, the owner pays inside the app, in a form of Stripe. Without it, the app opens Stripe's own pages. Set it for the `bowrain-web` container too: its Content-Security-Policy then has the hosts of the form |
| `STRIPE_SANDBOX_SECRET_KEY`, `STRIPE_SANDBOX_WEBHOOK_SECRET`, `STRIPE_SANDBOX_PUBLISHABLE_KEY` | _(empty)_ | The same settings for a Stripe sandbox, to test payment on a server that takes real payments. An administrator then puts single workspaces into the sandbox, with **Test payment** on the page of the workspace in the control plane. They pay with test cards. The secret key has to be one of a sandbox (`sk_test_` or `rk_test_`). The events of the sandbox go to `/api/webhooks/stripe/sandbox`. Before you remove the key, choose **End payment test** on each of these workspaces: they cannot pay without it |

An administrator can mark an account as an **Internal or test account** on the **Users** page
of the admin site. PostHog then gets the person property `$internal_or_test_user`, so you can
leave these accounts out of your figures. Bowrain sends it only for a person who said yes to
usage data, and the Bowrain apps don't show the mark.

## Rate limits {#rate-limiting}

These limit the requests from one address. A value that is not a whole number above
zero gives the default. "Burst" is how many may come at once.

| Requests | Default | Variables |
| --- | --- | --- |
| Create a project without an account | 10 a minute, burst 5 | `BOWRAIN_RL_ANON_PER_MIN`, `BOWRAIN_RL_ANON_BURST` |
| Send a claim email | 5 an hour | `BOWRAIN_RL_CLAIM_EMAIL_PER_HOUR` |
| Sign in | 30 a minute, burst 15 | `BOWRAIN_RL_AUTH_PER_MIN`, `BOWRAIN_RL_AUTH_BURST` |
| Use [Bowrain's own sign-in page](#sign-in-page) | 120 a minute, burst 60 | `BOWRAIN_RL_SIGNIN_PER_MIN`, `BOWRAIN_RL_SIGNIN_BURST` |
| Invite people | 20 a minute, burst 10 | `BOWRAIN_RL_INVITE_PER_MIN`, `BOWRAIN_RL_INVITE_BURST` |
| Draft, check the voice, scan with AI, or change and pay for a plan | 20 a minute, burst 10 | `BOWRAIN_RL_AI_PER_MIN`, `BOWRAIN_RL_AI_BURST` |

The codes of Bowrain's own sign-in page have limits that all servers share:

| What | In an hour | Variable |
| --- | --- | --- |
| Codes to one mailbox | 10 | `BOWRAIN_RL_SIGNIN_CODES_PER_ADDRESS` |
| Codes that one client asks for | 30 | `BOWRAIN_RL_SIGNIN_CODES_PER_IP` |
| Tries for one mailbox | 20 | `BOWRAIN_RL_SIGNIN_TRIES_PER_ADDRESS` |
| Tries of one client, passkeys included | 60 | `BOWRAIN_RL_SIGNIN_TRIES_PER_IP` |

One client can use half of what a mailbox has. In a day, a mailbox has two and a half times
as much as in an hour. A sign-in starts the count of its mailbox again.

## Flags {#command-line-flags}

These are flags of `bowrain-server`. The worker has only `--allow-insecure-dev`, and the
command [`report-unused-files`](/server/self-hosting#unused-files).

| Flag | The variable that wins over it |
| --- | --- |
| `--port` | `BOWRAIN_PORT` |
| `--host` | `BOWRAIN_HOST` |
| `--data-dir` | `BOWRAIN_DATA_DIR` |
| `--database-url` | `BOWRAIN_DATABASE_URL` |
| `--jwt-secret` | `BOWRAIN_JWT_SECRET` |
| `--oidc-issuer-url` | `BOWRAIN_OIDC_ISSUER_URL` |
| `--oidc-client-id` | `BOWRAIN_OIDC_CLIENT_ID` |
| `--oidc-client-secret` | `BOWRAIN_OIDC_CLIENT_SECRET` |
| `--web-ui-dir` | `BOWRAIN_WEB_UI_DIR` |
| `--allow-insecure-dev` | `BOWRAIN_ALLOW_INSECURE_DEV` |
| `--migrate-only` | None. It [updates the database and stops](/server/backup-and-update#running-an-older-version) |

A secret given as a flag shows in the list of processes. Prefer the variable.

## Related {#next-steps}

- [Set up a server for production](/server/self-hosting)
- [Back up and update](/server/backup-and-update)

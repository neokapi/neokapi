---
title: A GitHub App of your own
sidebar_label: A GitHub App of your own
sidebar_position: 4
description: Register a GitHub App for the Bowrain server you run, so people can connect their repositories to it.
---

# A GitHub App of your own

With a GitHub App, people connect a repository to your server
[in the browser](/connect/github-app), with no token and no pipeline. Bowrain
Cloud has its app already. For your own server you register one, once.

## Register it {#register}

On GitHub, open **Settings → Developer settings → GitHub Apps**, and create an app
with these values:

| Setting | Value |
| --- | --- |
| Webhook URL | The address of your server, then `/api/webhooks/github-app`. Give it a secret |
| Events | Push, pull request, installation, installation repositories |
| Setup URL | The address of your server, then `/github/setup`. Turn on **Redirect on update** |
| Callback URL | The same address as the setup URL. Create a client secret too |
| Repository permissions | Contents, pull requests and checks: read and write. Metadata: read |
| Organization permissions | Members: read. Bowrain uses it to check that the person who connects an organization's installation is an owner |

Without the checks permission, the report on a pull request appears only as a
comment. Without the installation event, Bowrain gets no message when somebody
removes the app.

## Give it to your server {#settings}

GitHub shows the app's id and its client id, and creates the private key as a file.
Set them on the server and on the worker. With Docker, use `compose.override.yaml`.

| Setting | Value |
| --- | --- |
| `GITHUB_APP_ID` | The app's id |
| `GITHUB_APP_PRIVATE_KEY` | The text of the private key |
| `GITHUB_APP_PRIVATE_KEY_FILE` | Or, in its place, the path of the key's file |
| `GITHUB_APP_WEBHOOK_SECRET` | The webhook's secret |
| `GITHUB_APP_CLIENT_ID` | The client id. The worker doesn't need it |
| `GITHUB_APP_CLIENT_SECRET` | The client secret. The worker doesn't need it |
| `GITHUB_API_URL` | Only for GitHub Enterprise Server: `https://<host>/api/v3` |

`BOWRAIN_APP_PUBLIC_URL` must be the address people open Bowrain at, because
GitHub sends them back there.

Restart the server. **Connections**, in **Settings**, now offers GitHub.

## Related {#related}

- [The GitHub App](/connect/github-app): connect a repository
- [The GitHub and GitLab connector](/server/connectors/github): every field
- [Server settings](/server/configuration)

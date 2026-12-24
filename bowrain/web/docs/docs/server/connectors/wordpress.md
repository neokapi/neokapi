---
title: WordPress
sidebar_position: 1
description: The WordPress connector reads posts from a WordPress site over the REST API and delivers them to Bowrain.
---

# WordPress connector

The WordPress connector is a CMS connector. It reads posts from a WordPress
site over the REST API and delivers them to Bowrain. It works in one direction:
Bowrain writes nothing to the site.

:::note

Add this connector for a project in the web app, in **Settings** under
**Connections**, or
through the workspace **connectors API** described below. Saved credentials are
write-only: Bowrain uses them for sync and never displays them again. All
connector operations need the **manage connectors** permission. For the other
routes into a workspace, see [Connectors](/server/connectors).

:::

## What it syncs {#what-it-syncs}

The connector works against WordPress posts through the `wp/v2/posts` REST
endpoint.

For each post, it reads the title, the content body, and the excerpt when the
post has one. It takes them from the REST API's rendered fields and treats them
as HTML.

The connector reads posts only. Pages, custom post types, taxonomies, media,
and custom fields are not included.

## Prerequisites and credentials {#prerequisites-and-credentials}

You need a WordPress site whose REST API is reachable from Bowrain Server. If
the API asks for a sign-in, you also need an account that may read the posts.

The connector accepts the following configuration keys:

| Key | Required | Description |
| --- | -------- | ----------- |
| `url` | Yes | The site's base URL, for example `https://blog.example.com`. A trailing slash is trimmed. |
| `username` | If the API asks for a sign-in | The WordPress username used for authentication. |
| `password` | With `username` | The credential paired with `username`. Use a WordPress [application password](https://wordpress.org/documentation/article/application-passwords/) rather than the account login password. |
| `name` | No | A human-readable name for the connector instance. |
| `id` | No | A stable identifier for the connector instance, which no other connector of the workspace has. When omitted, Bowrain makes one. |

Authentication uses HTTP Basic auth. If `username` is empty, the connector makes
unauthenticated requests, which is enough for public posts.

## Setup {#setup}

Pick the project in the web app and add the connector in **Settings**, under
**Connections**, or by
posting its type and configuration to `POST /api/v1/{workspace}/connectors`.
Connectors are scoped to the workspace they are added in.

```json
{
  "type": "wordpress",
  "config": {
    "name": "Company blog",
    "url": "https://blog.example.com",
    "username": "editor",
    "password": "xxxx xxxx xxxx xxxx xxxx xxxx"
  }
}
```

The response returns the connector's `id`, `name`, and `category`. Use that `id`
for subsequent fetch, status, and remove calls.

## How sync works {#how-sync-works}

Posts are read only when you fetch, with **Fetch now** under **Connections** or
the fetch endpoint. The connector neither polls the site nor receives WordPress
webhooks.

**Fetch** requests the first 100 posts from the site and stores their title,
content, and excerpt as blocks on the target project's main content stream. Call
`POST /api/v1/{workspace}/connectors/{id}/fetch` with the connector and project:

```json
{ "connector_id": "{id}", "project_id": "{project}" }
```

The response reports how many items were fetched. A fetch stores source content
and starts no run. Start a [run](/server/staying-up-to-date) afterwards to check
the posts and draft their translations.

A script of your own can take the translations to the site. See
[Taking translations to a website or a design](/server/connectors#taking-translations-out).
Bowrain stores each post as `posts/<slug>`.

Call `GET /api/v1/{workspace}/connectors/{id}/status` to see the connector's
current view of the site.

## Limitations {#limitations}

- Fetch returns the first 100 posts in one request and does not paginate; sites
  with more posts are not fully covered.
- Only posts are supported. Pages, custom post types, media, and custom fields
  are out of scope.
- The connector reads only. It creates and changes no post.

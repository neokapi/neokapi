---
title: HubSpot
sidebar_position: 2
description: The HubSpot connector reads CMS site pages from HubSpot and delivers their titles and meta descriptions to Bowrain.
---

# HubSpot connector

The HubSpot connector is a marketing connector. It reads CMS site pages from
HubSpot over the CMS API and delivers their title and meta description to
Bowrain. It works in one direction: Bowrain writes nothing to HubSpot.

:::note

Add this connector for a project in the web app, in **Settings** under
**Connections**, or
through the workspace **connectors API** described below. Saved credentials are
write-only: Bowrain uses them for sync and never displays them again. All
connector operations need the **manage connectors** permission. For the other
routes into a workspace, see [Connectors](/server/connectors).

:::

## What it syncs {#what-it-syncs}

The connector works against HubSpot CMS site pages through the
`cms/v3/pages/site-pages` API.

For each site page, it reads the HTML title, and the meta description when the
page has one. Page body content, modules, blog posts, emails, and landing pages
are not included.

## Prerequisites and credentials {#prerequisites-and-credentials}

You need a HubSpot account with the CMS pages API available, and a private app
access token that can read CMS pages.

The connector accepts the following configuration keys:

| Key | Required | Description |
| --- | -------- | ----------- |
| `api_key` | Yes | A HubSpot [private app](https://developers.hubspot.com/docs/api/private-apps) access token. It is sent as a bearer token in the `Authorization` header. |
| `name` | No | A human-readable name for the connector instance. |
| `id` | No | A stable identifier for the connector instance, which no other connector of the workspace has. When omitted, Bowrain makes one. |

## Setup {#setup}

Pick the project in the web app and add the connector in **Settings**, under
**Connections**, or by
posting its type and configuration to `POST /api/v1/{workspace}/connectors`.
Connectors are scoped to the workspace they are added in.

```json
{
  "type": "hubspot",
  "config": {
    "name": "Marketing pages",
    "api_key": "pat-xx-xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx"
  }
}
```

The response returns the connector's `id`, `name`, and `category`. Use that `id`
for subsequent fetch, status, and remove calls.

## How sync works {#how-sync-works}

Pages are read only when you fetch, with **Fetch now** under **Connections** or
the fetch endpoint. The connector neither polls HubSpot nor receives HubSpot
webhooks.

**Fetch** requests site pages and stores each page's title and meta description
as blocks on the target project's main content stream. Call
`POST /api/v1/{workspace}/connectors/{id}/fetch` with the connector and project:

```json
{ "connector_id": "{id}", "project_id": "{project}" }
```

The response reports how many items were fetched. A fetch stores source content
and starts no run. Start a [run](/server/staying-up-to-date) afterwards to check
the titles and descriptions and draft their translations.

A script of your own can take the translations to HubSpot. See
[Taking translations to a website or a design](/server/connectors#taking-translations-out).
Bowrain stores each page as `pages/<slug>`.

Call `GET /api/v1/{workspace}/connectors/{id}/status` to see the connector's
current view of HubSpot.

## Limitations {#limitations}

- Only the HTML title and meta description are read. Page body content and
  modules are out of scope.
- Fetch reads the first page of site pages returned by the API and does not
  paginate; accounts with more pages are not fully covered.
- The connector reads only. It changes no page.

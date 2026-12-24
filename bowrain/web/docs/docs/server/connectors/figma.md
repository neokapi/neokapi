---
title: Figma
sidebar_position: 3
description: The Figma connector reads the text layers of a Figma design file over the Figma REST API and delivers each one to Bowrain.
---

# Figma connector

The Figma connector is a design connector. It reads the text of a Figma design
file over the Figma REST API and delivers each text layer to Bowrain. It works
in one direction: it fetches text from Figma, and you apply results to the
design yourself.

:::note

Add this connector for a project in the web app, in **Settings** under
**Connections**, or
through the workspace **connectors API** described below. Saved credentials are
write-only: Bowrain uses them for sync and never displays them again. All
connector operations need the **manage connectors** permission. For the other
routes into a workspace, see [Connectors](/server/connectors).

:::

## What it syncs {#what-it-syncs}

The connector reads a single Figma file, identified by its file key.

It reads every text layer in the file with non-empty content. Each text layer
becomes one block, named after the layer. Where the layer has a bounding box, the
block has a display hint with the frame position and a rough character-length
estimate, which downstream tools can use for length-aware drafting.

## Prerequisites and credentials {#prerequisites-and-credentials}

You need a Figma file and a Figma personal access token that can read it.

The connector accepts the following configuration keys:

| Key | Required | Description |
| --- | -------- | ----------- |
| `file_key` | Yes | The file key from the Figma file URL: the segment after `/file/` or `/design/` in `https://www.figma.com/design/<file_key>/...`. |
| `token` | Yes | A Figma [personal access token](https://www.figma.com/developers/api#access-tokens). It is sent in the `X-Figma-Token` request header. |
| `name` | No | A human-readable name for the connector instance. |
| `id` | No | A stable identifier for the connector instance, which no other connector of the workspace has. When omitted, Bowrain makes one. |

## Setup {#setup}

Pick the project in the web app and add the connector in **Settings**, under
**Connections**, or by
posting its type and configuration to `POST /api/v1/{workspace}/connectors`.
Connectors are scoped to the workspace they are added in.

```json
{
  "type": "figma",
  "config": {
    "name": "Marketing site design",
    "file_key": "AbCdEf123456",
    "token": "figd_xxxxxxxxxxxxxxxxxxxx"
  }
}
```

The response returns the connector's `id`, `name`, and `category`. Use that `id`
for subsequent fetch and status calls.

## How sync works {#how-sync-works}

Sync is explicit: text is read only when you fetch, with **Fetch now** under
**Connections** or the fetch endpoint. The connector neither polls Figma nor
receives Figma webhooks.

**Fetch** reads the file, walks its layer tree, and stores each non-empty text
layer as a block on the target project's main content stream. Call
`POST /api/v1/{workspace}/connectors/{id}/fetch` with the connector and project:

```json
{ "connector_id": "{id}", "project_id": "{project}" }
```

The response reports how many items were fetched. A fetch stores source content
and starts no run. Start a [run](/server/staying-up-to-date) afterwards to check
the text and draft its translations.

A script or a Figma plugin of your own can take the translations to the design.
See
[Taking translations to a website or a design](/server/connectors#taking-translations-out).
Bowrain stores the file under its file key.

Call `GET /api/v1/{workspace}/connectors/{id}/status` to see the connector's
current view of the file.

## Limitations {#limitations}

- The connector reads only. Figma's REST API has no call that writes text into a
  design.
- It reads one file per connector instance, identified by `file_key`.
- Only text layers are read. Component names, variables, and other non-text
  content are out of scope.

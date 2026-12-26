---
title: HubSpot
sidebar_position: 2
description: Bring the titles and meta descriptions of your HubSpot site pages into a Bowrain project. What is read, the key you need, and the limits.
---

# HubSpot

Bring the titles and meta descriptions of your HubSpot site pages into a project.
Bowrain only reads: it changes nothing in HubSpot.

## What Bowrain reads {#what-it-syncs}

| Read | <span id="limitations"></span>Not read |
| --- | --- |
| The title and the meta description of each site page | The text on the page, modules, blog posts, landing pages and emails |
| The first list of pages that HubSpot returns | The pages after those, in an account with many |

## Connect it {#setup}

<span id="prerequisites-and-credentials"></span>You need the access token of a
HubSpot [private app](https://developers.hubspot.com/docs/api/private-apps) that may
read your website pages.

1. In **Settings**, open **Connections**, choose your project, and select
   **Add connector**. See [who can do this](/server/connectors#managing-connectors).
2. Choose **HubSpot**, and fill in the fields:

   | Field | What to enter |
   | --- | --- |
   | **Display name** | A name for the list, such as "Marketing pages" |
   | **API key** | The access token |

3. Select **Fetch now**.

## After that {#how-sync-works}

Bowrain checks the titles and descriptions and drafts their translations. It doesn't
watch HubSpot, so select **Fetch now** again when there are new or changed pages.

To take the translations to HubSpot, a developer needs a script. See
[Take translations to a website or a design](/server/connectors#taking-translations-out).

## For a script {#for-a-script}

| | Value |
| --- | --- |
| `type` | `hubspot` |
| `config` | `api_key`, `name`, `id` |
| `<item>` of a page | `pages/<slug>` |

Only `api_key` is required. Without an `id`, Bowrain makes one. See
[the calls](/server/connectors#api).

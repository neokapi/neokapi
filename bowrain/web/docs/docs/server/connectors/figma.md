---
title: Figma
sidebar_position: 3
description: Bring the text of a Figma design file into a Bowrain project. What is read, the token you need, and the limits.
---

# Figma

Bring the text of a Figma design file into a project. Bowrain only reads, because
Figma has no way for another service to write text into a design.

## What Bowrain reads {#what-it-syncs}

| Read | <span id="limitations"></span>Not read |
| --- | --- |
| Every text layer that has text, under the name of the layer | Names of components, variables, and anything else that is not text |
| One design file for each connector | Other files. Add a connector for each |

Bowrain also estimates from the size of each layer how much text fits, and uses that
when it drafts.

## Connect it {#setup}

<span id="prerequisites-and-credentials"></span>You need a Figma
[personal access token](https://www.figma.com/developers/api#access-tokens) that may
read the file.

1. In **Settings**, open **Connections**, choose your project, and select
   **Add connector**. See [who can do this](/server/connectors#managing-connectors).
2. Choose **Figma**, and fill in the fields:

   | Field | What to enter |
   | --- | --- |
   | **Display name** | A name for the list, such as "Website design" |
   | **File key** | The part of the file's address after `/design/` or `/file/` |
   | **Access token** | The token |

3. Select **Fetch now**.

## After that {#how-sync-works}

Bowrain checks the text and drafts its translations. It doesn't watch the file, so
select **Fetch now** again when the design has changed.

You put the translations into the design yourself, or a developer does it with a Figma
plugin. See
[Take translations to a website or a design](/server/connectors#taking-translations-out).

## For a script {#for-a-script}

| | Value |
| --- | --- |
| `type` | `figma` |
| `config` | `file_key`, `token`, `name`, `id` |
| `<item>` of the design | The file key |

`file_key` and `token` are required. Without an `id`, Bowrain makes one. See
[the calls](/server/connectors#api).

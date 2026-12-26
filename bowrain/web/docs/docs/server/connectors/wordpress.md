---
title: WordPress
sidebar_position: 1
description: Bring the posts of a WordPress site into a Bowrain project. What is read, the password you need, and the limits.
---

# WordPress

Bring the posts of a WordPress site into a project. Bowrain only reads: it changes
nothing on your site.

## What Bowrain reads {#what-it-syncs}

| Read | <span id="limitations"></span>Not read |
| --- | --- |
| The title, the text and the excerpt of each post | Pages, custom post types, media, tags and custom fields |
| The first 100 posts of the site | Any posts after those |

## Connect it {#setup}

<span id="prerequisites-and-credentials"></span>If only people who sign in can read
your posts, make an
[application password](https://wordpress.org/documentation/article/application-passwords/)
in WordPress first. Bowrain can't use the password you sign in with.

1. In **Settings**, open **Connections**, choose your project, and select
   **Add connector**. See [who can do this](/server/connectors#managing-connectors).
2. Choose **WordPress**, and fill in the fields:

   | Field | What to enter |
   | --- | --- |
   | **Display name** | A name for the list, such as "Company blog" |
   | **Site URL** | The address of the site, with `https://` |
   | **Username** | Your WordPress user name. Leave it empty if everybody can read the posts |
   | **Application password** | The password you made |

3. Select **Fetch now**.

## After that {#how-sync-works}

Bowrain checks the posts and drafts their translations. It doesn't watch the site,
so select **Fetch now** again when there are new or changed posts.

To take the translations to your site, a developer needs a script. See
[Take translations to a website or a design](/server/connectors#taking-translations-out).

## For a script {#for-a-script}

| | Value |
| --- | --- |
| `type` | `wordpress` |
| `config` | `url`, `username`, `password`, `name`, `id` |
| `<item>` of a post | `posts/<slug>` |

Only `url` is required. Without an `id`, Bowrain makes one. See
[the calls](/server/connectors#api).

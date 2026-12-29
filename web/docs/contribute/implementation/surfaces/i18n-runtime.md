---
sidebar_position: 6
title: "i18n runtime: review middleware"
description: "The routes the @neokapi/i18n-react dev-server review middleware serves over the local interchange directory, the file an edit is written to, and when its index rebuilds."
architecture: ../../architecture/surfaces/i18n-runtime.md
keywords: [i18n-react, review middleware, dev server, in-context review, implementation note]
---

# i18n runtime: review middleware

Implements [the i18n runtime for React](../../architecture/surfaces/i18n-runtime.md).

## Review middleware {#review-middleware}

The Vite plugin mounts a middleware at `/__kapi/review`. The middleware serves
the local interchange directory. It uses plain Node HTTP, so it works with any
dev server. It has these routes:

| Route | Purpose |
| --- | --- |
| `GET {base}/{hash}` | the block payload: source runs, targets of every language, notes |
| `PUT {base}/{hash}` | write a target back into the file of its language |
| `GET {base}/events` | server-sent events, broadcast to every open tab |

The middleware rebuilds its index whenever a block file changes on disk. A
translation made outside the dev server then appears without a restart.

A block is in more than one file when each language has files of its own, and
when two components have the same block. The index has every place, in the order
in which `compile` reads the files, and the payload has the last translation of
each language, as `compile` does. An edit is written to:

- the files of the language, which have it at the start of their path or in the
  file name, such as `i18n/fr/App.kbf.json` and `i18n/App.fr.kbf.json`, and any
  other file that has this translation of the block already;
- the extracted files, when no language has files of its own.

An edit goes into each of these files, because `compile` uses the last one it
reads. A language without a file gets a 409 with the reason, and so does the
language of the source. The panel shows the reason.

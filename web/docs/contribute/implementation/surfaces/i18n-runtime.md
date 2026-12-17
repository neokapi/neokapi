---
sidebar_position: 6
title: "i18n runtime: review middleware"
description: "The routes the @neokapi/i18n-react dev-server review middleware serves over the local interchange directory, and when its index rebuilds."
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
| `GET {base}/{hash}` | the block payload: source runs, targets, notes |
| `PUT {base}/{hash}` | write a target back into the block's file |
| `GET {base}/annotations` | stand-off findings, keyed by block hash |
| `GET {base}/events` | server-sent events, broadcast to every open tab |

The middleware rebuilds its index whenever a block file or an overlay sidecar
changes on disk. A translation or check pass run outside the dev server then
appears without a restart.

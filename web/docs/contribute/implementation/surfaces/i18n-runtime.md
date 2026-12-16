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

The Vite plugin mounts a middleware at `/__kapi/review`, written against plain
Node HTTP so it ports to any dev server, over the local interchange directory:

| Route | Purpose |
| --- | --- |
| `GET {base}/{hash}` | the block payload: source runs, targets, notes |
| `PUT {base}/{hash}` | write a target back into the block's file |
| `GET {base}/annotations` | stand-off findings, keyed by block hash |
| `GET {base}/events` | server-sent events, broadcast to every open tab |

The index rebuilds whenever a block file or an overlay sidecar changes on disk,
so an out-of-band translation or check pass shows up without a restart.

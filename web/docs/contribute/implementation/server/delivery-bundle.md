---
sidebar_position: 2
id: delivery-bundle
title: "The delivery bundle format"
description: "Implementation note on host/venue/bundle, the format of a content delivery bundle. Covers the paths under a project's delivery prefix, the pointer, the manifest, the record set and the record, the cache headers a publisher sets, delivery bars, and the rules the reader enforces."
architecture: ../../architecture/server/content-delivery.md
keywords: [delivery bundle, host/venue/bundle, pointer, manifest, record set, record, provenance, delivery bar, digest, cache headers, kapi pull --bundle, implementation note]
---

# The delivery bundle format

Implements [content delivery](../../architecture/server/content-delivery.md).

`host/venue/bundle` reads and writes the bundles a server publishes. This note
gives the format at field level. The format's version is `1`. Every JSON
document contains its `kind` and `version`.

## Paths {#paths}

Under a host's root, the projects of a workspace are published under
`content/<workspace id>/`, and one project under
`content/<workspace id>/<project id>/` (`bundle.ProjectPrefix`). Ids are
path-escaped. Under the project prefix:

```text
objects/<h0:2>/<h2:4>/<sha256>     record set                 application/gzip
manifests/<sha256>.json            manifest                   application/json
streams/<stream>/latest.json       pointer, moves             application/json
streams/<stream>/tags/<tag>.json   pointer, written once      application/json
```

`<sha256>` is the lowercase hex SHA-256 of the stored bytes, and `<h0:2>` and
`<h2:4>` are its first two pairs of characters. A stream name is escaped as one
path segment, so `pr/142` is `pr%2F142`.

A publisher sets `Cache-Control: public, max-age=31536000, immutable` on
objects, manifests and tag pointers, and `public, max-age=60,
stale-while-revalidate=300` on `latest.json`.

## Pointer {#pointer}

```json
{
  "kind": "pointer",
  "version": 1,
  "manifest": "<sha256>",
  "manifest_url": "../../manifests/<sha256>.json",
  "workspace": "<workspace id>",
  "project": "<project id>",
  "stream": "main",
  "cursor": 4812,
  "published_at": "2026-12-16T09:30:00Z",
  "run_id": "<run id>",
  "server_version": "<version>",
  "previous": "<sha256 of the manifest named before>"
}
```

`manifest_url` is relative to the pointer. `cursor` is the stream's content
position at the time of publication. `run_id`, `server_version` and
`previous` may be absent.

## Manifest {#manifest}

```json
{
  "kind": "manifest",
  "version": 1,
  "workspace": "<workspace id>",
  "project": "<project id>",
  "stream": "main",
  "locales": [
    {
      "locale": "fr",
      "bar": { "origins": ["ai", "memory", "human"], "min_review": "translated", "no_failing_checks": true, "default": true },
      "admitted": 812,
      "held": 14,
      "held_by": { "review": 11, "checks": 3 },
      "provenance": {
        "by_origin": { "ai": 402, "memory": 380, "human": 30 },
        "by_review": { "translated": 700, "established": 112 },
        "checks": { "passing": 812, "failing": 0 }
      }
    }
  ],
  "entries": [
    { "collection": "docs", "locale": "fr", "object": "<sha256>", "size": 48213, "records": 500 }
  ]
}
```

A language `kapi.yaml` freezes (`defaults.frozen_languages`) has
`"frozen": true` in its summary. The field is left out for a target language.

Maps are written in key order and the manifest contains no timestamp, so the same
publication produces the same bytes and digest (`bundle.EncodeManifest`). Entries
are ordered by locale and then by the order the server walks its blocks. Each
entry is a bounded number of records in one language. `collection` is empty
when a set covers the whole project.

## Record set and record {#record}

A record set is JSON lines, one record per line, gzipped with no file name and
no timestamp in the header (`bundle.EncodeObject`), so the same records produce the
same bytes. A reader accepts lines up to 16 MiB.

```json
{
  "item": "docs/intro.md",
  "name": "p3",
  "unit": "u-…",
  "source_text": "Run kapi up to catch up.",
  "source": [{ "id": "s1", "runs": [{ "text": { "text": "Run " } }, { "ph": { "id": "1", "type": "code", "data": "<code>kapi up</code>", "equiv": "kapi up" } }, { "text": { "text": " to catch up." } }] }],
  "source_hash": "<content hash>",
  "target": [{ "id": "s1", "runs": [ … ] }],
  "provenance": {
    "origin": "ai",
    "engine": "<model>",
    "review": "translated",
    "decision": { "state": "approved", "current": true },
    "checks": { "failing": 0 }
  }
}
```

`source` and `target` are segments of sync runs, in the same shape a pull uses
(`client.SyncSegment`). A reader matches a record to a local block by `name`,
or by `source_text` when the block has no name. The pull gate compares `source`
with the local source and leaves the record out when they differ.

`provenance.origin` is `ai`, `memory`, `human` or `unknown`. `review` is the
target status: empty (read as `new`), `draft`, `translated` or `established`.
`decision.current` is false when the source the decision was based on differs
from the current source. `checks.rules` lists the failing rules, if any.

## Delivery bar fields {#bars}

A bar has the fields `origins`, `min_review`, `no_failing_checks` and `default`.
An empty `origins` allows every origin, and an empty `min_review` allows every
state. `Bar.Admits` checks the fields in that order and returns the first that
fails: `origin`, `review` or `checks`. The manifest counts the translations that
are left out under those names in `held_by`.

## Reader rules {#reader}

`bundle.Reader.Open` takes the URL or path of a pointer or a manifest:

- `https://` URLs, `http://` URLs to this machine, `file://` URLs and paths.
- A pointer or manifest larger than 32 MiB, or a record set larger than
  512 MiB, is rejected.
- A manifest opened by its own URL is verified against the digest in its file
  name. A manifest opened through a pointer is verified against the pointer's
  `manifest`. Every record set is verified against its entry's `object`.
- A 3xx response is an error (`bundle.RedirectError`). The reader does not
  follow redirects.
- Every URL in a document must stay under the publication's directory,
  on the same scheme and host, with no dot segments. A local file is read only
  inside its bundle's directory.
- Up to 8 record sets are fetched at once. The caller receives records one set
  at a time, in manifest order.

A missing pointer or manifest (404, or 403 from a private bucket behind a CDN)
is `bundle.ErrNotPublished`. `bundle.Unreachable` is true for that case, for a
host that does not respond, and for a 5xx. A pull falls back in all three cases.
Any other failure is an error.

`kapi pull --bundle` given a root URL that does not end in `.json` opens
`<root>/streams/<stream>/latest.json` for the checkout's stream
(`bundle.LatestURL`). It rejects a manifest whose `project` differs from the
project manifest's project.

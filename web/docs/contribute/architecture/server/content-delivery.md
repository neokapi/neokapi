---
id: content-delivery
sidebar_position: 5
title: "Content delivery"
description: "Architecture decision: a server can publish a stream's translations as an immutable, content-addressed bundle on a static host. A build reads the bundle with kapi pull --bundle. It verifies every digest, reads only files inside the bundle, and writes through the pull gate. If the bundle is unavailable, it uses the last known translations and then the source."
keywords: [content delivery, bundle, manifest, pointer, latest.json, record set, digest, delivery bar, provenance, revocation, kapi pull --bundle, CDN, server protocol, architecture decision, neokapi]
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# Content delivery

## Summary {#summary}

A server can publish a stream's translations as a **bundle**: immutable record
sets of translations, a manifest that lists them, and a pointer to the
manifest, all on a static host. A build reads the bundle with
`kapi pull --bundle` and needs no server and no credentials. It writes each
translation into its own target files through the same pull gate a live pull
uses, so a translation made from another source falls back to the source.

A bundle contains translations only. It contains no rendered files and no
personal names.

## Context {#context}

A build that pulls from the server at build time depends on the server. It
depends on the server's availability and rate limits. Every CI job also needs a
credential, including the CI of a public repository that builds translated
output. Most builds only read. They need the translations a stream has
published. They also need a safe failure mode: if a publication is missing or
broken, the build keeps its last translations, or uses its source.

A static host serves reads cheaply and caches them. A static host cannot select
which translations may ship, and it cannot detect a tampered file. The bundle
format moves both jobs into the data. The server selects the translations a
bundle contains when it publishes. The reader verifies every byte against the
digest in its name.

## Decision {#decision}

<PipelineDiagram
  channelLabel=""
  stages={[
    { label: "stream up to date", sub: "server", role: "translate" },
    { label: "publish", sub: "objects · manifest · pointer", note: "delivery bars applied", role: "qa" },
    { label: "static host", sub: "content/<ws>/<project>/", role: "io" },
    { label: "kapi pull --bundle", sub: "verify digests", role: "tool" },
    { label: "pull gate", sub: "against local source", role: "qa" },
    { label: "target files", role: "io" },
  ]}
  caption="The server publishes to a static host. A build reads the publication, verifies it and writes it through the pull gate."
/>

### Layout {#the-layout}

A project's publications are stored under the project's own prefix on the
host, `content/<workspace id>/<project id>/`. The path uses ids because a slug
can be renamed and an id cannot.

| Path | What it is | Changes |
| --- | --- | --- |
| `objects/<h0:2>/<h2:4>/<sha256>` | one record set, gzipped JSON lines | never |
| `manifests/<sha256>.json` | a manifest | never |
| `streams/<stream>/latest.json` | the stream's pointer | on every publication |
| `streams/<stream>/tags/<tag>.json` | a pointer written once | never |

Every name that ends in a digest is the SHA-256 of the bytes stored under it.
A manifest contains only values that change with the content. It contains no
time and no run. Publishing the same translations twice gives the same
manifest. The **pointer** is the only part that changes. It refers to the
manifest by digest. It also records the time, the run, the stream's content
position and the digest of the previous manifest.

A **record** is one translation of one block. It contains:

- the item, and the block's name and durable key;
- the source the translation was made from, as runs and as text;
- the translation;
- its **provenance**: origin (`ai`, `memory`, `human` or `unknown`), engine,
  review state, the review decision if there is one, whether that decision's
  basis is the current source, and the results of the server's checks.

The field-level format is in
[The delivery bundle format](../../implementation/server/delivery-bundle.md).

### Which translations a bundle includes {#delivery-bars}

The server publishes each language under a **delivery bar**. A bar sets the
allowed origins, the lowest allowed review state, and whether a failing check
excludes a translation. For each language, the manifest records the bar, the
number of records included, and the number of translations excluded with the
reasons. A build can read from the manifest exactly which standard a
publication met.

The server checks each translation when it publishes, at the place where the
text is, with the terms, the voice and the limits in force at that time. A
stored result would show only what applied when somebody last checked the text. If
the server cannot establish which voice applies, it publishes nothing, and the
last publication stays.

A bundle contains the project's target languages and its frozen languages
(`defaults.frozen_languages`). A frozen language is never drafted. Its
records are the translations stored on the server, admitted by the same bar, and
the manifest marks the language `frozen`. A record whose source has changed
since is left out by the reader's source-hash rule, so a frozen language
covers less of the source as the source moves.

### Publishing and revocation {#when-a-server-publishes}

The server publishes main after its translations change and activity has
stopped. It publishes any other stream when a member requests it. A bundle is
public, so a project is publishable only when it exists, is not archived, is
public, and has opted into delivery. The workspace's visibility has no effect.

A project stops being publishable when it is opted out, made private,
archived or deleted, or when its workspace is deleted. The server then
**revokes** its publications. It removes the pointers first, so a build finds
no bundle while the server deletes the rest. Next it removes the manifests and
the record sets. Last, it invalidates any cache in front of the host. If the
project became publishable again before the revocation runs, the revocation
removes nothing.

### No identities {#no-identities}

A bundle is public, so it contains no personal names. A decision record
contains its state and whether it is current. A bar records whether it is the
default. The identity of the person who made a decision or set a bar stays on
the server.

### Reading a bundle {#reading-a-bundle}

`kapi pull --bundle <ref>` reads a publication instead of the server. The ref
is the URL or path of a pointer or a manifest. It can also be the project's
delivery root, which resolves to the latest pointer of the checkout's stream.
The reader:

- accepts `https`, `http` to this machine, and local files;
- **verifies** a manifest against the digest that refers to it (its file name,
  or the pointer's field), and every record set against its digest in the
  manifest;
- **follows no redirect**, because the digest checks do not cover the redirect
  target;
- **reads only inside the publication**: a pointer or manifest can refer only
  to documents in its own bundle, on the same host, under the same prefix, with
  no dot segments;
- rejects a publication for a project other than the one in `kapi.yaml`;
- uses no credentials and reads nothing from the server.

A pull from a bundle reports the `bundle` level. It does not read or change the
checkout's position in the stream ([Push, pull and the sync tree](push-and-pull.md#pull-levels)).

### Falling back {#falling-back}

The pull treats a host as **unreachable** when the host does not respond,
returns a server error, or has no publication yet (404, or 403 from a private
bucket behind a CDN). The pull then falls back the same way a live pull does.
It uses the last translations a pull from this bundle recorded, and then the
source. A publication that exists but is invalid is an error. Examples are a
digest that does not match, a redirect, or a path outside the bundle.

## Consequences {#consequences}

- A public repository can build its translated output with no credential and
  no dependency on the server's availability.
- A tampered or truncated object cannot reach a target file. The reader checks
  every byte against its digest before the gate receives it.
- Caching is safe. Every file except a pointer is immutable, and a pointer is
  small and has a short cache lifetime.
- The manifest alone is enough to audit what a build ships. It records the bar
  for each language and the provenance of every record.

## Related {#related}

- [Push, pull and the sync tree](push-and-pull.md#the-pull-gate)
- [Streams and previews](streams-and-previews.md)
- [Content packages](../multilingual/content-packages.md): moving
  a project between machines. A bundle is not used for this.

## Implementation notes {#implementation-notes}

- [The delivery bundle format](../../implementation/server/delivery-bundle.md): paths, the pointer, manifest and record fields, cache headers and the reader rules.

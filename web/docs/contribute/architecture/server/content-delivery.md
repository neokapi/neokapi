---
id: content-delivery
sidebar_position: 5
title: "Content delivery"
description: "Architecture decision: a server can publish a stream's translations as an immutable, content-addressed bundle on a static host. A build reads it with kapi pull --bundle, verifies every digest, stays inside the bundle, writes through the pull gate, and falls back to the last known translations and then to source."
keywords: [content delivery, bundle, manifest, pointer, latest.json, record set, digest, delivery bar, provenance, revocation, kapi pull --bundle, CDN, server venue, architecture decision, neokapi]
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

A bundle holds translations, never rendered files, and names no person.

## Context {#context}

A build that pulls from the server at build time ties the build to the server:
its availability, its rate limits, and a credential in every CI job, including
the CI of a public repository that builds translated output. Most builds only
read. They need the translations a stream has published, and they need them to
fail safe: a missing or broken publication must leave the build with its last
translations, or with its source.

A static host answers reads cheaply and caches them. What it cannot do is decide
which translations may ship or check that a file was not tampered with. The
bundle format moves both into the data: the server decides what a bundle admits
when it publishes, and the reader verifies every byte against its name.

## Decision {#decision}

<PipelineDiagram
  channelLabel=""
  stages={[
    { label: "stream converges", sub: "server", role: "translate" },
    { label: "publish", sub: "objects · manifest · pointer", note: "delivery bars applied", role: "qa" },
    { label: "static host", sub: "content/<ws>/<project>/", role: "io" },
    { label: "kapi pull --bundle", sub: "verify digests", role: "tool" },
    { label: "pull gate", sub: "against local source", role: "qa" },
    { label: "target files", role: "io" },
  ]}
  caption="A publication moves from the server to a static host. A build reads it, verifies it and writes it through the pull gate."
/>

### The layout {#the-layout}

A project's publications sit under its own prefix on the host,
`content/<workspace id>/<project id>/`. Ids are used because a slug can be
renamed and an id cannot.

| Path | What it is | Changes |
| --- | --- | --- |
| `objects/<h0:2>/<h2:4>/<sha256>` | one record set, gzipped JSON lines | never |
| `manifests/<sha256>.json` | a manifest | never |
| `streams/<stream>/latest.json` | the stream's pointer | on every publication |
| `streams/<stream>/tags/<tag>.json` | a pointer written once | never |

Every name that ends in a digest is the SHA-256 of the bytes stored under it.
A manifest holds nothing that changes when the content does not: no time and no
run. Publishing the same translations twice gives the same manifest. The
**pointer** is the only part that moves. It names the manifest by digest and
carries the time, the run, the stream's content position and the digest of the
manifest it named before.

A **record** is one translation of one block: the item, the block's name and
durable key, the source the translation was made from (as runs and as text),
the translation, and its **provenance**: origin (`ai`, `memory`, `human` or
`unknown`), engine, review state, the review decision when there is one and
whether its basis is the current source, and the outcome of the server's
checks.

The field-level format is in
[The delivery bundle format](../../implementation/server/delivery-bundle.md).

### What a publication admits {#delivery-bars}

Each language is published under a **delivery bar**: the origins it admits,
the lowest review state it admits, and whether a failing check holds a
translation back. The manifest records, per language, the bar, how many
records it admitted, and how many translations it held back and why. A build
can read exactly what standard a publication met.

### When a server publishes {#when-a-server-publishes}

A server publishes main when its translations change and it has gone quiet,
and any stream when a member asks. Since a bundle is public, a project is
publishable only when it exists, is not archived, is public, and has opted into
delivery. The workspace's visibility is not a condition.

When a project stops being publishable (it is opted out, made private,
archived or deleted, or its workspace is deleted) the server
**revokes** its publications. It removes the pointers first, so a build finds
no bundle while the rest goes, then the manifests and the record sets, and
invalidates any cache in front of the host. A revocation that arrives after the
project became publishable again removes nothing.

### No identities {#no-identities}

A bundle is public. It names no person: a decision carries its state and
whether it is current, a bar carries whether it is the default, and who decided
or who set the bar stays on the server.

### Reading a bundle {#reading-a-bundle}

`kapi pull --bundle <ref>` reads a publication in place of the server. The ref
is the URL or path of a pointer or a manifest, or the project's delivery root,
which names the latest pointer of the checkout's stream. The reader:

- accepts `https`, `http` to this machine, and local files;
- **verifies** a manifest against the digest it was named by (its file name,
  or the pointer's field), and every record set against its digest in the
  manifest;
- **follows no redirect**, since a redirect leads to a URL the digest checks
  never saw;
- **stays inside the publication**: a pointer or manifest can name only its own
  bundle's documents, on the same host, under the same prefix, with no dot
  segments;
- refuses a publication of another project than the recipe names;
- needs no credentials and reads nothing from the server.

A pull from a bundle reports the `bundle` level and neither reads nor moves the
checkout's position in the stream ([Push, pull and the sync tree](push-and-pull.md#pull-levels)).

### Falling back {#falling-back}

A host that does not answer, answers with a server error, or holds no
publication yet (404, or 403 from a private bucket behind a CDN) is
**unreachable**, and the pull falls back as a live pull does: to the last
translations a pull from this bundle recorded, and then to source. A
publication that is present and wrong (a digest that does not match, a
redirect, a path outside the bundle) is an error.

## Consequences {#consequences}

- A public repository can build its translated output with no credential and
  no dependency on the server's availability.
- A tampered or truncated object cannot reach a target file: every byte is
  checked against its name before the gate sees it.
- Caching is safe by construction: everything except a pointer is immutable,
  and a pointer is small and short-lived in caches.
- What a build ships is auditable from the manifest alone: the bar per language
  and the provenance of every record.

## Related {#related}

- [Push, pull and the sync tree](push-and-pull.md#the-pull-gate)
- [Streams and previews](streams-and-previews.md)
- [Content packages](../multilingual/content-packages.md): moving
  a project between machines, which a bundle does not do.

## Implementation notes {#implementation-notes}

- [The delivery bundle format](../../implementation/server/delivery-bundle.md): paths, the pointer, manifest and record fields, cache headers and the reader rules.

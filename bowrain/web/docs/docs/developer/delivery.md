---
sidebar_position: 6
title: Content Delivery
description: How the worker publishes a project's translations as content-addressed bundles behind the CDN, how a revocation takes them down, and how kapi reads them.
---

# Content Delivery

Content delivery publishes a project's translations to a public bucket behind a
CDN, so a build reads them without the server or its database. The user-facing
behaviour is described in [Content delivery](/server/content-delivery). This
page covers the implementation.

The code sits in three places:

- `bowrain/delivery`: the publisher, the revocation and the S3 sink, run by
  the worker.
- `bowrain/server/delivery.go`: the API routes for the opt-in, the delivery
  bars and a publication on request.
- `host/venue/bundle`: the bundle format, the delivery bar and the reader
  `kapi pull --bundle` uses. It sits below the license line, so the
  Apache-licensed kapi reads bundles with no Bowrain code.

## Who writes {#who-writes}

Only the worker publishes. Its task role is the only principal that may write
to the delivery bucket, and the server never touches it. The server's part is
to put events on the bus:

| Event | Sent when | Worker action |
| --- | --- | --- |
| `convergence.activity.summarized` with `deliver: "true"` | An item on main converged and the stream went quiet | Publish the stream |
| `content.publish_requested` | A member called `POST /:ws/:id/delivery/publish` | Publish the named stream |
| `content.revoke_requested` | Opt-out, a project made non-public, archived or deleted, a workspace made non-public or deleted | Take the project's bundles down, or every project's for `scope: workspace` |

`delivery.Consumer` reads these in the durable consumer group
`content-publish`, so a summary that arrives during a deploy is still handled.
An event claim (`event.ClaimEvent`) makes each event run once across worker
instances. A failed publication or revocation settles as an error, and the
group retries it.

The quiet rule comes from the convergence activity summary: no view has ended
for 30 seconds, and no view, lease or unread mark is open. A stream that never
goes quiet is summarized at a one-hour cap, but that summary carries no
`deliver`, so a bundle is never cut from a stream in the middle of a run.

## Publishability {#publishability}

`Publisher.Publishable` refuses a project unless the project exists and is not
archived, its workspace exists and `auth.WorkspaceVisibility` answers
`public` (a personal workspace always answers `private`), the latest opt-in row
is enabled, and the project's `dashboard_visibility` is `public`.

The check runs when a publication starts and again right before the pointer
moves, because building a publication takes a while. A refusal is logged at
INFO with the reason, and also clears the project's prefix, so a revocation
that was lost leaves nothing behind.

The opt-in and the bars are append-only rows (`bowrain/store/delivery_bar.go`).
Setting either adds a row with the actor and a reason; the newest row is in
force.

## Building a publication {#building-a-publication}

`Publisher.Publish` holds a per-project lock (`ProjectLocks`, name
`content-delivery`) for the whole publication, so a publication in flight
cannot finish after a revocation. It then:

1. Walks the stream's translatable blocks with a target, in bounded batches,
   one language at a time.
2. Builds a record per block and admits it through the language's delivery
   bar (`bundle.Bar.Admits`): origin, minimum review state, no failing checks.
   The default bar admits `translated` and above with no failing check; a
   pseudo-locale's admits every review state. Held records are counted by
   reason.
3. Groups records into record sets of up to 2,000, gzips each as JSON lines,
   and writes the sets the bucket does not already hold, keyed by digest.
4. Writes the manifest, then moves the stream's pointer to it and invalidates
   the pointer on the CDN. A manifest identical to the one the pointer names
   writes nothing and invalidates nothing.

A record carries the source, the translation, the review state, the check
outcome and an origin kind, engine and tool. It names no person.

## Bucket layout {#bucket-layout}

Everything sits under `content/<workspace id>/<project id>/`
(`bundle.ProjectPrefix`). Ids, not slugs, so a rename keeps the address.

| Key | Content | Cache-Control |
| --- | --- | --- |
| `streams/<stream>/latest.json` | Pointer: the manifest digest, server version, time | `public, max-age=60, stale-while-revalidate=300`, invalidated on every move |
| `manifests/<sha256>.json` | Manifest: per language, the record sets and counts | `public, max-age=31536000, immutable` |
| `objects/<aa>/<bb>/<sha256>` | Record set, gzipped JSON lines | `public, max-age=31536000, immutable` |

Pointer and manifest are JSON documents with a `kind` and `version: 1`.

## Revocation {#revocation}

The server sends `content.revoke_requested` after the change that caused it
commits. Sent earlier, it could reach the worker while the project still
publishes. The worker takes the project lock, checks publishability again and
skips a project that publishes again by then. It then deletes, in order, the
stream pointers, the manifests and the objects, and invalidates
`/content/<ws>/<project>/*`. Pointers go first so a build stops finding a
bundle before its parts disappear. The bucket is versioned, so a delete leaves
a delete marker.

## Configuration {#configuration}

The worker publishes only when `CONTENT_DELIVERY_BUCKET` is set and an event
bus is configured. `CONTENT_DELIVERY_BASE_URL`,
`CONTENT_DELIVERY_DISTRIBUTION_ID` and `CONTENT_DELIVERY_S3_ENDPOINT` are
listed under
[worker environment variables](/server/configuration#worker-environment-variables).
Credentials come from the default AWS chain.

## Reading a bundle {#reading-a-bundle}

`host/venue/bundle.Reader` opens a pointer, manifest or root, verifies each
object against its digest, and hands the records to the same pull path as a
server pull: the pull gate, the format writers and the unwritten list. A
`403` or `404` on the pointer reads as *not published* and an unreachable host
as an outage; both fall back to the last bundle the checkout read, then to the
source. A missing object inside a published manifest, or a manifest for
another project, is an error. The result level is `bundle`.

The repository's own site builds read their translations this way through
`.github/actions/pull-bundle`.

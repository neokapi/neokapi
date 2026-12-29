---
title: Content delivery implementation
sidebar_label: Content delivery
description: The events, checks, bucket keys, cache headers and configuration behind Bowrain's content delivery.
---

# Content delivery implementation

Architecture: [Content delivery](/developer/architecture/delivery).

The bundle format itself
(paths, pointer, manifest, records, bars, reader rules) is the kapi
[delivery bundle note](https://neokapi.github.io/next/contribute/implementation/server/delivery-bundle)
and is not repeated here.

The code is in three places:

- `bowrain/delivery`: the publisher, the revocation and the S3 sink, run by
  the worker.
- `bowrain/server/delivery.go`: the API routes for the opt-in, the delivery
  bars and a publication on request.
- `host/venue/bundle`: the bundle format, the delivery bar and the reader
  `kapi pull --bundle` uses. It is below the license line, so the
  Apache-licensed kapi reads bundles with no Bowrain code.

## Events {#events}

The server requests a publication or a revocation from the worker with these events:

| Event | Sent when | Worker action |
| --- | --- | --- |
| `convergence.activity.summarized` with `deliver: "true"` | Main went quiet after a run cleared work or came up to date after drafting | Publish the stream |
| `content.publish_requested` | A member called `POST /:ws/:id/delivery/publish` | Publish the stream in the request |
| `content.revoke_requested` | Opt-out, a project made non-public, archived or deleted | Take the project's bundles down |

`delivery.Consumer` reads these in the durable consumer group
`content-publish`, so a summary that arrives during a deploy is still handled.
An event claim (`event.ClaimEvent`) makes each event run once across worker
instances. A failed publication or revocation settles as an error, and the
group retries it. When Sentry is configured, the worker reports the failure
with the event ID as its reference. A project that may not publish follows the
normal revocation path.

A manual run can cover the whole stream without clearing any work marks.
The server requests delivery when that run queues drafts and comes up to date.
An unchanged rerun that queues nothing and clears nothing leaves the
bundle alone. A branch needs an explicit publication request.

The quiet rule comes from the activity summary of the stream's runs: no view has ended
for 30 seconds, and no view, lease or unread mark is open. A stream that never
goes quiet is summarized at a one-hour cap, but that summary has no `deliver`,
so a bundle is never cut from a stream in the middle of a run.

## Publishability {#publishability}

`Publisher.Publishable` passes a project only when the project exists and is not
archived, its workspace exists, the latest opt-in row is enabled, and the
project's `dashboard_visibility` is `public`. The workspace's visibility is not
read: only a project in a team workspace can be made public, and that is
enforced where the visibility is set.

The check runs when a publication starts and again right before the pointer
moves, because building a publication takes a while. A project that does not pass
is logged at INFO with the reason, and its prefix is cleared, so a revocation
that was lost leaves nothing behind.

The opt-in and the bars are append-only rows (`bowrain/store/delivery_bar.go`).
Setting either adds a row with the actor and a reason; the newest row is in
force.

## Building a publication {#building-a-publication}

`Publisher.Publish` takes a per-project lock (`ProjectLocks`, name
`content-delivery`) for the whole publication, so a publication in flight
cannot finish after a revocation. It then:

1. Walks the stream's translatable blocks with a target, in bounded batches,
   one language at a time.
2. Builds a record per block and checks it against the language's delivery
   bar (`bundle.Bar.Admits`): origin, minimum review state, no failing checks.
   `jobs.StreamChecks` runs the checks on each translation that meets the rest
   of the bar: the standard checks and the length limits at the block's place,
   and the terms and the voice in force there. It reads the terms once for a
   publication, and what applies at a place once for each collection and
   language. A finding about the source text does not count against its
   translation. The record lists the rules that fail, never a term.
   The default bar accepts `translated` and above with no failing check; a
   pseudo-locale's accepts every review state. Records that are left out are
   counted by reason.
3. Groups records into record sets of up to 2,000, gzips each as JSON lines,
   and writes the sets that are not in the bucket yet, keyed by digest.
4. Writes the manifest, then moves the stream's pointer to it and invalidates
   the pointer on the CDN. When the manifest is identical to the current one,
   nothing is written and nothing is invalidated.

A record contains the source, the translation, the review state, the check
outcome and an origin kind, engine and tool. It never has the name of a person.

When a bound voice cannot be read because the workspace does not have it, the
publication stops with `jobs.ErrVoiceUnresolved` and the pointer stays at
the last manifest. The consumer logs it as a warning and does not retry. Any
other failed read is an error, which the group retries.

## Bucket keys and caching {#bucket-keys-and-caching}

Every key is under `content/<workspace id>/<project id>/`
(`bundle.ProjectPrefix`). The sink sets these headers:

| Key | Cache-Control |
| --- | --- |
| `streams/<stream>/latest.json` | `public, max-age=60, stale-while-revalidate=300`, and invalidated on CloudFront on every move |
| `manifests/…`, `objects/…` | `public, max-age=31536000, immutable` |

## Revocation {#revocation}

The server sends `content.revoke_requested` after the change that caused it
commits. Sent earlier, it could reach the worker while the project still
publishes. The worker takes the project lock, checks publishability again and
skips a project that publishes again by then. It then deletes, in order, the
stream pointers, the manifests and the objects, and invalidates
`/content/<ws>/<project>/*`. Pointers go first so a build stops finding a
bundle before its parts disappear. The bucket is versioned, so a delete leaves
a delete marker.

The publications of a deleted workspace are taken down with the [rest of
it](/developer/workspace-access#deletion), without an event.

## Configuration {#configuration}

The worker publishes only when `CONTENT_DELIVERY_BUCKET` is set and an event
bus is configured. `CONTENT_DELIVERY_BASE_URL`,
`CONTENT_DELIVERY_DISTRIBUTION_ID` and `CONTENT_DELIVERY_S3_ENDPOINT` are
listed under [Content delivery](/server/configuration#content-delivery) in the server
settings.
Credentials come from the default AWS chain.

## Reading a bundle {#reading-a-bundle}

`kapi pull --bundle` reads through `host/venue/bundle.Reader`, below the
license line, and hands the records to the same pull path as a server pull.
The repository's own site builds read their translations this way through
`.github/actions/pull-bundle`.

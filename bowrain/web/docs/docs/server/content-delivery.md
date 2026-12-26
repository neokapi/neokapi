---
title: Content delivery
sidebar_label: Content delivery
description: Publish a project's translations as a public bundle that a build reads without signing in. What makes a project publishable, what a bundle holds, when Bowrain takes it down, and how a build pulls it.
keywords: [content delivery, bundle, publish, cdn, kapi pull --bundle, public project, build, revocation]
---

# Content delivery

With content delivery on, Bowrain publishes a project's translations as a
**bundle** on a public address. A build reads the bundle and writes the
translated files without a Bowrain account, a token or a connection to the
server. A site that builds in CI, or a build that runs where no credentials
should live, takes its translations this way.

A bundle is public: anyone with its address can read it. Delivery is off until
you turn it on, and only a public project can turn it on. The workspace can be
public or private.

## What makes a project publishable {#what-makes-a-project-publishable}

Bowrain publishes a project only while all of these hold:

- The project's visibility is **public**. An *unlisted* project is not
  enough. Only a project in a team workspace can be made public.
- The project is **not archived** and **not deleted**.
- A member has **turned delivery on** for the project. It is off by default.

The workspace's own visibility does not matter. A private workspace can
publish a public project, and its other projects stay private.

Bowrain checks every condition when it builds a bundle and again just before
it makes the bundle the latest one. A project that stops meeting one is not
published, and its bundles are taken down (see
[Taking a bundle down](#taking-a-bundle-down)).

### Turning delivery on {#turning-delivery-on}

Delivery and visibility are set through the API. Turning delivery on or off
needs the **manage project** permission. Workspace owners and admins hold it,
and a [project role](/server/members-and-roles#project-role-templates) can
grant it.

```bash
# Make the project public
curl -X PATCH "$SERVER/api/v1/<workspace>/<project>" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"dashboard_visibility": "public"}'

# Turn delivery on, with a reason the history keeps
curl -X PUT "$SERVER/api/v1/<workspace>/<project>/delivery/opt-in" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"enabled": true, "reason": "Site build reads the bundle"}'
```

`GET` on the same `delivery/opt-in` path returns whether delivery is on
(`enabled`), whether the project's visibility allows it (`public`), and who set
it, when and why. Bowrain keeps each change, so the project has a history of its
delivery settings.

## What a bundle holds {#what-a-bundle-holds}

A bundle holds a stream's translations into every target language of the
project. Each language is published under its **delivery bar**, the standard a
translation must meet to leave Bowrain:

- By default, a translation is published when it has passed its checks, or a
  person has approved it, and no check fails on it. A draft that no run has
  checked yet stays out.
- Bowrain runs the checks again when it builds a bundle, with the terms, the
  voice and the length limits in force at that moment. After your team changes
  a rule, the next bundle leaves out every translation that breaks it, also one
  that nobody has edited since.
- A translation the bar leaves out is not in the bundle. The build keeps the
  source text for that block, the same fallback it uses for a block nobody has
  translated.

A manager can set a stricter or looser bar for one language, for example to
publish only approved translations of a legal page, with
`PUT /api/v1/<workspace>/<project>/delivery/bars/<language>`. A bar can set
the origins it admits (`ai`, `memory`, `human`), the lowest review state, and
whether a failing check holds a translation back. `GET .../delivery/bars`
lists the bars in force.

If the voice that a project or a collection uses no longer exists, Bowrain
can't check the translations there. It then publishes nothing new, and the last
bundle stays in place until you choose another voice.

A bundle has each translation's status and where it came from (AI, content
memory or a person). It never has the name of the person who wrote or approved
one.

## When Bowrain publishes {#when-bowrain-publishes}

Bowrain publishes once the project's main stream is up to date. When a run
finishes and the stream stays quiet for a short while, Bowrain builds a new
bundle and moves the stream's **latest** pointer to it. A stream that stays
busy is not published until it goes quiet, so a build never reads a bundle
taken in the middle of a run.

A manager can also publish at once:

```bash
curl -X POST "$SERVER/api/v1/<workspace>/<project>/delivery/publish" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"stream": "main"}'
```

The server returns `202` when the publication is queued, and `409` when the
project is not publishable.

## Taking a bundle down {#taking-a-bundle-down}

Bowrain takes a project's bundles down when any of these happens:

- A member turns delivery **off**.
- The project is made **private** or **unlisted**.
- The project is **archived** or **deleted**.
- The workspace is **deleted**. This takes down the bundles of every project
  in it.

A change to the workspace's visibility takes nothing down.

New publications stop at once. Bowrain then deletes the published bundles and
clears the cached copies on the delivery network, and retries until that
succeeds. If the project is publishable again by the time the removal runs, for
example because delivery was turned off and on again, the bundles stay.

Once the bundles are gone, a build that reads them finds nothing published and
falls back to the translations it already has (see
[How a build pulls the bundle](#how-a-build-pulls-the-bundle)). Removal never
fails a build.

## How a build pulls the bundle {#how-a-build-pulls-the-bundle}

A build runs `kapi pull --bundle` in the project's checkout. It reads the
bundle from the delivery address and writes each translation through the same
checks and format writers as an ordinary [`kapi pull`](/connect/push-and-pull#what-a-pull-writes). It
reads nothing from the server and needs no sign-in.

```bash
export KAPI_BUNDLE_BASE="https://cdn.bowrain.cloud/content/<workspace id>/<project id>"
kapi pull --bundle latest --locale fr --locale de
```

`latest` reads the newest publication of the stream (`main` unless you pass
`--stream`). `KAPI_BUNDLE_BASE` is the URL of the project's delivery root. You can also
pass the root URL, or the URL or path of one published pointer or manifest,
directly to `--bundle`.

The build never fails because a bundle is missing or late:

- **Published.** The pull writes the bundle's translations and reports
  *Wrote the published translations*.
- **Not published, taken down, or unreachable.** The pull writes the
  translations of the last bundle it read, when it has them. With none, it
  writes nothing, and every file keeps what the checkout holds. A CI runner
  starts empty, so set a file with `--last-known` and cache it between runs.
- **Damaged.** A bundle whose content does not match its recorded digest, or
  one published for a different project, fails the pull.

With `kapi pull --json`, `level` shows what was written: `bundle`,
`last-known` or `source`. Add `--fail-on-unwritten` when a build should stop
rather than ship with no translations at all.

## The delivery address {#the-delivery-address}

A project's bundles sit under one root on Bowrain Cloud's delivery network:

```text
https://cdn.bowrain.cloud/content/<workspace id>/<project id>/
  streams/<stream>/latest.json     the stream's latest publication
  manifests/<digest>.json          one publication: its languages and files
  objects/<aa>/<bb>/<digest>       the translations, by content digest
```

The root uses ids, not names, so renaming a workspace or project keeps the
address. The project id is the last segment of the `server.url` in the
project's `kapi.yaml`. The workspace id is the `id` that
`GET /api/v1/<workspace>` returns.

Only `latest.json` changes. It is cached for a minute and refreshed on every
publication. Manifests and objects never change once written, so a build can
cache them indefinitely. A self-hosted server publishes under the address its
operator configures; see
[Configuration](/server/configuration#worker-environment-variables).

## Related {#related}

- [`kapi pull`](/connect/push-and-pull#what-a-pull-writes): every source a pull reads, and how it falls back
- [Review](/server/review): ship states, and the approvals a delivery bar can require
- [How content stays up to date](/server/staying-up-to-date): the runs that bring a stream up to date
- [Members and roles](/server/members-and-roles): who holds the manage project permission

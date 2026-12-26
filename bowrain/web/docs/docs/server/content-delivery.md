---
title: Content delivery
sidebar_label: Content delivery
description: Publish a project's translations at a public address, so that a website can take them when it is built, with no account. How to turn it on, what is published, and how a build reads it.
keywords: [content delivery, bundle, publish, cdn, kapi pull --bundle, public project, build, revocation]
---

# Content delivery

Bowrain can publish a project's translations at a public address. A website or an app
then takes them when it is built, without a Bowrain account, a token or a connection
to the server. What Bowrain publishes is called a **bundle**.

**Anybody who has the address can read a bundle.** Bowrain publishes nothing until you
turn delivery on, and only a public project can turn it on.

## Turn it on {#turning-delivery-on}

<span id="what-makes-a-project-publishable"></span>The project must be **public**, which
only a project of a team workspace can be. Unlisted is not enough. It must not be
archived or deleted. The workspace itself can stay private, and so can its other
projects.

An owner or an admin of the workspace turns it on through the API, or somebody whose
[role in the project](/server/members-and-roles#project-role-templates) allows them to
manage it:

```bash
# Make the project public
curl -X PATCH "$SERVER/api/v1/<workspace>/<project>" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"dashboard_visibility": "public"}'

# Turn delivery on. The reason is kept with the change
curl -X PUT "$SERVER/api/v1/<workspace>/<project>/delivery/opt-in" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"enabled": true, "reason": "The website reads it"}'
```

## Read it in a build {#how-a-build-pulls-the-bundle}

Run `kapi pull --bundle` in the project's folder. It writes the translated files as
[`kapi pull`](/connect/push-and-pull#what-a-pull-writes) does, and needs no sign-in:

```bash
export KAPI_BUNDLE_BASE="https://cdn.bowrain.cloud/content/<workspace id>/<project id>"
kapi pull --bundle latest --locale fr --locale de
```

A build doesn't fail because a bundle is missing:

| The bundle is | What the pull does |
| --- | --- |
| Published | Writes the translations: `Wrote the published translations` |
| Not published, taken down, or out of reach | Writes those of the last bundle it read: `Wrote the last known translations`. With none, it changes no file |
| Damaged, or from another project | Fails |

A build machine starts empty, so it has no last bundle. Name a file with
`--last-known`, and keep it between builds. To stop a build that gets no translations,
add `--fail-on-unwritten`. With `--json`, `level` has what was written: `bundle`,
`last-known` or `source`.

## What is published {#what-a-bundle-holds}

A bundle has the translations of every language of the project. A translation is
published when it has passed its checks, or somebody has approved it, and no check
fails on it. Everything else stays in the source language.

Bowrain checks again before it publishes, by the rules your team has at that moment. If
you change a rule, translations that break it stay out of the next bundle.

If the voice of the project or of one of its collections has been deleted, Bowrain
can't check. It publishes nothing new, and the last bundle stays until you choose
another voice.

A bundle shows whether AI, the content memory or a person made each translation. It
never has the name of a person.

### Ask for more, or less, in one language {#delivery-bars}

You can publish only approved translations of one language, for example for legal
pages:

```bash
curl -X PUT "$SERVER/api/v1/<workspace>/<project>/delivery/bars/de" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"min_review": "established", "no_failing_checks": true, "reason": "Legal"}'
```

| Field | What it sets |
| --- | --- |
| `min_review` | `established` publishes approved translations only. `translated`, the default, also publishes those that passed their checks. `draft` publishes drafts too |
| `no_failing_checks` | `true`, the default, keeps back a translation with a failed check. Send it each time: without it, the call sets `false` |
| `origins` | Publishes only translations made by these: `ai`, `memory`, `human`. Empty allows all |

## When it changes {#when-bowrain-publishes}

<span id="taking-a-bundle-down"></span>

| What happens | What Bowrain does |
| --- | --- |
| A run ends, and nothing new arrives for a short while | Publishes a new bundle of the project's main stream |
| Somebody publishes through the API | Publishes at once |
| Delivery is turned off | Takes the bundles down |
| The project is made private or unlisted, archived or deleted | Takes the bundles down |
| The workspace is deleted | Takes down the bundles of all its projects |
| The workspace is made private or public | Nothing |

A project that is always busy publishes nothing until it is quiet, so a build never
gets half of a run. When Bowrain takes bundles down, it also clears the copies on the
delivery network. A site that is built already keeps the translations it has.

## Addresses and API {#the-delivery-address}

On Bowrain Cloud, a project's bundles are under one address:

```text
https://cdn.bowrain.cloud/content/<workspace id>/<project id>/
  streams/<stream>/latest.json     which bundle is the latest
  manifests/<digest>.json          one bundle: its languages and files
  objects/<aa>/<bb>/<digest>       the translations
```

The project id is the last part of `server.url` in the project's `kapi.yaml`. The
workspace id is the `id` in the answer of `GET /api/v1/<workspace>`. Both stay the same
when you rename the workspace or the project. Only `latest.json` ever changes. It can be
a minute old.

| Call, after `/api/v1/<workspace>/<project>` | What it does |
| --- | --- |
| `GET /delivery/opt-in` | Shows whether delivery is on, whether the project is public, and who turned it on, when and why |
| `PUT /delivery/opt-in` | Turns it on or off |
| `GET /delivery/bars` | Lists the settings of each language |
| `PUT /delivery/bars/<language>` | Changes them for one language |
| `POST /delivery/publish` | Publishes now: `{"stream": "main"}`. Answers `202`, or `409` if the project can't be published |

On [your own server](/server/configuration#content-delivery), the operator sets the address.

## Related {#related}

- [What push and pull do](/connect/push-and-pull): everything a pull writes
- [How content stays up to date](/server/staying-up-to-date): what a run does
- [Review](/server/review): approve a translation

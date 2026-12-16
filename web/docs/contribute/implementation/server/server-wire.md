---
sidebar_position: 1
id: server-wire
title: "The server venue wire"
description: "Implementation note on the HTTP wire between kapi's venue client (host/venue/client, host/venue/auth) and a server venue: route prefixes and authorization, sign-in, projects and workspaces, the push and pull routes and their bodies, streams, convergence, context objects, the read views, error bodies and the fallbacks an older server triggers."
architecture:
  - ../../architecture/server/the-server-venue.md
  - ../../architecture/server/push-and-pull.md
  - ../../architecture/server/streams-and-previews.md
  - ../../architecture/server/server-convergence.md
keywords: [server venue, wire, REST, host/venue/client, push init, push commit, upload grant, tree, ref, pull, streams, tags, convergence, SSE, context objects, error envelope, implementation note]
---

# The server venue wire

Implements [the server venue](../../architecture/server/the-server-venue.md), [push, pull and the sync tree](../../architecture/server/push-and-pull.md), [streams and previews](../../architecture/server/streams-and-previews.md) and [convergence on the server](../../architecture/server/server-convergence.md).

This note lists what the venue client in `host/venue/client` and
`host/venue/auth` sends to a server and what it reads back, at field level. The
Go types named here are the source of truth, and every body is JSON unless
stated.

## Base, prefixes and authorization {#base}

Every route sits under `<server>/api/v1`. A project route has one of two
prefixes:

| Prefix | Used for | Authorization |
| --- | --- | --- |
| `/api/v1/<ws>/<project>` | a project in a workspace (`<ws>` is the workspace slug) | `Authorization: Bearer <access token or API token>` |
| `/api/v1/projects/<project>` | a project in no workspace, or a token holder who knows no slug | `Authorization: ClaimToken <claim token>`, or a bearer token |

Below, `<P>` is the project prefix and `<ref>` is the stream name, path-escaped,
`main` by default. Sync routes sit under `<P>/sync/<ref>` and asset routes under
`<P>/assets/<ref>`. A stream is always a path segment, never a header.

A request answered 401 is refreshed once (see [Sign-in](#sign-in)) and sent
again with its body. A redirect to another scheme or host is refused while a
token is held.

## Sign-in {#sign-in}

| Route | Method | Body and answer |
| --- | --- | --- |
| `/api/v1/auth/device/start` | POST, form | `client_id=kapi-cli` → `{device_code, user_code, verification_uri, expires_in, interval}` (RFC 8628) |
| `/api/v1/auth/device/poll` | POST, form | `client_id`, `device_code`, `grant_type=urn:ietf:params:oauth:grant-type:device_code` → `{access_token, token_type, refresh_token, expires_in, id_token}`; `error` = `authorization_pending`, `slow_down` or `expired_token` while not done |
| `/api/v1/auth/desktop/login` | GET, browser | query `redirect_uri` (loopback), `code_challenge`, `code_challenge_method=S256`, `state`, `response_mode=code`; the server redirects to `redirect_uri` with `code` and `state`, or `error` |
| `/api/v1/auth/desktop/token` | POST | `{code, code_verifier, redirect_uri}` → the token answer above |
| `/api/v1/auth/refresh` | POST | `{refresh_token}` → `{access_token, refresh_token}`; any non-200 ends the sign-in |
| `/api/v1/auth/me` | GET | `{id, email, name, avatar_url}` |

The refresh token is single use. kapi refreshes once for all requests that
meet an expired token together, and rereads the keychain before refreshing.

## Projects, workspaces and tokens {#projects}

| Route | Method | Body and answer |
| --- | --- | --- |
| `/api/v1/workspaces` | GET | `[{id, name, slug, type}]` the caller may use |
| `/api/v1/workspaces` | POST | `{name, slug}` → a workspace |
| `/api/v1/join/<invite code>` | POST | joins a workspace |
| `/api/v1/projects/anonymous` | POST, no auth | `{id?, context_key?, name, default_source_language, target_languages?, email?}` → `{project_id, context_key, claim_token}` |
| `/api/v1/<ws>/projects` | POST | the same fields → `{id, workspace_slug, context_key}` |
| `/api/v1/projects/claim` | POST | `{claim_token}` → `{project_id, workspace_slug}` |
| `/api/v1/projects/<project>` | GET, DELETE | `{id, name, default_source_language, target_languages, workspace_id}` |
| `<P>` | GET | `{id, name, default_source_language, target_languages, properties}` |
| `/api/v1/<ws>/<project>?view=summary` | GET | carries `context_key`, the key the checkout adopts |
| `/api/v1/<ws>/tokens` | GET, POST | `{name, expire_days?, tool_name?}` → `{id, name, tool_name, token_prefix, token, scopes, expires_at, created_at}`; the plaintext token is in the create answer only |
| `/api/v1/<ws>/tokens/<id>` | DELETE | |

A project create keeps the `id` it is sent when the server accepts it, and
answers an `id` it already holds with that project. `properties` carries
settings a person sets on the server, such as `redraft_on_contract_change`
(`venue.PropertyRedraftOnContractChange`).

## The tree and the ref {#tree-and-ref}

| Route | Method | Body and answer |
| --- | --- | --- |
| `<P>/sync/<ref>/tree` | GET, or POST with `{scope: [...]}` | `{ref, root_hash, items: [{path, id, keys, content, record, context}]}` (`client.TreeResponse`, `venue.TreeItem`) |
| `<P>/sync/<ref>/tree?overlay=1` | as above | the preview tree: main's items with the preview stream's items over them |
| `<P>/sync/<ref>/ref` | GET | `{content, context, terms, decisions}` (`ref.Ref`) |

A scope travels in the body because a long one passes URL length limits. A
server that answers the POST with 404 or 405 is sent the scope as repeated
`scope` query parameters.

## Push {#push}

### Init {#push-init}

`POST <P>/sync/<ref>/push/init` with `client.PushInitRequest`:

| Field | Meaning |
| --- | --- |
| `project_id`, `stream` | the target |
| `item_hashes`, `root_hash` | change indicators over the changed subset, never a whole-project Merkle root |
| `context_hash` | `venue.ContextHashOf` the declared collections; empty when the push makes no claim about them |
| `collections` | the collection names the recipe declares |
| `content_model_epoch`, `allow_model_downgrade` | the producer's epoch, and `--force` |
| `source_language` | the language source revisions were taken under |
| `preview`, `origin` | a preview push and its origin `{kind, ref}` |

The answer, `client.PushInitResponse`:

| Field | Meaning |
| --- | --- |
| `upload_id` | names the push in the routes that follow |
| `status` | `unchanged` or `diff_computed` |
| `context_changed` | the declared context differs from the server's |
| `undeclared_collections` | recipe-owned collections the push no longer declares; reported only |
| `transport` | `direct` (presigned uploads) or `proxy` (through the API) |
| `ref` | the stream's freshness ref; the commit asserts it |
| `parts` | the parts applied beside content: `terms`, `context_objects` |

`changed_items`, `new_items`, `deleted_items` and `unchanged_item_count` may be
present; the client reads none of them.

### Upload {#push-upload}

`POST <P>/sync/<ref>/push/uploads` with `{hashes: [...]}` answers
`{transport, urls: {hash: url}, have: [hash]}`. A hash in `have` is not sent
again. A hash in `urls` is sent with `PUT <url>`, `Content-Type:
application/octet-stream` and no authorization header. With proxy transport,
or when the grant route is missing, each chunk goes to
`PUT <P>/sync/<ref>/push/chunks/<upload id>/<index>`.

A chunk is a protobuf `SyncChunk` (`core/proto/sync/v1`) with `content_type`
`blocks` and at most 500 blocks, optionally zstd-compressed. Its hash is the
SHA-256 of the bytes sent. Through the proxy a chunk stays under 2 MiB.

### Commit {#push-commit}

`POST <P>/sync/<ref>/push/commit` with `client.PushCommitRequest`:

| Field | Meaning |
| --- | --- |
| `upload_id`, `project_id`, `stream`, `workspace_slug`, `actor_id` | the push |
| `chunks` | `[{index, content_type, hash, record_count, byte_size}]` |
| `items` | `[{name, format, block_index_json, preview_html, collection}]`, aligned with `SyncItemMeta` |
| `scope`, `tree` | `venue.Scope` and `venue.Tree` ([Push, pull and the sync tree](../../architecture/server/push-and-pull.md#the-scope)) |
| `block_property_keys` | the property keys this producer's readers emit |
| `contexts` | `SyncContextEntry` list, sent only when `context_changed` |
| `decisions` | `venue.UnitDecision` list |
| `writes` | `venue.EditionWrite` list |
| `terms` | `client.TermsEdits`: concept and relation edits, and a governed `proposal` with `expected_terms_ref` |
| `context_objects` | `[{name, data}]`, data base64 |
| `expected_ref` | the compare-and-swap ref |
| `content_model_epoch` | recorded on the stream once committed |
| `preview`, `origin`, `head` | a preview push |

The answer is 202 with `{stored, new_cursor, push_id, governance}`.
`governance` is `venue.PushGovernance`, the verdicts the server already knows
it will refuse.

### Status {#push-status}

`GET <P>/sync/<ref>/status?push_id=<id>` answers `client.PushStatusResponse`:
`status` (`no_jobs`, `in_progress`, `completed`, `failed`), job counts,
`reason` for a failure, `governance` (`venue.PushGovernance`: `refusals`,
`units`, `units_truncated`, `proposed`), and `terms` and `ledger` (the
outcomes of the push's parts) once applied. The push id `unchanged` names a
push the negotiation ended; there is nothing to ask about.

## Pull {#pull}

`GET <P>/sync/<ref>/pull?cursor=<n>&limit=<n>&locales=<a,b>&at=<tag>` with
`Accept-Encoding: zstd, gzip`. The answer, `client.RichPullResponse`, may be
zstd-encoded:

| Field | Meaning |
| --- | --- |
| `cursor`, `has_more` | the next page's cursor, and whether there is one |
| `blocks` | `SyncBlock` list: runs, targets per locale, overlays, skeleton, properties, `unit` |
| `terms`, `media` | terminology and asset entries |
| `contexts` | the project's collections with their `owner`, on every page |
| `decisions` | the decision ledger, on every page |
| `ref` | the stream's ref; absent and empty are different answers |
| `at` | the tag the page was read at; a pull at a tag refuses a page without it |

`GET <P>/sync/<ref>/blocks?item_name=<path>` reads one item's blocks.

Recipe changes approved on the server:

| Route | Method | Answer |
| --- | --- | --- |
| `/api/v1/<ws>/projects/<project>/recipe-changes` | GET | `[{id, path, value, status, created_by, created_at}]`, oldest first; 404 means none |
| `/api/v1/<ws>/projects/<project>/recipe-changes/<id>/applied` | POST | 200 or 204; marking twice is harmless |

## Assets {#assets}

| Route | Method | Body and answer |
| --- | --- | --- |
| `<P>/assets/<ref>/upload-url` | POST | `{blob_key, content_type, size}` → `{upload_url, exists}` |
| `<P>/assets/<ref>` | POST | `client.AssetInput` → `client.AssetResponse` |
| `<P>/assets/<ref>?item_name=<path>` | GET | `{assets: [...]}` |
| `<P>/assets/<ref>/<asset id>/variants` | GET | `{variants: [...]}` |

## Streams {#streams}

| Route | Method | Body and answer |
| --- | --- | --- |
| `<P>/streams` | GET, `?include_archived=true` | `[{name, parent, base_cursor, archived, visibility, description, created_at, created_by, shared_with}]` |
| `<P>/streams` | POST | `{name, parent?, visibility?, description?}` |
| `<P>/streams/<name>/diff` | GET | `{stream_name, parent_name, changes: [{block_id, change_type, old_hash, new_hash}]}` |
| `<P>/streams/<name>/merge` | POST | `{dry_run}` → `{merged_blocks, added_blocks, modified_blocks, removed_blocks}` |
| `<P>/streams/<name>` | DELETE | archives the stream; its history stays |
| `<P>/tags` | POST | `{name, stream, kind: "release"}` → `{name, stream, kind, cursor, snapshot, created_by, created_at}`; kapi reports a tag with `snapshot: false` |

A server removes a preview stream when its pull request closes, and after a
period with no preview push. The server kapi is developed against uses 14 days.

## Convergence {#convergence}

| Route | Method | Body and answer |
| --- | --- | --- |
| `<P>/convergence/estimate?stream=<s>` | GET | `{source: {gate, total, ready, held}, locales: [{locale, pending, via_memory, via_ai, token_estimate}], totals, credits, note}` |
| `<P>/convergence/runs` | POST | `{trigger, locales?, stream?, scope?, confirmed?}` → a run; 201 when started, 200 with the run already going |
| `<P>/convergence/runs?limit=<n>` | GET | runs, newest first |
| `<P>/convergence/runs/<id>` | GET | a run |
| `<P>/convergence/runs/<id>/cancel` | POST | |
| `<P>/convergence/runs/<id>/events` | GET, `Accept: text/event-stream` | the run's events; see below |
| `<P>/convergence/streams/<stream>?limit=1` | GET | the stream state; 404 from a server without it |

A run (`client.ConvergenceRun`) carries `id`, `project_id`, `stream`,
`trigger`, `state` (`running`, `converged`, `parked`, `canceled`, `failed`),
`passes`, `locales` (`convergence.LocaleStanding`), `failing_checks`, `error`,
`stall_reason`, `current_stage`, `current_locale`, `blocked_on_source`,
`created_at` and `finished_at`.

The event stream is server-sent events. Each frame is `id: <seq>` and
`data: <convergence.Event JSON>`. A client that reconnects sends
`Last-Event-ID` with the last id it saw, and the server replays the events
after it. Comment frames keep an idle connection open. The stream ends after
the event whose `type` is `done`; a clean close before it is a dropped
connection, and the client reconnects.

A stream state (`client.ConvergenceStream`) carries `state` (`working`,
`held`, `needs_person`, `behind`, `converged`), `hold_reason`, `work`
(`needs_work`, `unread`, `held`, `held_reasons`, `needs_person`), `languages`
(`[{locale, state}]`, `passed` or `behind`) and `latest_run`.

## Context objects {#context-objects}

The shared context backend
([the context store and graph](../../architecture/context/context-store-and-graph.md#sharing-through-a-backend-and-a-remote))
keeps the context layout's objects at `/api/v1/<ws>/<project>/context/objects`:

| Route | Method | Body and answer |
| --- | --- | --- |
| `…/context/objects?dir=<dir>` | GET | `{names: [...]}`, sorted |
| `…/context/objects/<name>` | GET | the object's bytes |
| `…/context/objects/read?names=<a,b,…>` | GET | framed objects, `Content-Type: application/vnd.kapi.context-objects` |
| `…/context/objects` | POST | `{objects: [{name, data}]}`, data base64; one transaction per batch |

A read asks for at most 200 names and about 6 KiB of query. Its answer is a
sequence of frames in name order: a 4-byte big-endian name length, the name, an
8-byte big-endian data length, the data. A frame with name length 0 ends the
answer; a name the project does not hold has no frame.

Refusals carry `code`: `object_exists` (409, a name held with other bytes),
`no_object` (404), `invalid_name` (400), `no_project` (404),
`project_key_mismatch` (409), `checkout_key` (422), `outside_reach` (403),
`invalid_segment` (400), `operation_conflict` (409) and `governance_moved`
(409).

## Read views {#read-views}

Kapi Desktop shows a connected project as the server sees it, through four
routes that answer the screen types in `host/screens`:

| Route | Answer |
| --- | --- |
| `<P>/map/<ref>` | the Overview (`OverviewSummaryDTO`) |
| `<P>/reader/<ref>?item=<path>` | one item in the Reader (`ReaderFileDTO`) |
| `<P>/rules/<ref>/decide` | questions waiting for a decision (`RulesDecideViewDTO`) |
| `<P>/rules/<ref>/kept` | the rules in force and who kept each (`KeptRuleDTO` list) |

The workspace's terms are read and curated under `/api/v1/<ws>/concepts`,
`/api/v1/<ws>/changesets` and `/api/v1/<ws>/graph`. `client/knowledge.go` names
each route beside the method that calls it. A governed edit sent to an
ordinary route is answered 409; it belongs in a change set.

## Errors {#errors}

A refusal carries a JSON body `{"error": <code>, "message": <sentence>,
"reference": <request id>, …}`. `client.StatusError` decodes it, and treats a
4xx other than 408 and 429 as permanent. Codes a client meets:

| Code | Status | Meaning |
| --- | --- | --- |
| `governance_moved` | 409 | a compare-and-swap failed; the body names `component` |
| `ai_unavailable` | 503 | the AI provider is down; `Retry-After` says when to ask again |
| `authorization_pending`, `slow_down`, `expired_token` | 4xx | device-grant polling, as RFC 8628 names them |
| the context object codes | as listed | see [Context objects](#context-objects) |

The refusals of a push (an older content-model epoch, a source-language
mismatch, a preview into the wrong stream kind) are 400 or 409 with a sentence
a person reads.

## What an older server triggers {#fallbacks}

| When the server | kapi |
| --- | --- |
| answers 404 or 405 to `POST …/tree` | sends the scope in the query |
| fails the upload grant | uploads through the proxy route |
| names no `parts` at init | refuses a push that carries terms or context objects |
| answers 404 or 405 to `…/context/objects/read` | reads objects one at a time |
| answers 404 to `…/recipe-changes` | reads that nothing is pending |
| answers 404 to `…/convergence/streams/<s>` | reads the run list instead |
| omits `ref` | treats the ref as not reported, never as empty |
| omits `at` on a pull at a tag | refuses the page |
| makes a tag with `snapshot: false` | reports that a pull at that tag cannot be read |

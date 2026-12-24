---
sidebar_position: 1
id: server-wire
title: "The server protocol wire"
description: "Implementation note on the HTTP wire between kapi's server client (host/venue/client, host/venue/auth) and a server: route prefixes and authorization, sign-in, projects and workspaces, the push and pull routes and their bodies, streams, runs of the update loop, context objects, the read views, error bodies, and the fallbacks kapi uses with an older server."
architecture:
  - ../../architecture/server/server-protocol.md
  - ../../architecture/server/push-and-pull.md
  - ../../architecture/server/streams-and-previews.md
  - ../../architecture/server/server-convergence.md
keywords: [server protocol, wire, REST, host/venue/client, push init, push commit, upload grant, tree, ref, pull, streams, tags, update loop, runs, SSE, context objects, error envelope, implementation note]
---

# The server protocol wire

Implements [the server protocol](../../architecture/server/server-protocol.md), [push, pull and the sync tree](../../architecture/server/push-and-pull.md), [streams and previews](../../architecture/server/streams-and-previews.md) and [the update loop on the server](../../architecture/server/server-convergence.md).

This note lists what the server client in `host/venue/client` and
`host/venue/auth` sends to a server and what it reads back, at field level. The
Go types listed here are the source of truth. Every body is JSON unless
stated otherwise.

## Base, prefixes and authorization {#base}

Every route is under `<server>/api/v1`. A project route has one of two
prefixes:

| Prefix | Used for | Authorization |
| --- | --- | --- |
| `/api/v1/<ws>/<project>` | a project in a workspace (`<ws>` is the workspace slug) | `Authorization: Bearer <access token or API token>` |
| `/api/v1/projects/<project>` | a project in no workspace, or a token holder without the workspace slug | `Authorization: ClaimToken <claim token>`, or a bearer token |

Below, `<P>` is the project prefix and `<ref>` is the stream name, path-escaped,
`main` by default. Sync routes are under `<P>/sync/<ref>` and asset routes under
`<P>/assets/<ref>`. A stream is always a path segment. It is never sent as a header.

When a request gets a 401 response, kapi refreshes the token once (see
[Sign-in](#sign-in)) and sends the request again with its body. While kapi has a
token, it rejects a redirect to another scheme or host.

## Sign-in {#sign-in}

| Route | Method | Body and response |
| --- | --- | --- |
| `/api/v1/auth/device/start` | POST, form | `client_id=kapi-cli` → `{device_code, user_code, verification_uri, expires_in, interval}` (RFC 8628) |
| `/api/v1/auth/device/poll` | POST, form | `client_id`, `device_code`, `grant_type=urn:ietf:params:oauth:grant-type:device_code` → `{access_token, token_type, refresh_token, expires_in, id_token}`; `error` = `authorization_pending`, `slow_down` or `expired_token` while not done |
| `/api/v1/auth/desktop/login` | GET, browser | query `redirect_uri` (loopback), `code_challenge`, `code_challenge_method=S256`, `state`, `response_mode=code`; the server redirects to `redirect_uri` with `code` and `state`, or `error` |
| `/api/v1/auth/desktop/token` | POST | `{code, code_verifier, redirect_uri}` → the token response above |
| `/api/v1/auth/refresh` | POST | `{refresh_token}` → `{access_token, refresh_token}`; any non-200 ends the sign-in |
| `/api/v1/auth/me` | GET | `{id, email, name, avatar_url}` |

The refresh token is single use. When several concurrent requests find an
expired token, kapi refreshes once for all of them. It rereads the keychain
before it refreshes.

## Projects, workspaces and tokens {#projects}

| Route | Method | Body and response |
| --- | --- | --- |
| `/api/v1/workspaces` | GET | `[{id, name, slug, type}]` the caller may use |
| `/api/v1/workspaces` | POST | `{name, slug}` → a workspace |
| `/api/v1/join/<invite code>` | POST | joins a workspace |
| `/api/v1/projects/anonymous` | POST, no auth | `{id?, context_key?, name, default_source_language, target_languages?, email?}` → `{project_id, context_key, claim_token}` |
| `/api/v1/<ws>/projects` | POST | the same fields → `{id, workspace_slug, context_key}` |
| `/api/v1/projects/claim` | POST | `{claim_token}` → `{project_id, workspace_slug}` |
| `/api/v1/projects/<project>` | GET, DELETE | `{id, name, default_source_language, target_languages, workspace_id}` |
| `<P>` | GET | `{id, name, default_source_language, target_languages, properties}` |
| `/api/v1/<ws>/<project>?view=summary` | GET | contains `context_key`, the key the checkout adopts |
| `/api/v1/<ws>/tokens` | GET, POST | `{name, expire_days?, tool_name?}` → `{id, name, tool_name, token_prefix, token, scopes, expires_at, created_at}`; the plaintext token is in the create response only |
| `/api/v1/<ws>/tokens/<id>` | DELETE | |

When the server accepts the `id` in a project create request, the new project
keeps it. A signed-in request can recover the caller's project in the same
workspace. Anonymous creation with an existing id returns a conflict.

An anonymous response includes a `context_key`. The checkout adopts it and
stores the claim token in its sync state. The direct URL
`<server>/projects/<project>` has no workspace for the context object routes.
The first connection skips that read. After a successful `kapi auth claim` in
the project, the recipe points to `<server>/<ws>/<project>` and the checkout
can pull the log on the next sync.

`properties` contains settings a person sets on the server, such as
`redraft_on_contract_change` (`venue.PropertyRedraftOnContractChange`).

## The tree and the ref {#tree-and-ref}

| Route | Method | Body and response |
| --- | --- | --- |
| `<P>/sync/<ref>/tree` | GET, or POST with `{scope: [...]}` | `{ref, root_hash, items: [{path, id, keys, content, record, context}]}` (`client.TreeResponse`, `venue.TreeItem`) |
| `<P>/sync/<ref>/tree?overlay=1` | as above | the preview tree: main's items with the preview stream's items over them |
| `<P>/sync/<ref>/ref` | GET | `{content, context, terms, decisions}` (`ref.Ref`) |

The scope is sent in the body because a long scope exceeds URL length limits.
If the server returns 404 or 405 to the POST, kapi sends the scope as repeated
`scope` query parameters.

## Push {#push}

### Init {#push-init}

`POST <P>/sync/<ref>/push/init` with `client.PushInitRequest`:

| Field | Meaning |
| --- | --- |
| `project_id`, `stream` | the target |
| `item_hashes`, `root_hash` | change indicators over the changed subset, never a whole-project Merkle root |
| `context_hash` | `venue.ContextHashOf` the declared collections; empty when the push does not report them |
| `collections` | the collection names the recipe declares |
| `content_model_epoch`, `allow_model_downgrade` | the producer's epoch, and `--force` |
| `source_language` | the source language at the time the source revisions were taken |
| `preview`, `origin` | a preview push and its origin `{kind, ref}` |

The response, `client.PushInitResponse`:

| Field | Meaning |
| --- | --- |
| `upload_id` | identifies the push in the routes that follow |
| `status` | `unchanged` or `diff_computed` |
| `context_changed` | the declared context differs from the server's |
| `undeclared_collections` | recipe-owned collections missing from the push; reported only |
| `transport` | `direct` (presigned uploads) or `proxy` (through the API) |
| `ref` | the stream's freshness ref; the commit checks it |
| `parts` | the parts applied beside content: `terms`, `context_objects` |

`changed_items`, `new_items`, `deleted_items` and `unchanged_item_count` may be
present. The client reads none of them.

### Upload {#push-upload}

`POST <P>/sync/<ref>/push/uploads` with `{hashes: [...]}` returns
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
| `whole_recipe` | the scope is the whole recipe rather than named paths, so the server reports the items it leaves out |
| `block_property_keys` | the property keys this producer's readers emit |
| `contexts` | `SyncContextEntry` list, sent only when `context_changed` |
| `decisions` | `venue.UnitDecision` list |
| `writes` | `venue.EditionWrite` list |
| `terms` | `client.TermsEdits`: concept and relation edits, and a governed `proposal` with `expected_terms_ref`. A new concept or relation names its `id` |
| `context_objects` | `[{name, data}]`, data base64 |
| `expected_ref` | the compare-and-swap ref |
| `content_model_epoch` | recorded on the stream once committed |
| `preview`, `origin`, `head` | a preview push |

The response is 202 with `{stored, new_cursor, push_id, governance}`.
`governance` is `venue.PushGovernance`: the rejections the server can already
determine at commit time.

### Status {#push-status}

`GET <P>/sync/<ref>/status?push_id=<id>` returns `client.PushStatusResponse`:
`status` (`no_jobs`, `in_progress`, `completed`, `failed`), job counts,
`reason` for a failure, `governance` (`venue.PushGovernance`: `refusals`,
`units`, `units_truncated`, `proposed`), and `terms` and `ledger` (the
outcomes of the push's parts) once applied. In `terms`
(`venue.PushTermsOutcome`), `keeps_ids` says the server holds the direct edits
under the ids the push named, except those listed in `suggested`. The push id
`unchanged` identifies a
push that ended at negotiation. It has no status to query.

Three more fields report the [retired items](../../architecture/server/push-and-pull.md#retired-items).
`retired` and `returned` list item paths in path order. `outside_recipe` is
`{count, items}` for a `whole_recipe` push, where `items` holds the first 20
paths.

The scope carries the checkout's declaration of what it read. `kapi push` sends
a pattern that matched no file, and each missing file git still tracks, as an
exclusion (`!<path>`). The server applies the same rule to the patterns of a
client that does not (`venue.Scope.Enumerated`).

## Bases and merges {#bases-and-merges}

This section implements
[concurrent edits](../../architecture/server/push-and-pull.md#concurrent-edits).

**What kapi keeps.** The checkout's work store (`core/state`) holds one row per
block in a table `venue_block_base`, keyed by venue, item and unit like
`venue_verdict_time`. A row holds digests, not text:

| Column | Digest of |
| --- | --- |
| `record_hash` | the block, as `venue.RecordHash` computes it |
| `source` | the source runs with their codes (`venue.SourceRevision`) |
| `name`, `type` | the block's name and type |
| `properties` | JSON object, one SHA-256 per declared property key |
| `targets` | JSON object, one revision per language, as the server stamps a translation |

An applied push writes the rows of the blocks it sent, from what it sent. A
pull writes the `targets` entry of each translation it writes into a file, and
fills the other columns from the block the page carries. A field with an open
conflict keeps its old digest.

**Init.** A server that merges lists `block_bases` in `parts`. kapi refuses to
commit a content push to a server that does not. The request gains
`sends_bases: true`. The server answers a request without it with 426 and the
code `client_too_old`.

**The block.** `SyncBlock` (`core/proto/sync/v1/sync.proto`) replaces
`expected_hash` (field 17, now reserved) with `base` (field 19), a `BlockBase`
message that carries the columns above. A block with no base row is sent
without `base`.

**Apply.** The worker reads the stored rows on the push's transaction, under
the stream lock. For each pushed block
that has a stored row:

1. If the block has no `base`, it is refused with a message to pull first,
   and nothing of it is applied. A removal without a base is refused the same
   way. The push's other blocks are applied.
2. If the stored record hash equals `base.record_hash`, the pushed block lands.
3. If it equals the pushed block's record hash, nothing changes.
4. Otherwise each field is compared by digest: stored against base, and
   pushed against base. The field takes the side that changed, or the shared
   value when both sides hold the same one. When both changed to different
   values, the stored value stays and a row in `block_conflicts` records the
   clash.

Undeclared properties are copied from the stored row before the merge, as
they are now, so they never clash. Translations merge per language; their
status and decision stay with the [verdict rules](../../architecture/server/push-and-pull.md#verdicts).
A removed block whose stored row differs from its base stays and records a
clash on the field `removed`.

**The answer.** `PushStatusResponse` gains `merges`, a `venue.PushMerges`:

| Field | Meaning |
| --- | --- |
| `merged` | `[{item, unit, fields}]`: blocks where at least one field took the server's value |
| `conflicts` | `[{id, item, unit, field, locale, reason}]`, `reason` = `RefusedConcurrentEdit` |
| `pull_first` | `[{item, unit}]`: blocks the server holds that came without a base, refused unapplied |
| `truncated` | the lists stop at the same limit as `governance.units` |

kapi prints the lists in the push summary, records nothing for a field in
`conflicts` or a block in `pull_first`, and asks for a pull when `pull_first`
is not empty. A pull page marks a block that has an open conflict with
`conflicts: [{id, field, locale}]`, and the pull report and `kapi status` count
them.

**The store.** `block_conflicts` holds `id`, `project_id`, `stream`,
`item_id`, `source_id`, `field`, `locale`, `base_value` (empty when the
history lacks it), `server_value`, `pushed_value`, `pushed_by`, `push_id`,
`created_at`, `status` (`open`, `resolved`), `resolved_by`, `resolution`
(`server`, `pushed`, `edited`) and `resolved_at`. A unique index on the open
rows of (`project_id`, `stream`, `source_id`, `field`, `locale`) keeps one
open conflict per field; a later push updates `pushed_value` in place.

**The review queue.** The server's review inbox
counts open conflicts per project beside the proposed source changes, and the
review queue lists them with the block in its container.
`POST <P>/streams/<s>/conflicts/<id>/resolve` with
`{"keep": "server" | "pushed" | "edited", "value": <runs, for edited>}` takes
the stream's shared write lock, checks the permission of an edit to that
field, writes the chosen value as an ordinary edit with its author in
`block_history`, and closes the conflict.

## Retired items in the store {#retired-items}

The PostgreSQL backend keeps a retired item's row on main with
`items.retired_at` set, because decisions are keyed on the item. The rows of its
blocks move to the reserved stream value `~retired` (`store.StreamRetired`):
`blocks`, `translations`, `annotations`, `overlays_ext`, `block_history`,
`proposed_source_changes` and `pre_reviews`. A read of content names its
stream, so it never meets them. A read of `items` carries the condition
`retired_at IS NULL`.
`TestEveryStoreReadLeavesARetiredItemOut` calls every read method of the store
and fails when one returns a retired item.

A returning file takes its blocks back by key, then by content and context. A
retired block that nothing matches stays under `~retired`, where a later push
of the same words finds it. If main already holds a block at the key, its
translation of a language stands, and the retired one fills a missing language.

`store.PlanReturn` makes these decisions. The push worker returns everything a
push brings back (`PushApplier.ReturnItem`) right after its renames, and before
the review gate. A block written later that would still bring retired content
back fails the push (`StoreBlocksForItem`). A retired row that fills a row main
holds takes, for each language it fills, its history and, under a changed key,
its decision and the record of who wrote it by hand.

Before the gate, the worker reads each pushed file's rows on the same
transaction, under the stream's lock. A block's `expected_hash` is compared with
the hash of its row, found by the row id or by the key the store files the row
under (`source_id`: the block's unit, then its name, then its id). A mismatch
fails the push. Stored properties that the push does not list in
`block_property_keys` are copied onto the block, so a row that returns keeps its
properties. A block of no item names its row by id alone.

The gate then reads, on the push's transaction (`PushApplier.GetBlocks`,
`UnitDecisionsOf`, `EditionWriters` and `LastTargetAuthors`): the live and the
retired rows of each file a push carries, the ledger entry of each unit a
decision names, and who wrote each translation. A withdrawal is refused even
when no row of the block exists. A block of no item names its row by id. On
main, a retired row with that id is judged as the row the block writes, with the
status the ledger gave it while it was retired, unless main holds the id or a
file's rows include it. Permissions and the separation-of-duties mode are
looked up before the transaction (`review.LanguagePermits.Prepare`).

No stream can be named `~retired`. The API, the MCP server, the push worker and
the store refuse it, and the `streams` table has a check constraint. Git refuses
`~` in a branch name, so no branch produces it.

## Pull {#pull}

The [client](https://github.com/neokapi/neokapi/blob/main/host/venue/client/client.go)
sends `GET <P>/sync/<ref>/pull?cursor=<n>` with `Accept-Encoding: zstd, gzip`.
Optional `limit` caps the page size and `locales` lists requested languages,
separated by commas. The three methods select different reads.

| Method | Additional query | Result |
| --- | --- | --- |
| `PullSince` | `decisions_since=<n>` | A live page with decisions from the given ledger position. Zero requests the whole ledger. |
| `Pull` | None | A live page with the whole ledger when available. |
| `PullAt` | `at=<tag>` | A page of the tag's translations. The cursor starts at zero within the tag. |

[`client.RichPullResponse`](https://github.com/neokapi/neokapi/blob/main/host/venue/client/sync_types.go)
has the following fields.

| Field | Meaning |
| --- | --- |
| `cursor`, `has_more` | The next content cursor and whether there is another page. |
| `blocks` | `SyncBlock` records with runs, targets per locale, overlays, skeleton, properties and `unit`. |
| `terms`, `media` | Terminology and asset entries. |
| `contexts` | Available collections with their `owner`, on every live page. |
| `decisions` | The records for this read, which can include records already seen. |
| `decisions_position` | An opaque positive `int64` to pass as `decisions_since` on the next request. |
| `ref` | The stream's ref on the last live page when available. An absent ref leaves prior observations alone. An empty context or decisions component of a supplied ref clears that observation. |
| `at` | The requested tag. `PullAt` rejects a missing or different value. |

The PostgreSQL reader selects rows with `written_xid >= decisions_since`
and returns the snapshot's `xmin`. A transaction still open at the read
can commit afterwards and appear in the next read. This inclusive bound
can repeat rows. A malformed or negative input, zero, or a position beyond
the snapshot's `xmax` requests the whole ledger.

When a client omits `decisions_since` or a store supports only whole-ledger
reads, the server returns the available ledger without a position. A
failed ledger read leaves both decision fields absent. The server can
still deliver the content. The [checkout](../context/checkout-state.md#resuming-a-live-pull)
then asks for the whole ledger on its next pull.

`GET <P>/sync/<ref>/blocks?item_name=<path>` reads one item's blocks.

Recipe changes approved on the server:

| Route | Method | Response |
| --- | --- | --- |
| `/api/v1/<ws>/projects/<project>/recipe-changes` | GET | `[{id, path, value, status, created_by, created_at}]`, oldest first; 404 means none |
| `/api/v1/<ws>/projects/<project>/recipe-changes/<id>/applied` | POST | 200 or 204; marking twice is harmless |

## Assets {#assets}

| Route | Method | Body and response |
| --- | --- | --- |
| `<P>/assets/<ref>/upload-url` | POST | `{blob_key, content_type, size}` → `{upload_url, exists}` |
| `<P>/assets/<ref>` | POST | `client.AssetInput` → `client.AssetResponse` |
| `<P>/assets/<ref>?item_name=<path>` | GET | `{assets: [...]}` |
| `<P>/assets/<ref>/<asset id>/variants` | GET | `{variants: [...]}` |

## Streams {#streams}

| Route | Method | Body and response |
| --- | --- | --- |
| `<P>/streams` | GET, `?include_archived=true` | `[{name, parent, base_cursor, archived, visibility, description, created_at, created_by, shared_with}]` |
| `<P>/streams` | POST | `{name, parent?, visibility?, description?}` |
| `<P>/streams/<name>/diff` | GET | `{stream_name, parent_name, changes: [{block_id, change_type, old_hash, new_hash}]}` |
| `<P>/streams/<name>/merge` | POST | `{dry_run}` → `{merged_blocks, added_blocks, modified_blocks, removed_blocks}` |
| `<P>/streams/<name>` | DELETE | archives the stream; its history stays |
| `<P>/tags` | POST | `{name, stream, kind: "release"}` → `{name, stream, kind, cursor, snapshot, created_by, created_at}`; kapi reports a tag with `snapshot: false` |

A server removes a preview stream when its pull request closes, and after a
period with no preview push. The reference server that kapi is developed against
uses 14 days.

## Runs {#convergence}

| Route | Method | Body and response |
| --- | --- | --- |
| `<P>/convergence/estimate?stream=<s>` | GET | `{source: {gate, total, ready, held}, locales: [{locale, pending, via_memory, via_ai, token_estimate}], totals, credits, note}` |
| `<P>/convergence/runs` | POST | `{trigger, locales?, stream?, scope?, confirmed?}` → a run; 201 when started, 200 with the run already going |
| `<P>/convergence/runs?limit=<n>` | GET | runs, newest first |
| `<P>/convergence/runs/<id>` | GET | a run |
| `<P>/convergence/runs/<id>/cancel` | POST | |
| `<P>/convergence/runs/<id>/events` | GET, `Accept: text/event-stream` | the run's events; see below |
| `<P>/convergence/streams/<stream>?limit=1` | GET | the stream state; 404 from a server without it |

A run (`client.ConvergenceRun`) contains `id`, `project_id`, `stream`,
`trigger`, `state` (`running`, `converged`, `parked`, `canceled`, `failed`),
`passes`, `locales` (`convergence.LocaleStanding`), `failing_checks`, `error`,
`stall_reason`, `current_stage`, `current_locale`, `blocked_on_source`,
`created_at` and `finished_at`.

The event stream is server-sent events. Each frame is `id: <seq>` and
`data: <convergence.Event JSON>`. A client that reconnects sends
`Last-Event-ID` with the last id it saw, and the server replays the events
after it. Comment frames keep an idle connection open. The stream ends after
the event whose `type` is `done`. A clean close before that event counts as a
dropped connection, and the client reconnects.

A stream state (`client.ConvergenceStream`) contains `state` (`working`,
`held`, `needs_person`, `behind`, `converged`), `hold_reason`, `work`
(`needs_work`, `unread`, `held`, `held_reasons`, `needs_person`), `languages`
(`[{locale, state}]`, `passed` or `behind`) and `latest_run`.

## Context objects {#context-objects}

The shared context backend
([the context store and graph](../../architecture/context/context-store-and-graph.md#sharing-through-a-backend-and-a-remote))
stores the context layout's objects at `/api/v1/<ws>/<project>/context/objects`:

| Route | Method | Body and response |
| --- | --- | --- |
| `…/context/objects?dir=<dir>` | GET | `{names: [...]}`, sorted |
| `…/context/objects?dir=<dir>&since=<position>` | GET | `{names: [...], position, changes}` |
| `…/context/objects/<name>` | GET | the object's bytes |
| `…/context/objects/read?names=<a,b,…>` | GET | framed objects, `Content-Type: application/vnd.kapi.context-objects` |
| `…/context/objects` | POST | `{objects: [{name, data}]}`, data base64; one transaction per batch. 204, or 200 `{terms, left_to_review}` when the batch left something to a reviewer |

A list with `since`, empty or not, returns the `position` to send next time.
With `changes: true`, `names` contains only the objects created since the
position in the request. Without it, `names` is the whole directory: `since`
was empty, or the server does not recognise the position. A position is opaque
to the client. The PostgreSQL store uses a transaction id
(`context_objects.written_xid`), as it does for the decision ledger, so a write
that commits late is still listed. An object can be listed twice.

In a 200 answer to a write, `terms` is the push's terms outcome
(`venue.PushTermsOutcome`), or null when nothing of the pusher's waits for
review. Its `changeset_id` names the pusher's open change-set for the project and
`waiting` names every governed term of theirs that waits in it, not only those
of this batch. The client keeps the latest answer of a sync
(`contextremote.Remote.WaitingForReview`), and the review page is
`<server>/<ws>/context/changes/<changeset_id>`. The change-set holds the
release as one `log.release` operation, `{project_id, ops, changes, digest}`,
which only the server writes: a client operation of that type is refused.

`left_to_review` names, by what they say, the rules that a decision in this
batch was about when the server recorded that decision as a suggestion because
[somebody else's change to the rule waits](../../architecture/context/terms.md#governed-writes-in-a-shared-log).
The ledger outcome of a content push (`venue.PushLedgerOutcome`) carries the
same list. `kapi context sync`, `kapi push` and `kapi up` print it.

A read requests at most 200 names and about 6 KiB of query. The response is a
sequence of frames in name order: a 4-byte big-endian name length, the name, an
8-byte big-endian data length, the data. A frame with name length 0 ends the
response. A name that does not exist in the project has no frame.

Rejections contain a `code`: `object_exists` (409, the name exists with other bytes),
`no_object` (404), `invalid_name` (400), `no_project` (404),
`project_key_mismatch` (409), `checkout_key` (422), `outside_reach` (403),
`invalid_segment` (400), `operation_conflict` (409) and `governance_moved`
(409).

## Read views {#read-views}

Kapi Desktop shows a connected project as it is on the server, through four
routes that return the screen types in `host/screens`, and one that returns a
passage:

| Route | Response |
| --- | --- |
| `<P>/map/<ref>` | the Overview (`OverviewSummaryDTO`) |
| `<P>/reader/<ref>?item=<path>` | one item in the Reader (`ReaderFileDTO`) |
| `<P>/rules/<ref>/decide` | questions waiting for a decision (`RulesDecideViewDTO`) |
| `<P>/rules/<ref>/kept` | the rules in force and who kept each (`KeptRuleDTO` list) |
| `POST` [the passage route](../surfaces/passages.md#a-stream) | a place in its document (`passage.Passage`) |

The web application also counts what a form a person types would turn into a
finding: `POST <P>/rules/<ref>/decide/consequence` with `{"id", "form"}` in the
body.

#### Count over a stream {#decide-counts}

A count reads the source text of every block of the stream, one row at a time,
and keeps the texts that may write one of the wordings asked about. With
`?counts=false` the `decide` route answers without it. It then reads the first
50 files the suggestions were seen in, and marks each question with a count to
come `uncounted`.

Requests that ask about the same wordings of the same stream while the texts are
being read share one read. A server process runs two such reads at a time, and
the others wait. The read holds texts and no answer: what a member may see is
decided for each request. It ends when the last request that waits for it does,
and a request its client closed is logged with status 499.

The workspace's terms are read and curated under `/api/v1/<ws>/concepts`,
`/api/v1/<ws>/changesets` and `/api/v1/<ws>/graph`. `client/knowledge.go` lists
each route beside the method that calls it. A governed edit sent to an
ordinary route gets a 409 response. Governed edits go in a change set.

## Errors {#errors}

A rejection has a JSON body `{"error": <code>, "message": <sentence>,
"reference": <request id>, …}`. `client.StatusError` decodes it, and treats a
4xx other than 408 and 429 as permanent. Codes a client can receive:

| Code | Status | Meaning |
| --- | --- | --- |
| `client_too_old` | 426 | the push sends no block bases; update kapi |
| `governance_moved` | 409 | a compare-and-swap failed; the body contains `component` |
| `ai_unavailable` | 503 | the AI provider is down; `Retry-After` gives the time to retry |
| `authorization_pending`, `slow_down`, `expired_token` | 4xx | device-grant polling, as defined in RFC 8628 |
| the context object codes | as listed | see [Context objects](#context-objects) |

A push can be rejected for an older content-model epoch, a source-language
mismatch, or a preview into the wrong stream kind. These rejections are 400 or
409 with a message for a person to read.

## Fallbacks for older servers {#fallbacks}

| When the server | kapi |
| --- | --- |
| returns 404 or 405 to `POST …/tree` | sends the scope in the query |
| fails the upload grant | uploads through the proxy route |
| returns no `parts` at init | rejects a push that contains terms or context objects |
| omits `block_bases` from `parts` | refuses to push content, and names the update the server needs |
| omits `keeps_ids` for the terms it applied | sends the new concepts and relations again until a pull |
| returns 404 or 405 to `…/context/objects/read` | reads objects one at a time |
| returns no `position` for a list with `since` | compares the whole list on every pull |
| returns 404 to `…/recipe-changes` | treats it as nothing pending |
| returns 404 to `…/convergence/streams/<s>` | reads the run list instead |
| omits `ref` | treats the ref as not reported, and never as empty |
| omits `at` on a pull at a tag | rejects the page |
| makes a tag with `snapshot: false` | reports that a pull at that tag cannot be read |

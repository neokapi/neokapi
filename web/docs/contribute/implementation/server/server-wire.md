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

### Repeated requests {#repeated-requests}

`client.WithRepeats` puts the repeats in the context of a command, and every
request under that context uses them (`client/repeat.go`). `kapi push`, `kapi
pull` and `kapi up` set it, on their own and in the plugin's daemon
([a short absence of the server](../../architecture/server/push-and-pull.md#short-absence)).

| Value | Default |
| --- | --- |
| first pause | 1 second, then twice as long each time |
| longest pause | 20 seconds |
| limit | 2 minutes from the first request that failed |

A request is repeated after a 502, 503 or 504 whose body is not the server's own
[error](#errors), after any of the three with a `Retry-After` in seconds, and
after a connection that was refused, reset or closed. An address that does not
resolve and a TLS error are not repeated. The response to a repeatable request
is read to its end before the command gets it, up to 32 MiB, so a connection
that breaks within the response counts too.

`GET` requests are repeated. A method that writes marks its request with
`sameEffect` when the server applies it once however often it arrives:

| Request | Marked |
| --- | --- |
| `…/push/init`, `…/push/uploads`, chunk and asset uploads, `POST …/tree`, `POST …/wordings` | yes |
| `…/push/commit` | when init returned `commit_once` |
| the record of an asset | on `main`; another stream gets a second row |
| `…/context/objects`, `…/recipe-changes/<id>/applied` | yes |
| the start and the cancellation of a run | yes |
| `/api/v1/auth/refresh` | no; a refresh token that arrives twice revokes the sign-in |
| projects, claims, streams, tags, tokens, concepts and change sets | no |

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
| `/api/v1/projects/claim` | POST | `{claim_token}` → `{project_id, workspace_slug}`; see [Claiming a project](#claim) |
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
the project, `kapi.yaml` points to `<server>/<ws>/<project>` and the checkout
can pull the log on the next sync.

`properties` contains settings a person sets on the server, such as
`redraft_on_contract_change` (`venue.PropertyRedraftOnContractChange`).

### Claiming a project {#claim}

The project and its claim token are in two stores, so a claim runs in steps that
can each be repeated:

1. Read the token, and the person's own workspace.
2. Move the project there. The edit locks the project's row, so of two people
   with one token the first gets the project.
3. Record who redeemed the claim. That person continues the writer ids the
   checkout pushed under.
4. Add what a project created in a workspace has: the default collection, and
   the person as a member who can review.
5. Delete the token.

A step that fails gives `project_claim_failed`, and the next attempt goes
through the steps again. `Server.openClaim` resolves the token for every other
request. It rejects a token whose project is in a workspace, so a claim that
stopped after step 2 leaves nothing open.

`kapi auth claim` reads the response:

| Response | Status | What kapi does |
| --- | --- | --- |
| `invalid claim token`, `claim token expired` | 400 | looks for the project in the person's workspaces and connects the checkout to it, or prints how to start again |
| `project_claimed_by_another` | 409 | prints the advice to ask the person who claimed it |
| `no personal workspace found` | 400 | prints the sentence of the response |
| `project_claim_failed` | 503 | prints the sentence of the response |

The checkout keeps its token in every case except a claim that is done.

## The tree and the ref {#tree-and-ref}

| Route | Method | Body and response |
| --- | --- | --- |
| `<P>/sync/<ref>/tree` | GET, or POST with `{scope: [...], languages: [...], have: "<tag>"}` | `{ref, tag, root_hash, languages, refused_languages, items: [{path, id, keys, content, record, context, ordered, decided, lacks}]}` (`client.TreeResponse`, `venue.TreeItem`), or `{unchanged: true, ref, tag}` when the client has the tree |
| `<P>/sync/<ref>/tree?overlay=1` | as above | the preview tree: main's items with the preview stream's items over them |
| `<P>/sync/<ref>/ref` | GET | `{content, context, terms, decisions}` (`ref.Ref`) |

The lists of an item have one entry for each block, in document order. `ordered`
is true when the server has the place of every block (`blocks.position`), and is
left out otherwise. `decided` contains the verdicts on each block in a form that
is equal for blocks with the same verdicts, with an empty string for a block
without one. It is left out when no block of the item has a verdict. The ETag
covers the content, the ids, the order, the verdicts and the missing
translations (`bowsync.TreeTag`). `ref` is read after the tree, for each
response.

The server compresses this response and the response to a pull. It uses zstd
when `Accept-Encoding` lists it, else gzip, else none. The client sends no
`Accept-Encoding` of its own for the tree, so Go's transport requests gzip and
unpacks it. The three hashes of each block make up most of the tree, and
compression halves its size. The header has the length of the response, and an
error before the first byte is an error status.

With `languages`, a request gets the blocks that have no translation in each of
them. The response repeats the languages it covers. `refused_languages` lists
those the caller may not translate into. `lacks` maps a language to positions in
`keys`, written as pairs: the first and the last position of each unbroken
stretch. For example, `{"nb": [0, 3, 7, 7]}` means the blocks 0 to 3 and 7.
After 20,000 stretches, the server returns one stretch per item and language,
from the first such block to the last. That stretch can cover a block
that has a translation, and the server compares again when it applies the push.
An overlay has no translations of its own, so its tree covers no language. A
client sends no translations into a language that is not in the response.

A client that does not send or read these fields matches equal texts by their
names alone.

The scope is sent in the body because a long scope exceeds URL length limits.
If the server returns 404 or 405 to the POST, kapi sends the scope as repeated
`scope` query parameters.

### The tag of a tree {#tree-tag}

The tag implements the contract for [a tree the checkout has
kept](../../architecture/server/push-and-pull.md#a-kept-tree). A client reads no
part of it. It is `<form>.<state>.<answer>`:

| Part | Content |
| --- | --- |
| `form` | the version of the form of a tree. A release that makes another tree of the same rows raises it |
| `answer` | a digest of the request and the tree |
| `state` | a digest of the request, the state of the rows the tree was read from, and `answer` |

The server first compares `state`, which reads no text. When a write changed the
state, the server reads the tree and compares `answer`. If that is equal, the
response is still `unchanged`, with a new tag. The server stores no tags, so a
tag stays valid after a restart and on another server of the deployment.

The state of the rows (`storage.RowsState`) has a digest for each table the tree
is read from. The digest covers how many rows of the stream each transaction
wrote last (`written_xid`), so any write, new row or removal changes it, and the
database computes it from an index. The state also has the version of the
stream's own row and the start time of the database. A database that is restored
to an earlier state counts its transactions from there, so each restart of the
database makes every tag old. The translations are a part of the state only when
the request has `languages`. The tree of an overlay has the state of `main` too.

The server reads the state and the tree in one `REPEATABLE READ` transaction.

A checkout keeps the last few responses in the database `work/cache/trees.db`
in its state directory (`Client.KeepTrees`). A row has the request, the tag and
the body as the server sent it. When the response is `unchanged` with a new tag,
kapi stores the tag only if the row still has the tag it sent, because another
push can have stored another tree in between. If the database is missing or
cannot be read, kapi requests the whole tree.

## Push {#push}

### Init {#push-init}

`POST <P>/sync/<ref>/push/init` with `client.PushInitRequest`:

| Field | Meaning |
| --- | --- |
| `project_id`, `stream` | the target |
| `item_hashes`, `root_hash` | change indicators over the changed subset, never a whole-project Merkle root |
| `context_hash` | `venue.ContextHashOf` the declared collections; empty when the push does not report them |
| `collections` | the collection names `kapi.yaml` declares |
| `content_model_epoch`, `allow_model_downgrade` | the producer's epoch, and `--force` |
| `source_language` | the source language at the time the source revisions were taken |
| `preview`, `origin` | a preview push and its origin `{kind, ref}` |

The response, `client.PushInitResponse`:

| Field | Meaning |
| --- | --- |
| `upload_id` | identifies the push in the routes that follow, and is its `push_id` with `commit_once` |
| `commit_once` | the server makes one push of an upload, so a commit that arrives twice returns the same `push_id` |
| `status` | `unchanged` or `diff_computed` |
| `context_changed` | the declared context differs from the server's |
| `undeclared_collections` | `kapi.yaml`-owned collections missing from the push; reported only |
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
`blocks` or `translations` and at most 500 records, optionally zstd-compressed.
Its hash is the SHA-256 of the bytes sent. Through the proxy a chunk stays under
2 MiB.

A `blocks` chunk can have the blocks of several items: each `SyncBlock` has the
`item_name` it belongs to, and the worker groups them by it. The client packs the
items in the order of their names (`blockChunks`). It splits an item only when the
item is too large for one chunk. A thousand files of three blocks each are 7
chunks. The server looks up 16 chunks at a time, for the grant and at the commit
(`eachStored`).

A record of a `translations` chunk is a `SyncTranslation`
(`venue.FileTranslation`): `item_name`, `unit` (the block key), `variant` (the
language) and `content` (the segments of a translation in a `SyncBlock`, with
status and derivation). A record without one of the first three fails the push.
A record of a block the server does not have is left out.

A [correction](../../architecture/server/push-and-pull.md#corrections) also has
`corrects: true` and `replaces`, the revisions of the wordings it replaced in the
file. A server without these fields reads the record as a translation of a block
that has one already, and leaves it out. When the checkout has only the hash of the
original that a translation was made from, the derivation has `text:<hash>`
(`venue.EarlierSource`) as its revision, which matches no original.

### Commit {#push-commit}

`POST <P>/sync/<ref>/push/commit` with `client.PushCommitRequest`:

| Field | Meaning |
| --- | --- |
| `upload_id`, `project_id`, `stream`, `workspace_slug`, `actor_id` | the push |
| `chunks` | `[{index, content_type, hash, record_count, byte_size}]` |
| `items` | `[{name, format, block_index_json, preview_html, collection}]`, aligned with `SyncItemMeta` |
| `scope`, `tree` | `venue.Scope` and `venue.Tree` ([Push, pull and the sync tree](../../architecture/server/push-and-pull.md#the-scope)) |
| `whole_recipe` | the scope is the whole project manifest rather than single paths, so the server reports the items it leaves out |
| `block_property_keys` | the property keys this producer's readers emit |
| `contexts` | `SyncContextEntry` list, sent only when `context_changed` |
| `decisions` | `venue.UnitDecision` list |
| `writes` | `venue.EditionWrite` list |
| `terms` | `client.TermsEdits`: concept and relation edits, and a governed `proposal` with `expected_terms_ref`. A new concept or relation has its `id` |
| `context_objects` | `[{name, data}]`, data base64 |
| `expected_ref` | the compare-and-swap ref |
| `content_model_epoch` | recorded on the stream, in the transaction that stores the content |
| `preview`, `origin`, `head` | a preview push |

The server takes the `upload_id` as the id of the push's job. A commit whose job
exists returns its id before any other check, because the first commit may have
moved the freshness ref and removed the chunks. The job counts only when it is a
push by the same caller to the same stream of the same project. For any other
`upload_id`, the push gets a new id.

The job of a push also stores the SHA-256 of the commit body, as the client
sent it, in its `provider_config_id` column, which a push does not use
otherwise. A second commit with another digest gets a 409
`upload_already_committed`. What the server adds to the manifest, such as the
name and the permissions of the caller, is not part of the digest.

When the queue rejects the job of a commit, the server deletes the job and
returns a 500. It keeps the job when the same commit arrived again in the
meantime: that commit sets `resent_at` on the job before it sends the message
again, and the deletion applies only to a queued job without `resent_at`.

The response is 202 with `{stored, new_cursor, push_id, governance}`.
`governance` is `venue.PushGovernance`: the rejections the server can already
determine at commit time.

### Status {#push-status}

`GET <P>/sync/<ref>/status?push_id=<id>` returns `client.PushStatusResponse`:
`status` (`no_jobs`, `in_progress`, `completed`, `failed`), job counts,
`reason` for a failure, `governance` (`venue.PushGovernance`: `refusals`,
`units`, `units_truncated`, `proposed`), and `terms`, `translations` and `ledger`
(the outcomes of the push's parts) once applied. `translations`
(`venue.PushTranslations`) is `{taken, corrected, kept, refused}`, four counts by language. `kept` are the corrections the server did not store. In `terms`
(`venue.PushTermsOutcome`), `keeps_ids` means that the server stores the direct
edits under the ids in the push, except those listed in `suggested`. The push id
`unchanged` identifies a
push that ended at negotiation. It has no status to query.

kapi requests the status every second, and every five seconds after the first
minute. It stops after 15 minutes, after one minute without a response, and
after a few seconds when the server lists no job for the push. A response that
would be the same again, such as 403, ends the wait at once. The push it still
waits for is `open_push` in the sync cache. The MCP tool `project_push` stops 45
seconds after it was called, because several agents end a call after 60.

Three more fields report the [retired items](../../architecture/server/push-and-pull.md#retired-items).
`retired` and `returned` list item paths in path order. `outside_recipe` is
`{count, items}` for a `whole_recipe` push, where `items` contains the first
20 paths.

The scope contains the checkout's declaration of what it read. `kapi push`
sends a pattern that matched no file, and each missing file git still tracks,
as an exclusion (`!<path>`). The server applies the same rule to the patterns
of a client that does not (`venue.Scope.Enumerated`).

## Bases and conflicts {#bases-and-merges}

This section implements
[concurrent edits](../../architecture/server/push-and-pull.md#concurrent-edits).

**The bases.** `pushed_blocks` has one row per block of a stream, keyed by
`project_id`, `stream` and `block_id`. A row contains hashes and no text:

| Column | Meaning |
| --- | --- |
| `source_revision` | the source runs with their codes (`venue.SourceRevision`), under the project's source language |
| `content_hash`, `context_hash`, `translatable` | the rest of what the block's record hash covers, so the server can compute the record a file with the base would send. The hash of the place in a table, of the look and of what is not shown is the `@layout` property of the stored block. |
| `gone` | the file no longer contains the block, and the server keeps it because of a change made there |

Two sources are the same text when their `source_revision` is. The digest
leaves out the block's name, properties and overlays. A reader that starts to
report an inline code differently gives a block another digest though nobody
edited the file. For a corrected block that opens a conflict, and every other
block takes the new reading.

**The served tree.** `POST …/tree` lists a block with a correction twice under
one key: as it is stored, then as its file last pushed it. A producer therefore
finds a match for a file that contains either text and sends neither. It
resolves the block's key against both texts, so a block whose key comes from
its text, such as a Markdown paragraph, stays one block. A block marked `gone`
is not listed.

**Apply.** The worker settles the sources (`jobs.mergeSources`) after it has read
the stored rows and before the review gate. When the stored text stays, the
worker puts it into the pushed block with its status, its origin and its source
overlays, so the gate evaluates the source the stream will have. A stored
translation replaces the pushed one, with its decision and its edition write,
when it was derived from that text, when it is approved, or when both have the
same words. Any other pushed translation gets the file's `source_revision` as its
derivation, and a status above `translated` is lowered. The `basis` of a decision
that has none becomes the file's `source_revision`, also for a declared block the
push did not send. A decision on the source text itself is left out, because the
stream does not have the text it approves.

The number of statements does not grow with the push: one read of the blocks to
settle, one of the history for the blocks without a base, one of the answered
conflicts, and one write each for bases, new conflicts and ended ones.

The read of the blocks to settle (`HeldSources`) compares each stored block of
the declared files with its base in the database. It returns the blocks the push
sent, those without a base, those whose text differs from the base, those marked
`gone`, and those with an open conflict. Every other block has the content its
file last pushed and never reaches the worker, so a push that changes nothing
brings back no rows.

- **A pushed block** is compared by `source_revision`. A block with the stored
  hash in `expected_hash` states that its text was written over the
  stored one, so it lands.
- **A declared block the push did not send** has only the content hash of its
  text in the manifest. That hash does not cover inline codes. If the stored
  text and the base differ in a code alone, the file counts as having the base
  until the next push that sends the block.
- **A block the declared tree no longer lists** is kept when its stored text
  differs from the base.

**A block without a base.** The worker reads the last source row of the block in
`change_log`, and the `audit_log` record with the same `correlation_id`. A
record of the type `content.changed` means an edit on the server. A rollback
of a translation writes no source row, so it does not hide an earlier edit.
Neither log may lose those rows before the first push after the upgrade.
A server's audit retention cuts `audit_log`, so an edit older than the retention
reads as a push and the file's text replaces it. Edits made before
the change log recorded correlation ids read the same way.

**The answer.** `PushStatusResponse` has `merges`, a `venue.PushMerges`, present
when the push met a correction:

| Field | Meaning |
| --- | --- |
| `kept` | how many blocks keep the server's text while the file has the base |
| `kept_units` | `[{item, unit}]`, those blocks, up to `venue.MergedUnitLimit` |
| `conflicts` | how many blocks have an open conflict |
| `conflict_units` | `[{item, unit, id, field}]`, those blocks, up to the same limit |

**The conflicts.** `block_conflicts` has the columns `id`, `project_id`, `stream`,
`block_id`, `field` (`source`, or `removed` for a block its file dropped),
`server_revision`, `pushed_revision`, `pushed_content_hash`, `pushed_source`
(the file's runs), `pushed_by`, `push_id`, `status` (`open`, `resolved`, `ended`),
`resolution` (`server`, `pushed`, `text`), `resolved_by` and the times. The
server's text is the stored block's, so the row contains only the pushed one. The
text of the base is not kept anywhere. A unique index on the open rows keeps
one open conflict per block. A push that repeats a pair of revisions a person
answered with `server` does not open it again.

**Reading and answering.** `platstore.ConflictStore` counts, pages and settles
the open conflicts. `GET …/review/queue` lists them as entries of the kind
`conflict` for a member who may edit the source, each with both texts as runs
(`server_runs`, `pushed_runs`) and a `revision` of the two together. A
conflict whose block has the file's text by now is left out until the next push
ends it. `POST /:ws/:id/conflicts/:conflict/decide` takes
`{answer, runs, shown}`:

| `answer` | What is stored |
| --- | --- |
| `server` | no content. The resolved row is the record of the decision. |
| `pushed` | the file's runs, as the member's edit through the change service, with `gate: report`. For a `removed` conflict, the block is deleted and `block.deleted` is announced. |
| `text` | `runs`, as the member's edit, with `gate: enforce`. A code is identified by its id in either text, and its native form is taken from there. A text that is the server's already is stored as the answer `server`. |

`shown` is the `revision` the member read. If a text changed since, the answer
is `409` with the code `stale` and the entry as it reads now. For a settled
conflict, the response is `404` with the code `conflict_ended`, also to the
second of two equal answers. A push that is being applied makes the answer wait,
up to the limit of a request's write, and then `503` with `Retry-After`.

One expression, `sourceEditable`, contains the rules of a restricted and of a
published block. The queue's count and its pages apply it, so they include
only what the member can answer. The route applies it to the conflict's own
block twice: when it reads the conflict, and in `answerConflictTx`, which
locks the row until the answer commits. An answer that writes a source also
passes the stream policy, as every edit does. There,
`streamPolicy.settlesPush` lifts the rule for a synced source. Both the queue
and the route require permission to view the project's content too.

`store.WithConflictAnswer` puts the answer on the block write that applies it.
`BeginBlockWrite` takes the stream's shared write lock, checks both revisions,
resolves the conflict and sets the base to `pushed_revision`. The edit follows
on the same transaction, and a rejected edit takes the answer back.
`AnswerConflict` does the same for an answer that writes no source.

## Retired items in the store {#retired-items}

The PostgreSQL backend keeps a retired item's row on main with
`items.retired_at` set, because decisions are keyed on the item. The rows of its
blocks move to the reserved stream value `~retired` (`store.StreamRetired`):
`blocks`, `translations`, `annotations`, `overlays_ext`, `block_history`,
`proposed_source_changes` and `pre_reviews`. A read of content is limited to its
stream, so it never includes them. A read of `items` has the condition
`retired_at IS NULL`.
`TestEveryStoreReadLeavesARetiredItemOut` calls every read method of the store
and fails when one returns a retired item.

A returning file takes its blocks back by key, then by content and context. A
retired block that nothing matches stays under `~retired`, where a later push
of the same words finds it. If main already has a block at the key, its
translation of a language stays, and the retired one fills a missing language.

`store.PlanReturn` makes these decisions. The push worker returns everything a
push brings back (`PushApplier.ReturnItem`) right after its renames, and before
the review gate. A block written later that would still bring retired content
back fails the push (`StoreBlocksForItem`). A retired row that fills a row on
main takes, for each language it fills, its history and, under a changed key,
its decision and the record of who wrote it by hand.

Before the gate, the worker reads each pushed file's rows on the same
transaction, under the stream's lock. A block's `expected_hash` is compared with
the hash of its row, found by the row id or by the key the store files the row
under (`source_id`: the block's unit, then its name, then its id). A mismatch
fails the push. Stored properties that the push does not list in
`block_property_keys` are copied onto the block, so a row that returns keeps its
properties. For a block of no item, the row is found by id alone.

The gate then reads, on the push's transaction (`PushApplier.GetBlocks`,
`UnitDecisionsOf`, `EditionWriters` and `LastTargetAuthors`): the live and the
retired rows of each file in a push, the ledger entry of each unit with a
decision, and who wrote each translation. A withdrawal is rejected even when no
row of the block exists. For a block of no item, the row is found by id. On
main, a retired row with that id is evaluated as the row the block writes, with
the status the ledger gave it while it was retired, unless main has the id or a
file's rows include it. Permissions and the separation-of-duties mode are
looked up before the transaction (`review.LanguagePermits.Prepare`).

No stream can have the name `~retired`. The API, the MCP server, the push worker
and the store reject it, and the `streams` table has a check constraint. Git
does not allow `~` in a branch name, so no branch produces it.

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
| `decisions` | The records for this read, which can include records the client already has. |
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
then requests the whole ledger on its next pull.

`GET <P>/sync/<ref>/blocks?item_name=<path>` reads one item's blocks.

`POST <P>/sync/<ref>/wordings` returns which wordings the server never had, for
the [pull gate](../../architecture/server/push-and-pull.md#the-pull-gate).

| Part | Shape |
| --- | --- |
| Request | `{language, wordings: [{item, unit, hash}], here}`, at most `venue.MaxAskedWordings` wordings |
| Response | `{never: [<position>, ...], here}`, positions in the request, from zero |

`hash` is `venue.WordingHash`: the SHA-256 of the text with every run of spaces as
one space. The client takes the text with its character references read as
characters, and the server compares it with both readings.

The server first looks in the rows of `block_history` of the text itself, on
every stream, and reads them for each request. It reports that it had the
wording when the text has a translation the history does not show. Only a
wording that is not there is looked for in the whole project. No index leads to
a wording, so the server reads every translation of the project into the
language once and keeps the first 8 bytes of each hash in memory for five
minutes. Requests that need the same read share it. A project with more than a
million translations into the language is not searched, and only the text's own
history is used.

With `here: true`, the server uses the history of the block itself on the stream
of the request, and on those that stream took its content over from. It does not
search the project. A push sends such requests to find
[corrections](../../architecture/server/push-and-pull.md#corrections), and sends none
when the response has no `here: true`, as from an earlier server.

The query for the history is planned for each request
(`pgx.QueryExecModeExec`), because a request has between one and thousands of wordings.

A request that has waited 40 seconds for the read gets the code
`wordings_pending`. The read goes on, and the client repeats the request up to
five times.

Changes to `kapi.yaml` approved on the server:

| Route | Method | Response |
| --- | --- | --- |
| `/api/v1/<ws>/projects/<project>/recipe-changes` | GET | `[{id, path, value, was, status, created_by, created_at}]`, oldest first; 404 means none |
| `/api/v1/<ws>/projects/<project>/recipe-changes/<id>/applied` | POST | 200 or 204; marking twice is harmless |

`was` is the value of the field before the change, or before the first of
several that no pull took in between. It is absent where nobody recorded it.
Once a push has written the project's governance, a change to `kapi.yaml` that
the project no longer runs by is left out of the list.

## Assets {#assets}

| Route | Method | Body and response |
| --- | --- | --- |
| `<P>/assets/<ref>/upload-url` | POST | `{blob_key, content_type, size}` → `{upload_url, exists}` |
| `<P>/sync/<ref>/blobs/<blob_key>` | PUT | the bytes, at most 1 GB → 204 |
| `<P>/sync/<ref>/blobs/<blob_key>` | GET | the bytes |
| `<P>/assets/<ref>` | POST | `client.AssetInput` → `client.AssetResponse` |
| `<P>/assets/<ref>?item_name=<path>` | GET | `{assets: [...]}` |
| `<P>/assets/<ref>/<asset id>/variants` | GET | `{variants: [...]}` |

`blob_key` is the SHA-256 of the bytes. `upload_url` is a signed address of the
object storage, which gets no credential, or a path of the server itself when it
keeps files in a folder. The client sends its credential to that path. The
server stores the bytes only when they match the key, and returns 400 for others
and 413 for a file that is too large. A 429 has `Retry-After`, and the client
sends the file again.

## Streams {#streams}

| Route | Method | Body and response |
| --- | --- | --- |
| `<P>/streams` | GET, `?include_archived=true` | `[{name, parent, base_cursor, archived, description, created_at, created_by}]` |
| `<P>/streams` | POST | `{name, parent?, description?}` |
| `<P>/streams/<name>/diff?offset=<n>` | GET | `{stream_name, parent_name, added, modified, removed, changes: [{change_type, place: {doc, block, edition?}, locale?, source, text?, was?}]}` |
| `<P>/streams/<name>/merge` | POST | `{dry_run}` → `{merged_blocks, added_blocks, modified_blocks, removed_blocks}` |
| `<P>/streams/<name>` | DELETE | archives the stream; its history stays |
| `<P>/tags` | POST | `{name, stream, kind: "release"}` → `{name, stream, kind, cursor, snapshot, created_by, created_at}`; kapi reports a tag with `snapshot: false` |

A comparison lists each text and each translation that reads differently, or
that only one of the two streams has. `change_type` is `added` for what only the
stream has, `removed` for what only its parent has, and `modified`. `source`,
`text` and `was` are lists of runs: the original, the translation in `locale`,
and what the parent has. The changes come by document, in reading order.
`added`, `modified` and `removed` count all of them. A response can list fewer,
so a client sends another request from the `offset` after the last one it has.

A server removes a preview stream when its pull request closes, and after a
period with no preview push. The reference server that kapi is developed against
uses 14 days.

## Runs {#convergence}

| Route | Method | Body and response |
| --- | --- | --- |
| `<P>/convergence/estimate?stream=<s>&wait=<bool>` | GET | `{source: {gate, total, ready, held}, locales: [{locale, pending, via_memory, via_ai, token_estimate}], totals, credits?, own_ai?, note, counted_at?, stale?, counting?}`; `totals` adds up the same counts and has `needs_person?`; `credits` is `{estimated_credits, estimated_usd, balance, unlimited?, covers_all_ai, covers_ai_units, purchasable}`, and a client shows no balance when `unlimited` is true. `purchasable` is true when the owner of the workspace can buy credits. `balance` is below 0 when the workspace used more credits than it had, and `covers_ai_units` is then 0 |
| `<P>/convergence/estimate?stream=<s>` | POST | starts a count; the response of the `GET`; 202 while the server counts |
| `<P>/convergence/runs` | POST | `{trigger, locales?, stream?, scope?, confirmed?}` → a run; 201 when started, 200 with the run already going |
| `<P>/convergence/runs?limit=<n>` | GET | runs, newest first |
| `<P>/convergence/runs/<id>` | GET | a run |
| `<P>/convergence/runs/<id>/cancel` | POST | |
| `<P>/convergence/runs/<id>/events` | GET, `Accept: text/event-stream` | the run's events; see below |
| `<P>/convergence/streams/<stream>?limit=1` | GET | the stream state; 404 from a server without it |

For an estimate the server reads the originals of the stream in one query and
settles each one. The query also marks the texts that may need a draft. Only
those are read in full and looked up in the content memory. The texts of a
source-only collection and the texts without an item are left out of every count
(`store.SourceOnlyItems`, which a run uses too), because no run creates a
translation job for them. For the same reason `pending` leaves out the items that
need a person in the language. Their open texts are counted in
`totals.needs_person`.

The server stores the counts of each stream with the state of what they were
counted from. A `GET` compares it with the present state, which reads no text, and
writes nothing. Without `wait`, the response has current counts: when the stored
ones are stale or missing, the server counts, and the client waits. `kapi up` sends
this request. With `wait=false` the response comes at once with the stored counts.
`counted_at` is the time of the count, `stale` is true when something changed since,
and `counting` is true while the server counts the stream. Before the first count
of a stream has ended, `counted_at` is absent and the counts are 0.

`POST <P>/convergence/estimate?stream=<s>` starts a count and returns what
`wait=false` returns: a `202` while the server counts, and a `200` when the stored
counts are current. It takes the permission of the `GET`. A client then sends the
`GET` about once a second until `counting` is false. Of several requests for one
stream, one starts a count. The server also starts a count after a first import and
after a run. Credits, balance and `own_ai` are worked out for each request.

`token_estimate` is about how many tokens the AI requests of the run bill, input
and output (`jobs.requestCounts`). It is the count of
[the translate tool](../multilingual/prompts-and-batching.md#token-count) for the
texts of each item, with the voice of the item's collection and the settings of a
translation job.

`credits` is absent when the run spends none: the workspace drafts with a
provider of its own, or the stream drafts nothing. The worker takes credits by
the same rule (`jobs.ResolvedProvider.SpendsCredits`). `own_ai` is true for the
workspace with a provider of its own, so that a client can show why there are no
credits. A server without billing returns neither field. For a stream that drafts
nothing, `via_ai` and `token_estimate` are 0, the texts count only as `pending`,
and `own_ai` is absent.

A run that covers the whole stream settles its originals with the same query. It
reads a text in full, with its translations, only when the status of the text
changes or the text was not settled at its present wording. It then settles the
text again and writes the result.

The texts of a source-only collection are settled too, so that an approval ends
when the wording changes. They are left out of `blocked_on_source` and are never
on hold. Before a run queues the drafts of a language, it reads the originals of
the items with open work with the same query, and puts an item on hold when none
of its texts is ready.

A run (`client.ConvergenceRun`) contains `id`, `project_id`, `stream`,
`trigger`, `state` (`running`, `converged`, `parked`, `canceled`, `failed`),
`passes`, `locales` (`convergence.LocaleStanding`), `failing_checks`, `error`,
`stall_reason`, `current_stage`, `current_locale`, `blocked_on_source`,
`created_at` and `finished_at`.

Each entry of `locales` contains `locale`, `state` (`shippable`, `parked` or
`pending`), `units`, `produced`, `via_memory`, `via_ai`, `via_drafts` and
`failing_checks`, over all passes of the run. In the events the same counts are
those of one pass, and `pass_done` contains `failing_by_locale` beside
`failing_checks`. An earlier pass that recycled a text leaves it to the next one
as a draft it finds, so a server counts it under `via_drafts` there. A local run
recycles every text again in each pass and counts it under `via_memory` again.
`Standing` accounts for both.

The event stream is server-sent events. Each frame is `id: <seq>` and
`data: <convergence.Event JSON>`. A client that reconnects sends
`Last-Event-ID` with the last id it received, and the server replays the events
after it. Comment frames keep an idle connection open. While the server is away,
the client opens the stream again with the pauses and the limit of
[repeated requests](#repeated-requests), and it refreshes an access token that
expired during the run. The stream ends after
the event whose `type` is `done`. A clean close before that event counts as a
dropped connection, and the client reconnects. A stream may also end with a
frame that contains only `event: closed`: the caller may no longer read the run,
and a new request receives the refusal.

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
| `…/context/authors?entries=<id,id,…>` | GET | `{authors: {<id>: <display name>}}`, for at most 200 entries of the project's log |
| `…/context/objects` | POST | `{objects: [{name, data}]}`, data base64; one transaction per batch. 204, or 200 `{terms, left_to_review, outside_region, in_effect}` when the batch left something to a reviewer, or an owner decided something in it alone |

A list with `since`, empty or not, returns the `position` to send next time.
With `changes: true`, `names` contains only the objects created since the
position in the request. Without it, `names` is the whole directory: `since`
was empty, or the position is not one of the server's. A position is opaque
to the client. The PostgreSQL store uses a transaction id
(`context_objects.written_xid`), as it does for the decision ledger, so a write
that commits late is still listed. An object can be listed twice.

In a 200 response to a write, `terms` is the push's terms outcome
(`venue.PushTermsOutcome`), or null when nothing of the pusher's waits for
review. Its `changeset_id` is the pusher's open change-set for the project, and
`waiting` lists every governed term of theirs that waits in it, not only those
of this batch. The client keeps the latest response of a sync
(`contextremote.Remote.WaitingForReview`), and the review page is
`<server>/<ws>/context/changes/<changeset_id>`. The change-set contains the
release as one `log.release` operation,
`{project_id, ops, changes, digest, terms}`, where `terms` states that
`changes` contains the terms its approval writes. A change is
`{kind, id, locale, text, before, after, stated}`. `stated` marks a term that a
rule among the changes states in full, and a client shows every change without
it. Only the server writes one: a client operation of that type is rejected.

`POST /:ws/changesets/:id/approve` takes `{comment, shown}`. `shown` lists the
digest of every `log.release` in the change-set as the client displayed it. For a
change-set that contains one, an approval without `shown` gets 428 `update_app`,
and one with other digests 409 `change_edited`. A merge of a release whose
difference moved since the approval gets 409 `stale`: the server stores the new
difference in the operation, and the change-set goes back to `in_review`. So does
a change-set with a release whose other operations conflict with an edit since.

`left_to_review` lists, by their text, the rules that a decision in this batch
was about when the server recorded that decision as a suggestion because
[somebody else's change to the rule waits](../../architecture/context/terms.md#governed-writes-in-a-shared-log).
The ledger outcome of a content push (`venue.PushLedgerOutcome`) includes the
same list. `kapi context sync`, `kapi push` and `kapi up` print it.

`outside_region` lists, by its first term, each concept of the batch at a point
[outside the region](../../architecture/context/context-operations.md#effect-reach)
its pusher manages terms in. The server recorded the change that contains it as
a suggestion. `venue.PushLedgerOutcome` and `venue.PushTermsOutcome` include
the same list, for the context log and for the terminology edits of a content
push.

`in_effect` lists, by their text, the terms and rules that the batch put in
force without a reviewer, because its pusher [owns the workspace and nobody else
may approve
them](../../architecture/context/terms.md#an-owner-who-decides-alone).
`venue.PushLedgerOutcome` includes the same list.

A read requests at most 200 names and about 6 KiB of query. The response is a
sequence of frames in name order: a 4-byte big-endian name length, the name, an
8-byte big-endian data length, the data. A frame with name length 0 ends the
response. A name that does not exist in the project has no frame.

Rejections contain a `code`: `object_exists` (409, the name exists with other bytes),
`no_object` (404), `invalid_name` (400), `no_project` (404),
`project_key_mismatch` (409), `checkout_key` (422), `outside_reach` (403),
`invalid_segment` (400), `operation_conflict` (409), `governance_moved`
(409) and `both_changed` (409, somebody else changed a field that the push
changes too).

The authors route returns who pushed an entry, so that a checkout can show who
wrote the other version of a field. It needs the permission to view the
project's content, leaves out an entry that is not in the project's log, and
never returns an email address.

## Read views {#read-views}

Kapi Desktop shows a connected project as it is on the server, through four
routes that return the screen types in `host/screens`, and one that returns a
passage:

| Route | Response |
| --- | --- |
| `<P>/map/<ref>` | the Overview (`OverviewSummaryDTO`) |
| `<P>/reader/<ref>?item=<path>` | one item in the Reader (`ReaderFileDTO`), with the rules for text in the source language, or in the one in `language=` |
| `<P>/rules/<ref>/decide` | questions waiting for a decision (`RulesDecideViewDTO`) |
| `<P>/rules/<ref>/kept` | the rules in force and who kept each (`KeptRuleDTO` list) |
| `POST` [the passage route](../surfaces/passages.md#a-stream) | a place in its document (`passage.Passage`) |

The web application also counts what a form a person types would turn into a
finding: `POST <P>/rules/<ref>/decide/consequence` with `{"id", "form"}` in the
body. With `{"id"}` alone it returns the count for a keep of that suggestion, and
in `also` the [other forms of its words](../context/context-operations.md#forms-of-a-word)
with the count when they are kept too. The phone app reads its offer there.

A decision about a word rule (`<P>/rules/<ref>/decide`, `/context/deck/decide`)
takes `word_forms`, the forms that the client showed and the person left in, and
`exact`, `true` when the person left one out. Without `word_forms` the rule is kept
without forms.

#### Count over a stream {#decide-counts}

A count reads the source text of every block of the stream, one row at a time,
and picks the texts that may write one of the requested wordings. With
`?counts=false` the `decide` route returns without it. It then reads the first
50 files the suggestions were found in, and marks each question with a count
to come `uncounted`.

Requests for the same wordings of the same stream while the texts are being read
share one read. A server process runs two such reads at a time, and
the others wait. The read returns texts and no response: the permissions of a
member are checked for each request. It ends when the last request that waits
for it does, and a request its client closed is logged with status 499. A
request that joined a read under way gets the mark below when the read ends,
and reads again when a text was written in between.

The picked texts stay in the process for the next count. Before each count the
database returns a mark of the stream's source texts (`SourceTextMark`), and the
kept texts are used only under the mark they were read with. The mark is a hash of the columns a text is
read from and of its place in the order, over the same rows as the read. It is
the same after a translation, an approval or a change of a block's access, so a
drafting run reads no text again. The database goes through the rows for it and
sends none. A question with a wording the kept texts were not read for is read
for, whatever its spelling has in common with theirs.

A process keeps 32 MB of texts in all and 8 MB for one stream. The stream longest
without use makes room, a stream over its share is read for each count, and texts
nobody counted over for ten minutes are dropped.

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
| `client_too_old` | 426 | the route belongs to a retired protocol; the body contains `minimum_version` and `install` |
| `governance_moved` | 409 | a compare-and-swap failed; the body contains `component` |
| `upload_already_committed` | 409 | the upload was committed before with other content; the earlier push stays, and a new push sends the new content |
| `stream_lookup_failed` | 503 | the server could not read the stream the request turns on; the request can be sent again |
| `source_owner_lookup_failed` | 503 | the server could not read who owns the project's source, so it takes no change of it; the request can be sent again |
| `claim_lookup_failed` | 503 | the server could not check the claim token of the request, which may still work; the request can be sent again |
| `project_claim_failed` | 503 | a claim did not finish; the same token still claims the project |
| `project_claimed_by_another` | 409 | the project of the claim token is in somebody else's workspace |
| `wordings_pending` | 503 | the server is still reading the project's translations; the same question gets its answer later |
| `ai_unavailable` | 503 | the AI provider is down; `Retry-After` gives the time to retry |
| `authorization_pending`, `slow_down`, `expired_token` | 4xx | device-grant polling, as defined in RFC 8628 |
| the context object codes | as listed | see [Context objects](#context-objects) |

A read or a write that fails on the server is a 500 with the request reference,
or a 503 where the table has a code. The three `…_lookup_failed` codes have a
`Retry-After` header.

A push can be rejected for an older content-model epoch, a source-language
mismatch, or a preview into the wrong stream kind. These rejections are 400 or
409 with a message for a person to read.

## Fallbacks for older servers {#fallbacks}

| When the server | kapi |
| --- | --- |
| returns 404 or 405 to `POST …/tree` | sends the scope in the query |
| returns a tree without a `tag` | keeps no tree, and fetches the whole tree for every push |
| fails the upload grant | uploads through the proxy route |
| returns no `parts` at init | rejects a push that contains terms or context objects |
| returns no `commit_once` at init | sends the commit of a push once |
| omits `keeps_ids` for the terms it applied | sends the new concepts and relations again until a pull |
| returns 404 or 405 to `…/context/objects/read` | reads objects one at a time |
| returns 404, 405 or 501 to `POST …/wordings` | pulls without the `unsent` rule |
| returns no `position` for a list with `since` | compares the whole list on every pull |
| returns 404 to `…/recipe-changes` | treats it as nothing pending |
| returns 404 to `…/convergence/streams/<s>` | reads the run list instead |
| omits `ref` | treats the ref as not reported, and never as empty |
| omits `at` on a pull at a tag | rejects the page |
| makes a tag with `snapshot: false` | reports that a pull at that tag cannot be read |

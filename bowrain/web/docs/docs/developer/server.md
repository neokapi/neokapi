---
title: Server API
sidebar_position: 14
description: The REST routes, the MCP tools and the gRPC service of a Bowrain server, with what each one needs and returns.
keywords: [Bowrain API, REST, MCP, gRPC, API token, change set, webhook, server-sent events]
---

# Server API

Your own code can read and change what a Bowrain server stores. This page lists
the calls, what each one needs and what it returns.

| You want to | Use |
| --- | --- |
| Read a project, change its content or follow a run | [The REST API](#rest-api) |
| Give an AI agent tools for the same work | [The MCP endpoint](#mcp-endpoint) |
| Stream events or the progress of a flow to a Go program | [The gRPC API](#grpc-api) |
| Send files from a repository and get translations back | [`kapi push` and `kapi pull`](/connect/push-and-pull). Their routes are under [Sync](#sync) |

## REST API {#rest-api}

The routes are under `/api/v1` on the address you open Bowrain at. Request and
response bodies are JSON. This call lists the projects of the workspace `acme`:

```bash
curl https://app.bowrain.cloud/api/v1/acme/projects \
  -H "Authorization: Bearer $BOWRAIN_TOKEN"
```

In the tables below, an address that starts with `…` starts with
`/api/v1/:ws`. A name with a colon is a value you fill in:

| Name | Value |
| --- | --- |
| `:ws` | The workspace's short name, as in the address of the app |
| `:id` | The project's id |
| `:ref` or `:stream` | The stream: `main`, or the name of another one |
| `:bid` | The block's id |

### Sign in {#sign-in}

Send an [API token](/server/permissions#api-tokens) with each request, as
`Authorization: Bearer <token>`. The MCP endpoint takes the same token.

- A token works in the workspace it was created in. Any other workspace returns
  `404`.
- It can do what the member who created it can do, within the token's scope.
- A token made with `kapi auth token create --tool <name>` records its work under
  the tool's name. Where a person has to approve or decide, it gets a `403` with
  the code `tool_token_refused`. The rules and terms it proposes wait as
  suggestions.

### Errors {#errors}

An error has a JSON body: `error` is a code or a sentence, `message` is a sentence
for a person, and `reference` identifies the request in the server's log. Quote
the reference when you report a problem. Some errors have a `code` and more fields.

| Status | Meaning | What to do |
| --- | --- | --- |
| `400`, `422` | The server can't use the request as it is | Correct the request |
| `401` | There is no valid token | Sign in, or create a new token |
| `403` | You don't have the permission | Ask an admin of the workspace |
| `404` | It doesn't exist, or you may not see it | Check the address and the token's workspace |
| `409` | It doesn't fit what is there now, usually because somebody changed it after you read it | Read it again, then decide |
| `413` | The body is too large: 50 MB for a request, 16 MiB for a change set | Send less at a time |
| `429` | Too many requests in a short time | Wait for the seconds in `Retry-After` |
| `5xx` | The server couldn't read or write something | Send the same request again, after `Retry-After` when it is there |

The default limits are under [Rate limits](/server/configuration#rate-limiting).

### Health {#health}

These three need no token.

| Route | Returns |
| --- | --- |
| `GET /api/v1/health` | `200` when the server runs, with its version |
| `GET /api/v1/ready` | The state of the database and the other services. `503` when the server can't work |
| `GET /api/v1/info` | The formats, tools, languages and connector types this server has |

### Projects and their content {#projects}

| Route | What it does |
| --- | --- |
| `GET …/projects` | List the projects you may view |
| `POST …/projects` | Create a project |
| `GET …/:id` | Read a project |
| `PUT …/:id` | Change its settings |
| `DELETE …/:id` | Archive it. `POST …/:id/restore` brings it back |
| `DELETE …/:id/permanent` | Delete an archived project for good |
| `GET …/:id/streams` | List its streams |
| `POST …/:id/streams` | Create a stream |
| `GET …/:id/streams/:stream/diff` | Compare a stream with its parent |
| `POST …/:id/streams/:stream/merge` | Merge a stream into its parent |
| `GET …/:id/blocks/:ref` | Read blocks, a page at a time |
| `GET …/:id/blocks/:ref/:bid` | Read one block |
| `GET …/:id/blocks/:ref/:bid/notes` | Read a block's notes, oldest first |
| `GET …/:id/preview/:ref` | Read a document as its format renders it |

`blocks/:ref` takes `item` (a document's path), `locale`, `status`, `q` (words in
the source or the translation), `translatable`, `limit` and `offset`. `status`
needs a `locale`.

`preview` takes `item` and `locale`. Without `locale` it returns the document in
its own language. A block with no translation shows the original. For a language
the project does not write, it returns `404`.

### A place in its document {#passages}

`POST …/projects/:id/streams/:stream/passages/read` returns a block with what a
reader sees around it: the component it belongs to, or the section it is in. The
body is a request of the
[passage contract](https://neokapi.github.io/next/contribute/architecture/surfaces/passages):

```json
{"ref": {"doc": "docs/guide.md", "block": "u-b2", "edition": "nb"}}
```

| In the response | What it is |
| --- | --- |
| Each unit | Its role, its text in both languages, and the revision to send back with a change |
| The marks | The terms, findings, proposals, decisions, changes and notes recorded about those units |
| `document.owner` | Present when the original is edited elsewhere. `kind` is `repository` or `connector`, and the server rejects an edit of the original |
| `link` | The same place in the web app |

Send `"extent": "document"` to read the whole document in pages. `before` and
`after` are the cursors to the rest. You need permission to view the project's
content.

### What waits for a decision {#review-queue}

`GET …/review/queue` lists what you may decide in the workspace, in this order:

| `kind` | What waits | Read the details at |
| --- | --- | --- |
| `change` | A proposed change to the shared context | `GET …/changesets/:id` |
| `suggestion` | A rule or a term that somebody or a scan proposes | `GET …/:id/rules/:stream/decide` for a question about the context log, `GET …/:id/context/deck/card?kind=&item=&stream=` for a term |
| `conflict` | A source text that changed on the server and in its file | The entry itself, in `conflict` |
| `source` | A proposed change to a source text, or an approval of one | `GET …/:id/source-proposals` |
| `translation` | A translation | `GET …/:id/pending-review/:ref?block=&locales=` |

An entry has no page text. `place` is the document, the block and the language it
is about, in the form [`passages/read`](#passages) takes, and `line` describes what
waits. The place of a suggestion is where it was recorded, and its text can have
changed since. `assignee` is the member it waits for, `mine` marks an entry you
wrote, and `own` a change you wrote that another member has to approve.

These parameters narrow the queue:

| Parameter | What it keeps |
| --- | --- |
| `project`, `stream` | One project, on one stream. Without them, each project you can view, on its default stream |
| `kind`, `locale` | The kinds or the languages in a list with commas |
| `assigned=me` | The suggestions assigned to you |
| `document` | Translations of one document, by its path. Needs `project`, as do the next three |
| `collection` | Translations in one collection, by its id. Empty keeps the documents in no collection |
| `pinned` | Translations of the blocks in a pinned collection, by its id |
| `written` | `agent` keeps the translations a model or an agent wrote, and `mine` those of them you directed |
| `limit`, `cursor` | A page: 50 entries, or up to 200. `next` in the response is the cursor of the following page |

The first page has `counts`: how many entries of each kind you may decide, and
how many translations wait in each language. An entry marked `own` is not
counted. `limit=0` returns the counts alone. A suggestion whose answer waits in a
change is listed as that change.

**How far a change reaches.** In a change, `concept_names` has the name of each
concept it edits, and `affected` the first blocks it changes a check for. Both
leave out the projects you may not view. The blocks are looked up when the change
is submitted, so a draft lists none.

`rules/:stream/decide` returns how many blocks each answer changes, and reads every
source text of the stream to count them. With `?counts=false` it returns at once,
and marks each question `uncounted` where a count is to come. Read the counts with
a second request.

A question about an English word lists other forms of it in `also.forms`, such as
"clients" with "guests". To keep the rule with forms, send the ones that you showed to
the person as `word_forms`. If the person left one out, send `"exact": true` too. A keep
without `word_forms` keeps the word alone.

`POST …/:id/context/uses` returns where the project uses a wording. Send
`{"forms": ["quick cast"]}`. `blocks` is the number of source blocks with one of
the wordings as whole words, and `places` the first of them by document. A large
project is read up to a limit. `complete` is then `false`, and the real number can
be higher.

**Answer a conflict.** An entry of the kind `conflict` has both texts, as
`server_runs` and `pushed_runs`. You need permission to edit that source text to
see it and to answer it. Send the answer to
`POST …/:id/conflicts/:conflict/decide`, with the conflict's `revision` in
`shown`:

| `answer` | What happens |
| --- | --- |
| `server` | The server's text stays. Your file keeps its own |
| `pushed` | The server takes the file's text. For a text the file no longer has, it is removed with its translations |
| `text` | The server stores the text you send in `runs` |

If one of the texts changed after you read it, the route returns `409` with the
conflict as it reads now. You can answer in a collection that `kapi.yaml`
declares, where you can't otherwise edit the source text.

### Change content {#content-changes}

One route changes a translation or a source text, records a review decision and
adds a note:

| Route, after `…/projects/:id/streams/:stream` | What it does |
| --- | --- |
| `POST /changes` | Apply a change set |
| `POST /changes/propose` | Propose a change to the source |
| `POST /changes/read` | Read blocks with their revisions |
| `POST /changes/describe` | Read what the stream accepts for a format |
| `POST /changes/history` | Read the saves of a translation |

The body is a
[change set](https://neokapi.github.io/reference/cli-contract#change-sets-kapi-apply),
the form that `kapi apply` and the `apply_edits` tool take too. An operation is for
one language of one block, as `{doc, block, edition}`: `doc` is the document's
path, `block` is the block's key, name or id, and an empty `edition` is the
source.

**Send the revision you read.** Each operation has it in `if_match`. If somebody
changed the text since, the server rejects the operation as `stale` and returns
the current revision and text. A revision covers the text and its inline codes. An
edit of the source or a review decision doesn't change a translation's revision.
You get revisions from `changes/read`, from [`passages/read`](#passages), and from
the blocks routes as `target_revisions` and `source_revision`.

**What comes back.** The response is a `kapi.change-result/v1` document. It is `200`
with a status when the change set was applied, previewed or partly committed. A
rejected change set writes nothing, and its status is the one of its first
rejection:

| Code | Status |
| --- | --- |
| `invalid` | 400 |
| `not_permitted`, `self_reviewed` | 403 |
| `not_found` | 404 |
| `stale`, `ambiguous`, `doc_changed` | 409 |
| `budget_exceeded` | 413 |
| `guard`, `gate_failed`, `unsupported` | 422 |
| `unreachable` | 503 |
| `busy` | 503, with `Retry-After` |

**What each operation needs:**

| Operation | On | Permission |
| --- | --- | --- |
| `set_content`, `replace_text`, `remove_edition` | A translation | `translate` for its language |
| The same three | The source | `edit_source`. The source of an item a connector syncs is edited at the connector |
| `decide` with `establish` or `reject` | A translation | `review` for its language |
| `decide` with `withdraw` | A translation | `translate`, or `review` when it takes back an approval or a rejection of the present wording |
| `decide` with `prereview` | A translation | `translate`. Only an agent sends it, over the MCP endpoint |
| `annotate`, `unannotate` a `note` | The source | Permission to read the content. Its author or a project manager changes or removes it |
| `annotate`, `unannotate` an `entity` | The source | `edit_source` |

- **A block with limited access** takes an edit from its owner or a reviewer of
  the language when it is restricted, and from a project manager when it is
  published.
- **`establish` approves.** It follows the workspace's separation of duties. In a
  team where that is set to warn or block, approving a translation an agent or a
  run wrote for you is recorded as your self-review and rejected with
  `self_reviewed`. Another reviewer has to approve it. A change set that writes a
  translation and approves it approves your own wording.
- **`reject` returns the translation to draft.** `reasons` and the change set's
  `note` go to the next draft.
- **`prereview` changes no status.** It gives the translation a `score` from 0 to
  100 with `reasons`, which a reviewer sees as AI advice while the text stays the
  same.
- **An agent** has to send the revision it read, can't send `gate: report`, and
  records no decision other than `prereview`.

**Checks run before the commit.** The server checks each block a change set writes
against the rules that apply at its place. No AI is used. A failing finding rejects the
change set with `gate_failed` and the findings. A person can save anyway with
`gate: "report"`, and the findings are recorded. When the terms or the voice can't
be read, the server rejects the change set, because it can't check it. A translation
that keeps its source's text is accepted here. It is not ready to publish until a
person approves it or a term keeps the text.

**Propose a change to the source.** `changes/propose` takes `replace_text` and
`set_content` on the source and writes none of it. It needs `review`, and
permission to view the content. The response lists the `proposals` it filed as
`{id, at}`, one for each block, and the `refused` blocks as `{at, error}`. For a wording
that already waits, it has the proposal that is there. A member with
`edit_source` approves or rejects them. It takes no proposal for a plural, a select, or a
source that a connector or a push owns.
`POST …/:id/source-proposals` files one with the new source as text. Each inline
code has to be there as its marker, `<x id="…"/>`, or the route returns `422`.
`GET …/:id/source-proposals` lists the open ones. `changed_values` has the numbers and
dates that a new wording changes, as `{kind, was, now}`. It is empty when they are the
same, and absent when there are none to compare.

**Read before you change.** `changes/read` takes `{doc, blocks, editions, cursor,
limit}` and returns 100 blocks, or up to 1000 with `limit`. `next` continues the read.
A cursor from a document that has changed since is rejected as `stale`.
`describe` takes `{format}` or `{doc}`, and `history` takes `{ref, limit}`.

### Undo and limit access {#undo}

| Route | What it does |
| --- | --- |
| `POST …/:id/blocks/:ref/:bid/rollback` | Restore a translation to an entry of its history |
| `POST …/:id/revert` | Revert the changes recorded under one correlation id |
| `POST …/:id/restore-to-point` | Restore a stream to a version or a position in the change log |
| `PUT …/:id/blocks/:ref/:bid/access` | Set who may edit a block: `open`, `restricted` or `published` |

The first three write the earlier wording as a change of yours, also when it
brings back findings. A translation that somebody changes in the meantime keeps
its current text, and one that did not exist at that point is removed. `rollback`
takes the revision you read as `base_revision`. An entry that records a decision
has no text to restore, and returns `422`.

To restrict or publish a block you need `review`, and to un-publish it
`manage_project`. Publishing follows the workspace's separation of duties for
every language it covers.

### Runs {#runs}

A run brings the translations of a stream up to date. `kapi up` starts one too.

| Route | What it does |
| --- | --- |
| `GET …/:id/convergence/estimate` | What a run would do, and what it would cost. With `wait=false` it returns the [stored counts](/developer/convergence#stored-estimates) at once |
| `POST …/:id/convergence/estimate` | Start a new count for the estimate |
| `POST …/:id/convergence/runs` | Start a run, or join the one that is going |
| `GET …/:id/convergence/runs` | List the runs |
| `GET …/:id/convergence/runs/:runID` | Read one run |
| `GET …/:id/convergence/runs/:runID/events` | Follow it as an [event stream](#event-streams) |
| `POST …/:id/convergence/runs/:runID/cancel` | Stop it |
| `GET …/:id/convergence/streams/:stream` | What a stream still needs, and why it waits |
| `GET …/:id/convergence/first-import` | How many files of a [first import](/server/connectors/github#first-import) wait for their translation |
| `POST …/:id/convergence/first-import` | Start their translation |

The first of these returns `files`, and `files_to_read`: the files that are read for names
and terms with it. The second returns the `run` that takes the files, the number of
`files` it started and `files_read`. It returns `201` when it started the run, and `200`
with the run already going.

Starting a run needs `translate`, and so does the translation of a first import. [The server protocol wire](https://neokapi.github.io/next/contribute/implementation/server/server-wire#convergence)
lists the fields.

### Sync {#sync}

`kapi push` and `kapi pull` use these routes. A push sends a list of the files,
uploads only what the server doesn't have, and then commits. A pull reads what
changed since the last one.

| Route, after `…/:id/sync/:ref` | What it does |
| --- | --- |
| `GET /ref` | Read the stream's current ref |
| `GET` or `POST /tree` | Read which files and blocks the server has |
| `GET /pull` | Read the changes since a cursor |
| `GET /blocks` | Read the blocks of an item |
| `POST /wordings` | Ask which wordings of a file the server never had |
| `GET /blobs/:key` | Download a picture, a video or a sound |
| `PUT /blobs/:key` | Upload one, on a server that keeps its files in a folder. The key is the SHA-256 of the file, at most 1 GB |
| `POST /push/init` | Announce a push |
| `POST /push/uploads` | Get the addresses to upload to |
| `PUT /push/chunks/:uploadId/:chunkIndex` | Upload through the server |
| `POST /push/commit` | Commit the push. Returns `202`, and a worker applies it |
| `GET /status` | Read what became of a push |

A commit with content needs `manage_files`. One with only decisions, rules and
terms needs a permission that writes to the project. A change in it that you may
not make is kept as a suggestion. A commit from a viewer is rejected.

A project that no workspace has claimed has the same routes under
`/api/v1/projects/:id/sync/:ref`, with its claim token.

If you write a client of your own, start with the
[server protocol](https://neokapi.github.io/next/contribute/architecture/server/server-protocol),
which is the contract, and
[the server protocol wire](https://neokapi.github.io/next/contribute/implementation/server/server-wire),
which has each field. [How the server applies changes](/developer/changes#pushes)
describes what happens after the commit.

### Event streams {#event-streams}

| Route | What it sends |
| --- | --- |
| `GET …/events` | The changes in a workspace |
| `GET …/:id/convergence/runs/:runID/events` | The events of a run |
| `GET …/:id/automations/runs/:runId/events` | The events of an automation run |
| `GET …/:id/collab/:ref?item=&locale=` | Who has a document open, over a WebSocket |

The first three are server-sent events.

**When a connection ends.** The server checks your sign-in and your permission when
the connection opens, and every 30 seconds after that:

| You receive | What it means | What to do |
| --- | --- | --- |
| A frame `event: closed`, or close code `4403` | You may no longer read it | Don't open it again |
| Close code `4503` | The server couldn't check four times in a row, or it stops | Open it again |
| Nothing: the connection drops | The network, or a restart | Open it again, and wait longer after each attempt |
| `401` when you open it | The token has expired | Renew it once |
| `408`, `429` or `5xx` when you open it | It can work later | Open it again after a pause |
| Another `4xx` | The answer stays the same | Stop |

**A run goes on without you.** It works on the server, and its events are recorded.
Send the last id you received in `Last-Event-ID`, or as `?after=<seq>`, and the
server sends the events after it. A comment frame every 15 seconds keeps a quiet
run's connection open.

**Your own changes.** An event of a workspace has the id of the request that caused
it in `requestId`: the `X-Request-ID` you sent, or the one the server gave. Pass over
the events with the ids of your own requests. The change of a run has none.

**The presence socket** shows each person's name, picture and selected block. It
takes the selected block from you and ignores everything else. A message longer
than 64 KiB closes the socket.

### Connectors {#connectors}

These need the permission to manage connectors, in the workspace and in the
project a connector is bound to. [Connectors](/server/connectors) describes how to
set one up.

| Route | What it does |
| --- | --- |
| `GET …/connectors` | List the connectors |
| `POST …/connectors` | Add one |
| `PUT …/connectors/:id` | Change it |
| `DELETE …/connectors/:id` | Remove it |
| `GET …/connectors/:id/status` | Read its state |
| `GET …/connectors/:id/content` | List what it can read |
| `POST …/connectors/:id/fetch` | Read the content into Bowrain |

A connector in the list has `needs_secrets` when the server's key can't open a stored
secret, with the names of those fields. The connector doesn't run until an update has a
value for each of them. A fetch, a listing of its content or a delivery then returns
`409`. In an update, a secret left blank keeps the stored one, and returns `400` if the
server can't open it.

After its first delivery, a connector to a repository has `last_delivery` in its
status: `at`, `outcome` (`opened`, `updated`, `unchanged` or `failed`), the number of
`files` added or changed, the number `left_out`, and the first few of those as
`left_out_paths`. The files are those of the project in `project_id`. `last_delivery`
is absent once the connector is bound to another project. `files_not_read` is the number
of files its syncs stored that are
[not read for names and terms](/server/connectors/github#names-and-terms), and is absent
when there are none. `POST …/<project>/extraction/read` with `connector_id` and `files`, the
highest number of files to read, starts the reading. It takes the permission `translate`
in the project, and returns `files` started and `files_not_read` left.
`files_not_translated` is the number of files of its first import whose translation nobody
has [started](#runs), and is absent when there are none.
[GitHub and GitLab](/server/connectors/github) has the delivery routes.

### Flows and automation {#flows-and-automation}

| Route | What it does |
| --- | --- |
| `GET …/:id/flows` | List the built-in flows and the project's own |
| `POST …/:id/flows` | Create a flow |
| `GET …/:id/flows/:flowId` | Read a flow |
| `PUT …/:id/flows/:flowId` | Replace a flow of the project |
| `DELETE …/:id/flows/:flowId` | Delete a flow of the project |
| `…/:id/automations` | The [automation rules](/server/automation) |

A flow on the server can use a limited set of [tools and settings](/server/automation#flows).
For a tool or a setting outside it, `POST` and `PUT` return `400`, and
[`ExecuteFlow`](#grpc-api) returns `INVALID_ARGUMENT`.

### Save a record you read {#saving-a-record-against-its-revision}

A flow, a market (`PUT …/markets/:mid`) and a content-memory entry
(`PUT …/translation-memory/:eid`) have a `revision`. Send the one you read as
`base_revision`. When two people have opened the same version, only the first
save is stored.

| Status | Meaning |
| --- | --- |
| `200` | Saved. The body has the new `revision` |
| `409` | Somebody saved it after you read it. Nothing was written. `code` is `flow_changed`, `market_changed` or `memory_entry_changed`, and `current` is the record as it is now |
| `428` | The update had no `base_revision` |
| `404` | It was deleted after you read it. An update never creates a record |

A content-memory entry's revision changes only when its text does.

### Save a term or a voice by field {#saving-by-field}

Several people can edit a concept (`PATCH …/concepts/:cid`) or a voice profile
(`PATCH …/voice-profiles/:id`) at the same time. The body lists the changes:

```json
{
  "changes": [
    { "field": "definition", "was": "Writes your work.", "now": "Keeps your work." },
    { "field": "terms", "now": { "text": "Speichern", "locale": "de", "status": "approved" } }
  ]
}
```

- `was` is the value of the field when you opened the record, and `now` is the new
  value.
- `terms`, the patterns and the examples are lists. A change has one whole entry as
  you read it. Without `was` it adds the entry, and without `now` it removes it. For
  `personas`, `channels` and `locales`, `key` is the name of the entry.
- `ConceptField` and `VoiceField` in `@neokapi/contract-types` list the fields.
  `conceptChanges` and `voiceChanges` in `@neokapi/ui` compute the changes between two
  versions.

| Status | Meaning |
| --- | --- |
| `200` | Saved. The body is the record, with what others changed |
| `202` | You may not decide it. The change waits as a suggestion |
| `400` | The body has no field, a field the record does not have, or a value of another kind |
| `409` with `code: "both_changed"` | A field has another value than `was`. Nothing was written. `fields` lists each such change with `theirs`, and `current` is the record as it is now |
| `409` without the code | An edit of a concept that has to go through a change to the shared context |

### Review and drafting {#review-and-delivery}

| Route | What it does |
| --- | --- |
| `POST …/:id/review/approve-passing` | Approve every translation that passes the checks, the terms and the voice bar. `"dry_run": true` returns the counts and approves nothing. A translation whose original has changed since it was made is left out, and counted in `skipped_original_changed` |
| `POST …/:id/blocks/:ref/bulk-review` | Record one decision on the translations of chosen blocks. `source_revisions` has, by block id, the revision of the original that the person read. A block whose original has changed is left out, with the reason in its result, and the decision applies to the others |
| `POST …/:id/context/redraft` | Queue a new draft of one block in one language |
| `GET …/drafting` | List the streams whose AI drafting is paused, each with the reason. `first_import` has the number of `files` and `languages`, and `may_translate` when the caller can start it |
| `GET …/feed` | The activity in every project you may view, or in `?project_id=` |
| `GET …/:id/feed` | The activity in one project |
| `GET …/:id/feed/:entry/decisions` | The decisions a review entry counts |
| `GET …/:id/feed/:entry/touched` | What an entry affected |
| `GET …/feed/:entry/led-to` | What became of the translations a decision reached: `?show=checked`, `drafted` or `waiting` |
| `GET …/audit-log/verify` | Verify the workspace's audit chain |

`redraft` takes the block's id in `block`, or its content key with `document`
where two files have the same text. The new draft waits for review.

- It needs `translate` for the language. A restricted or published block needs the
  same permission as an edit of it.
- **An approved translation loses its approval**, so its redraft also needs
  `review`. A translation that is approved after your request is kept unless you
  have that permission.
- It returns `409` when no draft would be made: drafting is off for the stream, or the
  source is not ready to be translated.
- If the block's access changes before the draft is written, the job writes
  nothing and fails with the reason.

### The public list of ready languages {#ship-verdicts}

A website can fetch the list of languages that are ready to show. The route needs no
sign-in, and is off until you turn it on: send `{"properties": {"ship_feed_public": "true"}}` to
`PUT …/:id`. A personal workspace can't publish it.

```
GET /api/v1/projects/:id/ship.json
```

| Response | Meaning |
| --- | --- |
| `200` | Each language with `shippable` and `state`: `established`, `translated` or `withheld` |
| `404` | The project doesn't publish the list, or doesn't have the stream in `?stream=` |
| `503` with `Retry-After` | The translations are being checked for the first time |

A language whose translations wait only to be checked again keeps its last entry
for up to 24 hours. Then it is `withheld`. A language with a known failure is
withheld at once. A translation that has the same text as its source is no
reason to withhold a language. [How the server applies the
checks](/developer/convergence#ship-verdicts) has the details.

### Webhooks {#webhooks-inbound}

Bowrain receives these two. [GitHub and GitLab](/server/connectors/github)
describes how to set them up.

| Route | Sent by |
| --- | --- |
| `POST /api/webhooks/forge/:configID` | A repository, on a push |
| `POST /api/webhooks/github-app` | The GitHub App |

## MCP endpoint {#mcp-endpoint}

The endpoint is `/mcp/` on the server's address. [Connect an agent](/connect/mcp)
describes the setup. An agent signs in with an API token or a JWT, and each tool needs
the same permission as its REST route:

| Tool | Permission |
| --- | --- |
| `list_projects` | None. Lists the projects you may view, and with an API token those in the token's workspace |
| `get_project`, `list_streams`, `diff_streams`, `list_blocks`, `get_block`, `read_blocks`, `describe_format`, `list_flows` | `view_content` |
| `create_project` | `manage_files` |
| `update_project` | `manage_project` |
| `create_version`, `merge_stream` | `manage_streams` |
| `apply_edits` | As for each [operation of a change set](#content-changes) |
| `run_flow` | `run_flows`. A write you may not make is left out, and `blocks_left_out` has the number |
| `connector_pull` | `manage_connectors`, in the workspace and the project |
| `connector_status` | `view_content` |
| `tm_search`, `term_search` | `view_content`. The response leaves out the entries of projects you may not view |
| `tm_import` | `manage_memory` |
| `term_add`, `promote_rule` | Any permission that writes. A change you may not make is kept as a suggestion. A term that waits already gets no second one |
| `list_profiles`, `get_voice_guide`, `check_vocabulary`, `get_suggested_rules` | `view_content` |
| `score_voice_compliance`, `suggest_corrections`, `rewrite_in_voice` | `view_content` on the project whose terms the text is checked against |
| `evaluate_rule` | `manage_voice` in the workspace |

A member without the permission gets an error with its name. Somebody outside the
workspace gets the response for a project that does not exist, and so does a member
who may not view the project. An error has the reason, so the agent can correct the
call. When an import or a flow stops partway, it also has how much was written.

## gRPC API {#grpc-api}

The gRPC service streams the progress of a flow and the events of a workspace. It is
on the same port as the REST API. Behind a proxy, send `/neokapi.*` to the server
over HTTP/2, as in [Self-hosting](/server/self-hosting#reverse-proxy).

[`NeokapiService`](https://github.com/neokapi/neokapi/blob/main/bowrain/proto/v1/neokapi_service.proto)
defines the calls. `make -C bowrain proto` generates the Go code from it.

### Permissions {#grpc-permissions}

Send a JWT in the `authorization` metadata. You get one for an API token from
`POST /api/v1/auth/token/exchange`, and it keeps the token's scope.

| RPC | Permission |
| --- | --- |
| `GetProject`, `ListVersions` | `view_content` |
| `ListProjects` | None. Lists the projects you may view |
| `CreateProject` | `manage_files`, and the owner, admin or member role. Needs `workspace_id` |
| `CreateVersion` | `manage_streams` |
| `PullContent` | `manage_connectors`, in the workspace, the project and the project the connector is bound to. Returns the number of items it read |
| `ExecuteFlow` | `run_flows` |
| `Subscribe` | `view_content`, checked for each event on the project it is about |

| Code | Meaning |
| --- | --- |
| `INVALID_ARGUMENT` | The request lacks something, such as `workspace_id` |
| `PERMISSION_DENIED` | You are a member without the permission |
| `NOT_FOUND` | It doesn't exist, or you are outside its workspace |
| `FAILED_PRECONDITION` | It can't be done as things are. The message has the reason |
| `INTERNAL`, `UNAVAILABLE` | The server or a service behind it failed. Send the call again |

### Streaming {#streaming}

`ExecuteFlow` streams the progress of a flow, and `Subscribe` the events that match
its filter. A stream ends with `UNAUTHENTICATED` when the token it was opened with
expires. Open it again with a new token. `Subscribe` also ends that way within 30
seconds of a sign-out or of the deletion of its API token.

The service sends no page text. Read text over the REST API.

### Example in Go {#client-example}

`ExecuteFlow` takes the project's id and a YAML list of tool names under `tools`.
Check the error of the call and of each read: a message can arrive before the
server has finished checking the project.

```go
package example

import (
    "context"
    "fmt"
    "io"

    serverv1 "github.com/neokapi/neokapi/bowrain/proto/v1"
)

func RunChecks(ctx context.Context, client serverv1.NeokapiServiceClient, projectID string) error {
    stream, err := client.ExecuteFlow(ctx, &serverv1.ExecuteFlowRequest{
        ProjectId:  projectID,
        FlowConfig: "name: checks\ntools: [qa]",
    })
    if err != nil {
        return err
    }
    for {
        progress, err := stream.Recv()
        if err == io.EOF {
            return nil
        }
        if err != nil {
            return err
        }
        fmt.Println(progress.Stage, progress.Message)
    }
}
```

## Related {#related}

- [Members and roles](/server/members-and-roles): roles, permissions and API tokens
- [How the server applies changes](/developer/changes): what happens after a call
- [Configuration](/server/configuration): the settings of your own server

Architecture: [System architecture](/developer/architecture), [Content and streams](/developer/architecture/content-and-streams), [Server runs](/developer/architecture/convergence) and [Connectors](/developer/architecture/connectors).

---
title: Server API
sidebar_position: 14
---

# Server API

Architecture: [System architecture](/developer/architecture), [Content and streams](/developer/architecture/content-and-streams), [Server runs](/developer/architecture/convergence) and [Connectors](/developer/architecture/connectors).

Bowrain provides both REST and gRPC APIs for programmatic access to the platform.

The routes kapi uses implement the server protocol in the kapi
architecture docs, starting at [Server protocol](https://neokapi.github.io/next/contribute/architecture/server/server-protocol).

## REST API {#rest-api}

The REST API serves on the configured HTTP port under `/api/v1`. Every route
that touches a workspace's data is workspace-scoped: `:ws` is the workspace
slug, `:id` a project id, and `:ref` the stream (`main` when a project has only
one). API tokens (see [Members and roles](/server/members-and-roles#api-tokens))
authenticate as `Authorization: Bearer <token>`, on the REST API and on the MCP
endpoint alike. A token works only in the workspace it was created in. A
token's scopes narrow what an MCP tool may write, and a tool token's governed
edits are kept as suggestions.

A `4xx` response is about the request, and the same request gets it again. When
the server can't read or write something the response is a `5xx`, and you can send
the request again. Its body has a `reference`: quote it when you report the
problem.

### Health {#health}

```
GET /api/v1/health
```

### Projects {#projects}

```
GET    /api/v1/:ws/projects              # List projects in a workspace
POST   /api/v1/:ws/projects              # Create a project
GET    /api/v1/:ws/:id                   # Get a project
PUT    /api/v1/:ws/:id                   # Update a project
DELETE /api/v1/:ws/:id                   # Delete a project
GET    /api/v1/:ws/:id/blocks/:ref       # Blocks on a stream (?item=&locale=&status=&q=)
GET    /api/v1/:ws/:id/blocks/:ref/:bid  # One block
```

### A place in its document {#passages}

```
POST /api/v1/:ws/projects/:id/streams/:stream/passages/read  # A block inside its document, with what is recorded about it
GET  /api/v1/:ws/:id/preview/:ref                            # A document as its format renders it (?item=&locale=)
```

`passages/read` returns a block and what a reader sees around it: the
component it belongs to, the section it is in, or a page of the document. The
body is a request of the
[passage contract](https://neokapi.github.io/next/contribute/architecture/surfaces/passages):

```json
{"ref": {"doc": "docs/guide.md", "block": "u-b2", "edition": "nb"}}
```

Each unit in the response has its role, its text in both languages, and the
revision to send back with a change. `document.owner` is there when the original
is edited elsewhere: its `kind` is `repository` or `connector`, and the server
rejects an edit of the original. The marks are the terms, findings,
proposals, decisions, changes and notes recorded about those units. `link` opens
the same place in the web app. Send `"extent": "document"` to read the whole
document in pages: `before` and `after` are the cursors to the rest. You need
permission to view the project's content.

`preview` returns the document in its own language, or in the language in
`locale`. A block with no translation shows the original. For a language the
project does not write, it returns `404`.

### What waits for a decision {#review-queue}

```
GET /api/v1/:ws/review/queue  # Everything you may decide in the workspace (?project=&stream=&kind=&locale=&assigned=me&limit=&cursor=)
```

The queue lists these kinds of entry, in this order: `change` (a proposed change
to the shared context), `suggestion` (a rule or a term somebody or a scan
proposes), `conflict` (a source text that changed on the server and in its
file), `source` (a proposed change to a source text, or an approval of one) and
`translation`. Without `project`, it reads each project you can view on its
default stream.

An entry is an address and one line. `place` is the document, the block and the
language it is about, in the form `passages/read` takes. `line` describes what
waits, and `assignee` is who it waits for. The entry has no page text, so a client
reads the passage when it shows the entry. The place of a suggestion is where it
was recorded, and its text can have changed since.

The first page has `counts`: how many entries of each kind you may decide, and
how many translations wait in each language. A kind you may decide nowhere is
absent, and an entry you may not decide is neither listed nor counted. A change
you wrote yourself is listed with `own` and left out of the count when another
member has to approve it. A suggestion whose answer waits in a change is listed
as that change. `mine` marks an entry you wrote. `limit=0` returns the counts
alone. `next` is the cursor of the following page.

In one project, four more parameters narrow the queue to translations:

| Parameter | What it keeps |
| --- | --- |
| `document` | One document, by its path |
| `collection` | One collection, by its id. Empty keeps the documents in no collection |
| `pinned` | The blocks of a pinned collection, by its id. The response describes it in `pinned` |
| `written` | `agent` keeps the translations a model or an agent wrote, and `mine` those of them you directed |

A client that opens one entry reads the details from the route of its kind:

```
GET  /api/v1/:ws/changesets/:id                  # A change
GET  /api/v1/:ws/:id/rules/:stream/decide        # The questions about the context log (?counts=)
GET  /api/v1/:ws/:id/context/deck/card           # One proposed term (?kind=&item=&stream=)
GET  /api/v1/:ws/:id/source-proposals            # Proposed changes to a source text
GET  /api/v1/:ws/:id/pending-review/:ref         # One translation with its evidence (?block=&locales=)
POST /api/v1/:ws/:id/context/uses                # Where the project writes a wording (?stream=)
```

`concept_names` in a change has the name of each concept it edits, by the concept's id.
`affected` lists the first texts it changes a check for, each with its project,
its stream and its place. Both leave out the projects you may not view. The
texts are looked up when the change is submitted, so a draft lists none.

`rules/:stream/decide` returns how many texts each answer changes. To count them,
the server reads every source text of the stream. With `?counts=false` the response
comes at once, without the counts: each question has the place it was seen in, and
is marked `uncounted` where a count is to come. Read the counts with a second
request. Requests for the same counts at the same moment share one read, and a
read ends when no request waits for it.

`context/uses` takes `{"forms": ["quick cast"]}` and returns `blocks`, how
many source texts have one of the wordings as whole words, and `places`, the
first of them by document. A large project is read up to a limit. `complete` is
then `false`, and the full number can be higher than `blocks`.

A conflict comes with both texts in `conflict`: `server_runs` and `pushed_runs`.
You need permission to edit that source text to see it and to answer it:

```
POST /api/v1/:ws/:id/conflicts/:conflict/decide  # Settle a conflict
```

Send `{"answer": "server", "shown": "…"}` to keep the server's text. Your file
keeps its own. The answer `pushed` takes the file's text, and `text` stores the
one you send in `runs`. For a text that its file no longer has, `pushed` removes
it with its translations. `shown` is the conflict's `revision`.
If one of the texts changed after you read it, the route returns `409` with the
conflict as it reads now. You can answer in a collection that `kapi.yaml`
declares, where you can't otherwise edit the source text.

### Content changes {#content-changes}

```
POST /api/v1/:ws/projects/:id/streams/:stream/changes  # Apply a change set to a stream
POST /api/v1/:ws/projects/:id/streams/:stream/changes/propose   # Propose a change set to the source owners
POST /api/v1/:ws/projects/:id/streams/:stream/changes/read      # A page of an item's blocks
POST /api/v1/:ws/projects/:id/streams/:stream/changes/describe  # What the stream accepts for a format
POST /api/v1/:ws/projects/:id/streams/:stream/changes/history   # A translation's recorded changes
PUT  /api/v1/:ws/:id/blocks/:ref/:bid/access            # Move a block along the access ladder
POST /api/v1/:ws/:id/blocks/:ref/:bid/rollback          # Restore a translation to an entry of its history
POST /api/v1/:ws/:id/revert                             # Revert the changes recorded under one correlation id
POST /api/v1/:ws/:id/restore-to-point                   # Restore a stream to a version or a change-log cursor
GET  /api/v1/:ws/:id/blocks/:ref/:bid/notes             # A block's notes, oldest first
```

A person changes a stream's content, decides on a translation and annotates a
block through the changes route. Its body is a `kapi.change/v1` change set, the
form `kapi apply` and the `apply_edits` tool take (see [Change
sets](https://neokapi.github.io/reference/cli-contract#change-sets-kapi-apply)).
Each operation addresses one edition of one block as `{doc, block, edition}`:
`doc` is the item's path in the stream, `block` is the block's key, its name or
its id, and an empty `edition` is the source. Each operation includes `if_match`,
the revision the sender read. The response is a `kapi.change-result/v1` document.

A change set that applied, previewed or was partly committed returns `200` with
its status. A rejected change set writes nothing, and its status code is the one
its first rejection's code maps to:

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

`propose` takes the same change set and writes none of it. It files one source
proposal for each block, which a member with `edit_source` approves or rejects.
It needs the `review` permission and permission to view the content. Its
operations are `replace_text` and `set_content` on the source. The response lists
the `proposals` it filed as `{id, at}` and the `refused` blocks as `{at, error}`.
For a wording that already waits for approval, the response has the proposal it
waits in. The source of an item that a connector or a push owns takes no proposal here.

The read routes return what a change set needs before it is sent, and each
needs permission to view the project's content. `read` takes `{doc, blocks,
editions, cursor, limit}` and returns one page of the item in `doc`: each
block's reference, the revision to send as `if_match`, its text and its
translations. A page holds 100 blocks when `limit` is absent and never more
than 1000, `next` continues the read, and a cursor from an item that has
changed since is rejected `stale`. `describe` takes `{format}` or `{doc}`.
`history` takes `{ref, limit}` and lists a translation's saves, most recent
first, with who made each and the revisions around it. A rejected read returns
`error`, `code` and the whole `refusal`, with the status in the table above.

A `stale` rejection includes the edition's current revision and text, so the
sender can decide again on the current wording. A revision covers an
edition's content, inline codes included; a source edit or a review decision
leaves a translation's revision where it was. The editor's blocks payload
includes each served translation's revision in `target_revisions` and the
original's in `source_revision`, and the `get_block` tool returns the
translations' revisions as `revisions`.

The web editor, the review surfaces and the desktop app send every save and
decision with the revision they rendered from `target_revisions`
(`packages/editor/src/changes/`). A decision also sends the revision of the
original shown beside the translation as its `basis`, and the server rejects
it as `stale` on `basis` when the original has changed since. The surface then
shows the new original, and nothing is decided. On any other `stale` rejection the
surface shows the person the current translation and sends the operation
again on the rejection's revision only when they choose to. On a `gate_failed`
rejection of a save it lists the operation's failing findings and, when the
person chooses to save anyway, sends the same change set again with
`gate: "report"`, which the server accepts from a person and records with the
overridden findings. A translation is always sent as `runs`: a plural as one
plural run with its forms, a content-memory match as the `target_runs` the
match lookup serves, and an inserted term appended to the translation's runs,
so inline codes and plural structure are sent with the edit. Notes and entity
marks are `annotate` and `unannotate` operations on the source edition, anchored
at run positions in `source_runs`, which the blocks route serves for any source
that is more than one run. The
server checks each operation's `if_match`, so an edit to a translation that
changed since the sender read it is rejected.

The server checks each operation against what the sender may do on the project:

- `set_content`, `replace_text` and `remove_edition` on a translation take the
  `translate` permission for its language. On the source they take
  `edit_source`, and the source of an item a connector syncs is edited at the
  connector. A block whose access is restricted accepts an edit from its owner or
  a reviewer of the language, and a published block from a project manager.
  The access route moves a block along that ladder (`open`, `restricted`,
  `published`) and is recorded as `content.access_changed`: restricting or
  publishing takes `review`, un-publishing takes `manage_project`, and a
  publish is subject to the workspace's separation-of-duties policy for every
  language it publishes.
- `decide` records a review decision. `establish` takes the `review`
  permission for the language and is subject to the workspace's
  separation-of-duties policy; a change set that also writes the translation
  it approves is approving the sender's own wording. An `establish` of a
  translation the sender directed (an agent's or a run's work) in a team under
  a warn or block policy is recorded as the sender's self-review and rejected
  with `self_reviewed`; another reviewer has to send the `establish`. `reject` takes
  the `review` permission too. It returns the translation to draft, and the
  translation leaves the review queue until a new draft replaces it. `reasons`
  and the change set's `note` go to that draft. `withdraw` returns it to
  translated and takes `translate`. It takes `review` where it would take back
  an approval or a rejection of the wording the translation has now. The write
  checks this again, so a decision that arrives in between stands.
  Each decision is written to the decision ledger and the workspace's content
  memory, as approve-passing writes it. `prereview` records a pre-review: the
  `score` (required, 0 to 100) and `reasons` an agent gives the translation,
  filed under `agent/<client>` against the revision in `if_match`. It moves no
  status and takes `translate` for the language. Only an agent sends it, over
  the server MCP; the changes route rejects a person's `prereview` with
  `not_permitted`, because the queue shows a pre-review as AI advice. Each
  entry of the pending-review queue includes it as `pre_review`, and the review
  context as the judgement's `ai_score`, `ai_model` and `ai_findings`, while
  the translation is at that revision.
- A note is an `annotate` of type `note` on the source, which anyone who may
  read the content leaves; the server stamps it with its author and the time
  it was stored. An `annotate` under an existing note's id rewrites it and an
  `unannotate` removes it, each sent by its author or a project manager. A
  note on a translation is rejected. An entity is an annotation of type
  `entity` on the source, and takes `edit_source`.
- An agent may neither send `gate: report` nor write without the revision it
  read, and records no review decision other than a pre-review (`prereview`).
  The server MCP limits an agent to the permissions the project access
  middleware resolves for the user it acts for, with the same resolver; when
  the workspace or the user's membership cannot be read, the call fails and
  the agent can try again.

Before a change set is committed, the server checks each edition it changes
against the checks that apply where the item sits, resolved as the editor's
check routes and the ship gate resolve them. When the terms or the voice can't be
read, the server rejects the change set, because it can't check it. A translation
is checked against the rule checks, with placeholder integrity against its source,
the protected terms and the term gate. A translation that keeps its source's text is accepted
here, as local kapi accepts it, and fails the ship gate until a person approves
the pair or a term keeps the text. The source is checked against the voice profile's
rules and the workspace's retired, forbidden and competitor terms. A failing
finding rejects the change set with
`gate_failed` and the findings, unless a person sends `gate: report`. Only
deterministic checks run at commit.

The term gate keeps an in-memory snapshot of the terms that apply in a project,
which the commit check, the ship-state pass and the review queue share. Every
write to the terms store gives the workspace's terms a new revision
(`tb_revision`, in the transaction of the write), and the server keeps one
snapshot per project under the revision it was read at. A call reads the
revision first and reads the whole terms again only when it changed, so a check
costs one query while nobody writes the terms, on every replica. The migration
that adds `tb_revision` gives every workspace that already has terms a first
revision.
A server drops a project's snapshot when the workspace's revision reads empty. A
write made outside the store, such as one-off SQL, moves no revision; the next
write through the store, or a restart, brings the snapshot up to date.

What a server keeps is limited by size: 64 MB of snapshots in all, and 32 MB
for one project. The snapshot used least recently makes room for another, and
one that no check has read for ten minutes is dropped. A project whose terms
need more than 32 MB is checked by all of them, but every check reads them from
the database. The server then logs one warning with the project and the size.
As a guide, 3,000 concepts take about 5 MB in four languages and 20 MB in
twenty.

The writes of a change set, the block history and the change log are written in
one transaction that holds the blocks' rows, and the revision each operation
specifies is compared inside it, so a change committed between the sender's
read and the write causes the operation to be rejected as `stale`. Each history
entry records the sender and the change set's correlation id, which `revert`
takes, and each committed change set is recorded as a `content.changed` event.

Rollback, revert and restore apply what they restore as a change set from the
person who asked, against the revision each translation has when the route
reads it: rollback sets the content of the history entry, inline codes
included, and a translation that did not exist at the restored point is
removed. They read only the history entries that record content: an entry
that records a removal restores none, and a rollback to a decision entry is
rejected with `422`. A rollback takes the revision the caller read as
`base_revision`. A translation that changed since the route read it keeps its
current content. The restored wording is written even when it brings back
findings.

### Sync {#sync}

The `kapi-bowrain` plugin uses the sync routes. A push declares its tree,
uploads only what the server is missing, and commits a manifest; a pull reads
the server's tree and the changes since the client's ref.

```
GET  /api/v1/:ws/:id/sync/:ref/tree             # The declared tree
POST /api/v1/:ws/:id/sync/:ref/wordings         # Which wordings of a file the server never had
GET  /api/v1/:ws/:id/sync/:ref/ref              # The server's current ref
GET  /api/v1/:ws/:id/sync/:ref/pull             # Changes since a ref
GET  /api/v1/:ws/:id/sync/:ref/blocks           # Blocks by id
GET  /api/v1/:ws/:id/sync/:ref/status           # Standing of an in-flight push
GET  /api/v1/:ws/:id/sync/:ref/blobs/:key       # Download a blob
POST /api/v1/:ws/:id/sync/:ref/push/init        # Declare the tree; receive what to upload
POST /api/v1/:ws/:id/sync/:ref/push/uploads     # Presigned upload URLs for the chunks
PUT  /api/v1/:ws/:id/sync/:ref/push/chunks/:uploadId/:chunkIndex   # Proxied chunk upload
POST /api/v1/:ws/:id/sync/:ref/push/commit      # Commit the manifest (202; a worker applies it)
```

A commit that carries content needs `manage_files`. A commit that carries only
its context ledger part and its terms part needs any permission that writes to
the project. Each operation in those parts is then checked where it lands, and
an edit its pusher may not make is kept as a suggestion. A viewer's commit is
rejected.

The governance in `kapi.yaml` travels in the ledger part as a `governance.write`
operation. It holds the governance document (`kapi.yaml` minus flows, plugins,
gates and platform keys) and the settings that `kapi.yaml` owns: `converge_policy`,
`translate_after` and `term_rules`. Each write has the id of the write it
replaces. The server applies one only when that is the project's current
governance write, and rejects a stale one with `409 governance_moved`. A pushed
write that holds what the current one holds is never stale. A write from a
caller without `manage_project` is kept as a suggestion and changes nothing.
The server rejects a write whose document it cannot read, or whose settings
fall outside the schema of `kapi.yaml`. When the server applies a write, it replaces
the project's governance document and its settings in the same transaction.
Each change is recorded as a `project.setting_changed` audit event with the
actor and the value before and after.

`term_rules` contains the rules of `kapi.yaml` as `core/profile.RecipeTermRules`
encodes them: `all` for the rules on flow steps and in `defaults.tools`, and
`locales` for the ones under `defaults.locales.<lang>.tools`. The project stores
them in its `term_rules` property. The ship-state pass, the review queue and
approve-passing read them through the term gate (`store.RecipeTermRulesOf`),
and the translation and recycle jobs add them to the rules the workspace terms
give, a `kapi.yaml` rule replacing the stored rule for the same term.

A pull walks the stream's change log forward from the client's cursor and
serves each changed block under the item it belongs to. A page contains each
block once, at its latest change since the cursor, so a pull from the start
serves every block once, and a block that changes after its page is sent
appears again on a later page. A block row that
belongs to no item is left out of the response, and the cursor the response
returns still moves past its change, so every client continues from the same
place. The server logs how many such rows a pull left out.

Server work that drafts from the blocks it read, such as the translation and
extraction jobs, pseudo-translation, content-memory translation, applying
content memory in bulk and the passes of a flow run, commits what it produced
as a change set from the tool, against the revision of each edition it read.
The spans a tool marks are guarded by the revision of the edition they lie on.
A block whose source moved, or whose translation a person changed, since the
read keeps its current content, and the rest of the change set is committed;
the server logs how many blocks a commit left out, by code. A removed item
stays removed. The block annotations and properties a tool writes
(content-memory candidates, extracted terminology) are written in a second,
held write, which source settlement and the review recheck also use: those two
check content without changing it. A row takes this data while its source, and
the translation in each language the work was about, still read as the work left
them. A change to another language of the block has no effect on it, so two jobs
can draft two languages of a block at the same time. Work that is for no one language,
such as a verdict on the whole block, is written only when every edition still
reads as it did. The candidates of all languages are held together, and each
job adds and replaces only its own: a new draft replaces the candidate of the
last draft in its language, and a candidate read from the file stays. The
properties such work records on a block, such as the source settlement stamp,
are stored without changing the block's stored context hash, so the producer's
next push compares against the hashes its own push stored and uploads only what
changed.

Approving a source proposal is the approver's edit of the source through the
changes route's rules, guarded by the source the proposal was made against.
Three writers change what a row stores beside its content without a change set:
a review decision's status (applied as the `decide` operation is committed), the
term candidate an entity's promotion adds, and a push, which applies a
producer's state. The first two hold the block's row while they write, and a
push holds the stream's write lock alone, so a change set's write waits for it
to commit. The
`write_overlay` automation action writes annotations and plugin overlays and
rejects a translation.

A push asserts the ref it last observed only for the governance it writes. It
asserts the decisions component when its records include a decision (a review
state, an approval, a translation held for review, an assignee or a note), and
the server rejects it with `409 governance_moved` when another decision has
been committed since. Records that only record what was produced for a block assert nothing
and merge by record time. The decisions component folds decisions alone, so the
records a server run writes while it drafts leave it where a client read it. The
worker makes the same assertion again inside the push's transaction, against the
ledger as it stood before the push wrote anything, so rows the push itself
changes never count against it.

A removal deletes a file's content and leaves its decisions in place. The
item row stays as the anchor those rows are keyed on, because the producer's
committed record still contains the decisions and a producer sends that record again
only when its fold changes: rows dropped here would have nothing to restore them.
Content pushed to that path again is stored on the same item, and the ledger
still contains those decisions. An item with no decision is removed outright, and
the tree the server serves leaves out an item with no blocks, so a producer
never receives a file it does not have.

A server run begins by waiting for the project's pushes that are still queued or
being applied, up to a limit, and settles source only after them. A client
confirms a push for a few seconds before it may start a run, and a large push
applies for longer, so settlement reads what the push wrote rather than the
blocks the push is about to change or remove.

A push applies under a write lock on its project stream, and so does removing a
file from the editor. The server's block writes on that stream, write-backs
among them, share the lock with one another. A block write waits for an
applying push to commit and a push waits for the block writes already in
progress, and both complete. A write-back that waited skips the blocks the push
removed or changed.

`POST /:ws/:id/source-proposals` takes the new source as text in which each
inline code stands as its marker, `<x id="…"/>`. It returns 422 when a code of
the source is missing, because an approval would remove that code from the
document. The words of the source sent without markers keep their codes. Neither
this route nor `…/changes/propose` takes a proposal for a plural or a select.

Approving a source proposal is rejected when the block's source differs from
the source the proposal was made against, and the proposal stays open.
The transaction that writes the new source also records the approval, so an
approval whose write fails leaves the proposal open.
A block removed in the meantime stays removed, as it does for a rollback, a
batch revert or a flow run over the project's blocks.

A write that gives a block's source exactly the wording of an open proposal,
inline codes included, closes the proposal with the status `settled`. It
does not matter who writes it: a member, an assistant, or a push. `decided_by`
is the writer, and the audit log records `source.proposal.settled`. Approving
an open proposal whose wording the source already has closes it the same way:
the response is status 409 with "the text already has this wording", and
`decided_by` is `system`, because there is no record of who wrote it. The member
who proposed a change gets a notification when it is approved, rejected or
settled by somebody else, as long as they may still read the content.

The same routes exist under `/api/v1/projects/:id/sync/:ref/...` for a project
that has not yet been claimed into a workspace, authenticated by its claim token.
See [`kapi push`](/connect/push-and-pull#what-a-push-sends) for what a client sends and receives.

### Event streams {#event-streams}

A workspace's changes, an automation run and a server run are server-sent event
streams, and presence is a WebSocket. The server checks the caller of a
connection when it opens, and again every 30 seconds: the sign-in or the token
has to be valid, and the caller has to be allowed to view the project or the
workspace. When a check fails, the connection ends:

| Connection | How it ends | What the client does |
| --- | --- | --- |
| An event stream | a last frame with `event: closed` and no data | does not open it again |
| A WebSocket | close code `4403` | does not open it again |

An event of the workspace's stream has the id of the request that caused it in
`requestId`: the `X-Request-ID` the client sent with it, or the one the server
gave. A client that reads the result of its own change passes over the events
with that id. The change of a run has none.

A client opens every other connection it loses again, after a pause that grows
with each attempt. After a `401` it renews its token once. Every other `4xx`
response to an event stream is final, except `408` and `429`.

When the database doesn't respond, the connection stays open. It ends only after
four failed checks in a row, with close code `4503` on a WebSocket.

The presence socket of a document, `/api/v1/:ws/:id/collab/:ref?item=…&locale=…`,
shows the people who have the document open to each other. The server sends
each person's name and picture from their account, and the block they have
selected. It reads the selected block from the client, and passes it on when the
document has that block. It ignores everything else a client sends, and closes
the socket on a message longer than 64 KiB.

A run's event stream sends a comment frame every 15 seconds while a stage works
in silence, which is well inside the 60 seconds any connection may sit idle
between a client and this server. The comment contains no id and no data, so it
moves no resume point and no client renders it. A client whose connection drops
resumes from the last event id it received, through the `Last-Event-ID` header
or `?after=<seq>`, and the server replays the persisted events past that point.
A run executes on the server: it continues, and its events are recorded,
whether or not anyone is watching the stream.

### Connectors {#connectors}

Connector instances are workspace-scoped and require the manage-connectors permission. A connector bound to a project also needs that permission on its own project for every route that reads from it, writes through it or removes it. See [Connectors](/server/connectors) for setup guides.

```
GET    /api/v1/:ws/connectors              # List active connectors
POST   /api/v1/:ws/connectors              # Add connector
PUT    /api/v1/:ws/connectors/:id          # Update connector
DELETE /api/v1/:ws/connectors/:id          # Remove connector
GET    /api/v1/:ws/connectors/:id/status   # Sync status
GET    /api/v1/:ws/connectors/:id/content  # Browse available content
POST   /api/v1/:ws/connectors/:id/fetch    # Fetch content from the external system
```

A connector in the list has `needs_secrets` when the server's key can't open a stored secret, with the names of those fields. The connector doesn't run until an update has a value for each of them. A fetch, a listing of its content or a delivery then returns `409`. In an update, a secret left blank keeps the stored one, and returns `400` if the server can't open it.

The status of a connector to a repository has a `last_delivery` after the first delivery: `at`, `outcome` (`opened`, `updated`, `unchanged` or `failed`), the number of `files` added or changed, the number `left_out`, and the first few of those as `left_out_paths`. The files are those of the project in `project_id`. `last_delivery` is absent once the connector is bound to another project.

### Flows and automation {#flows-and-automation}

```
GET    /api/v1/:ws/:id/flows               # List flows (built-in catalog + project flows)
POST   /api/v1/:ws/:id/flows               # Create a project flow
GET    /api/v1/:ws/:id/flows/:flowId       # Get one flow
PUT    /api/v1/:ws/:id/flows/:flowId       # Replace a project flow
DELETE /api/v1/:ws/:id/flows/:flowId       # Delete a project flow
       /api/v1/:ws/:id/automations         # Automation rules (see Automation)
```

Runs are started and observed through the run routes under a project;
the Runs view and `kapi up` are their clients. See
[Automation](/server/automation).

### Saving a record against its revision {#saving-a-record-against-its-revision}

Some records people edit have a `revision`, a token the server replaces on
every write: project flows, markets (`PUT /api/v1/:ws/markets/:mid`) and
content-memory entries (`PUT /api/v1/:ws/translation-memory/:eid`). Every read
returns it. An update sends the revision it was made on as `base_revision`, and
the server checks it in the same statement that writes, so of two people who
opened the same version only the first save succeeds.

| Status | Meaning |
| --- | --- |
| `200` | Saved. The body is the record with its new `revision`. |
| `409` | Someone saved the record after you read it. The body's `code` is `<kind>_changed` (`flow_changed`, `market_changed`, `memory_entry_changed`) and `current` is the record as it stands. Nothing was written. |
| `428` | The update had no `base_revision`. A client built before the record had one cannot save it; update the client. |
| `404` | The record was deleted after you read it. An update never creates one. |

A content-memory entry's revision changes only when its text does. An approval
that records itself on an entry, or a merge that adds its origin, leaves the
revision where it was, so it never causes an edit someone is making to be
rejected.

### Saving a concept or a voice by field {#saving-by-field}

A concept (`PATCH /api/v1/:ws/concepts/:cid`) and a voice profile
(`PATCH /api/v1/:ws/voice-profiles/:id`) are saved field by field, so several
people can edit one at the same time. The body lists the changes:

```json
{
  "changes": [
    { "field": "definition", "was": "Writes your work.", "now": "Keeps your work." },
    { "field": "terms", "now": { "text": "Speichern", "locale": "de", "status": "approved" } }
  ]
}
```

- `was` is what the field held when the person opened the record, and `now` is
  what it shall hold.
- `terms`, the patterns and the examples hold entries, and a change contains one
  whole entry as it was read. Without `was` it adds the entry, and without `now`
  it removes it. For `personas`, `channels` and `locales`, `key` is the name of the
  entry.
- `ConceptField` and `VoiceField` in `@neokapi/contract-types` list the fields.
  `conceptChanges` and `voiceChanges` in `@neokapi/ui` compute the changes
  between two versions.

| Status | Meaning |
| --- | --- |
| `200` | Saved. The body is the record as it stands, with what others changed. |
| `202` | The person may not decide it. The save waits as a suggestion. |
| `400` | The body has no field, a field the record does not have, or a value of another kind. |
| `409` | With `code: "both_changed"`: a field holds something else than `was`. `fields` lists each such change with `theirs`, what the field holds, and `current` is the record as it stands. Nothing was written. Without the code: a governed edit of a concept, which goes through a change set. |

### Review and delivery {#review-and-delivery}

```
POST /api/v1/:ws/:id/review/approve-passing   # Bulk-approve every block passing checks, checked terminology and the voice bar
POST /api/v1/:ws/:id/blocks/:ref/bulk-review  # One review decision on the translations of chosen blocks
POST /api/v1/:ws/:id/context/redraft          # Queue a new draft of one block in one language; it lands in review
GET  /api/v1/projects/:id/ship.json           # Public per-locale ship manifest
GET  /api/v1/:ws/audit-log/verify             # Verify the workspace audit chain
GET  /api/v1/:ws/feed                         # The same feed for every project the caller may view, or for ?project_id=
GET  /api/v1/:ws/feed/:entry/led-to           # The translations a decision had checked, drafted again or left waiting for the caller (?show=), paged
GET  /api/v1/:ws/drafting                     # The streams whose AI drafting is paused, each with the reason
GET  /api/v1/:ws/:id/feed                     # The project's feed: pushes, runs, reviews, changes to kapi.yaml, context and change sets
GET  /api/v1/:ws/:id/feed/:entry/decisions    # The decisions a review entry counts, with the translations as they stand
GET  /api/v1/:ws/:id/feed/:entry/touched      # The blocks, collections and terms an entry affected, paged; for a push with what it changed
```

`approve-passing` with `"dry_run": true` returns the same counts and approves
nothing, so a client can show what it is about to approve.

A re-draft needs the translate permission for the language. `block` is the
block's id, or its content key with `document` where two files have the same
text. The response is `409` where no draft would be made: on a stream whose
drafting is off, and for a source that is not ready to be translated. A restricted
or published block takes the same permission as an edit of it, and `503` means
that the access state could not be read. The job records that state. If the block
has another one when the draft is written, the job writes nothing and fails with
the reason. When the block's
translation is approved, the re-draft withdraws the approval, so it also needs
the review permission for that language. The job records whether the
requester held it. A translation approved after the request is kept unless
they did, and a re-draft replaces only the edition it names. A flow run, a
re-draft or another tool job stores its output at `translated` at most, and
it never replaces an approved translation except in a cleared re-draft. A
draft that leaves out an approved translation keeps it too. Its history records no author:
the member who started the job is recorded as its director (`directed_by`).

### Ship verdicts and the public manifest {#ship-verdicts}

`ship_verdicts` holds one row per translation: whether it fails the rule checks
or the terms, the term verdict, and where its voice score stands against the
voice's bar. A row records the revisions of the source and the translation it
judged, and the gate's fingerprint. The fingerprint covers the source language,
the terms snapshot, the term rules of `kapi.yaml` and the voice of each language. A
collection with a voice of its own has a fingerprint of its own. The ship states
and the compliance rate count the rows that match both. The review queue, the
deck, the document page and `approve-passing` hold the text, so they judge it
there with the same gate (`termGate`).

A request judges up to a thousand translations itself. When more wait, it
returns their number (`check_pending_blocks` in the dashboard's language
stats) and hands the stream to the server's background pass
(`bowrain/server/shipjudge.go`). The pass stores each page of verdicts as it
goes and gives the next stream a turn after 30 seconds. An advisory lock keeps
one server on a stream at a time. When that server stops, the next read or push
starts the pass again, and it judges what is left.

A row also keeps the voice score and what the findings took from each dimension,
as numbers. `GET /:id/voice/:ref/summary` adds the present ones up by language
and voice, and returns how many translations wait. Its response holds no text.
`voice_days` holds the sums of each UTC day. A pass that ends replaces the day's
rows of its stream. An edit gets a pass five minutes later, and the edits made
meanwhile are in it. The trend, the drift check, `/voice/rollup` and the context
profiles read `voice_days`. A trend starts with the first day recorded, and the
drift check leaves out a day with translations waiting.

When the terms or the voice can't be read, the routes that show a verdict return
`503` and store none.

`GET /projects/:id/ship.json` returns `404` for a stream the project doesn't
have. `main` and the project's default stream always exist. While a language
waits only for the pass, the manifest repeats its last finished entry, kept in
`ship_feed`, for at most 24 hours from the first read that found it waiting.
Then the language is `withheld`, and the server logs one error. A language is
listed as `translated` when only translations that are their source's text hold it
back (`same_text` in `ship_verdicts`). For a stream with no finished entry at
all, the route returns `503` with `Retry-After` until its first pass ends.

### Webhooks (inbound) {#webhooks-inbound}

```
POST /api/webhooks/forge/:configID      # Repository push webhook (token mode)
POST /api/webhooks/github-app           # GitHub App webhook
```

### Running the Server {#running-the-server}

```bash
bin/bowrain-server --port 8080 --host 0.0.0.0 \
    --database-url postgres://bowrain:password@localhost/bowrain
```

The server requires PostgreSQL. See [Configuration](/server/configuration) for
the complete environment-variable and flag reference.

## MCP endpoint {#mcp-endpoint}

The MCP tools are at `/mcp/`, for a caller signed in with a JWT or an API token.
Each tool requires the same permission as its REST route, on the project or
workspace in the call, narrowed by the token's scopes, the project's grant and its
language limits, as on the route:

| Tool | Permission |
| --- | --- |
| `list_projects` | Lists the projects you may view in the workspaces you belong to; with an API token, those its scopes reach in the token's workspace |
| `get_project`, `list_streams`, `list_flows`, `list_blocks`, `get_block`, `diff_streams`, `read_blocks`, `describe_format` | `view_content` |
| `create_project` | `manage_files` |
| `update_project` | `manage_project` |
| `create_version`, `merge_stream` | `manage_streams` |
| `apply_edits` | Each operation is checked against the stream's policy: `translate` in its language, `edit_source` for the source, `review` to approve |
| `run_flow` | `run_flows`, and each write the flow makes is checked as in `apply_edits` |
| `connector_pull` | `manage_connectors`, on the workspace and the project |
| `connector_status` | `view_content` |
| `tm_import` | `manage_memory` |
| `tm_search`, `term_search` | `view_content`. The response leaves out the entries and concepts of projects you may not view |
| `term_add`, `promote_rule` | A workspace write; a governed change you may not make is kept as a suggestion |
| `list_profiles`, `get_voice_guide`, `check_vocabulary`, `get_suggested_rules` | `view_content` |
| `score_voice_compliance`, `suggest_corrections`, `rewrite_in_voice` | `view_content` on the project, whose terms the text is held to |
| `evaluate_rule` | `manage_voice` on the workspace |
| `execute_script` | Not available on a server that checks membership |

A flow run writes only what you may write. The run leaves out each write you
may not make, and reports how many in `blocks_left_out`.

A member without the permission receives an error that includes its name. A caller
outside the workspace receives the response for a project or workspace that does
not exist. So does a member who may not view a project, or a connector bound to
one.

An error has the reason why the call can't be done, so the assistant can correct
it. When the server can't read or write something, the error shows that the call
can be sent again, and has a `reference` as in the REST API. When an import or a
flow stops partway, the error shows how much of it was written.

## gRPC API {#grpc-api}

The gRPC API provides streaming access. It is **multiplexed onto the same HTTP
port** as the REST API using h2c (cleartext HTTP/2): requests carrying
`Content-Type: application/grpc` are routed to the gRPC handler, everything else
to the REST handler. There is no separate gRPC port or TLS flag; the server
runs behind a TLS-terminating reverse proxy in production (see
[Self-hosting](/server/self-hosting#reverse-proxy)), which routes `/neokapi.*`
to the server.

### Service Definition {#service-definition}

[`NeokapiService`](https://github.com/neokapi/neokapi/blob/main/bowrain/proto/v1/neokapi_service.proto)
defines the project, version, connector, flow and event operations.
`PullContent` calls the server's connector service and returns the number of
items it fetched. The checkout sync protocol carries block content separately.

### Permissions {#grpc-permissions}

A caller signs in with a JWT in the `authorization` metadata. Each RPC requires
the same permission as its REST route, narrowed by the scopes of the API token
the JWT was exchanged for:

| RPC | Permission |
| --- | --- |
| `GetProject`, `ListVersions` | `view_content` |
| `ListProjects` | Lists the projects you may view in the workspaces you belong to |
| `CreateProject` | `manage_files`, with the owner, admin or member role |
| `CreateVersion` | `manage_streams` |
| `PullContent` | `manage_connectors`, on the workspace, the project and the project the connector is bound to |
| `ExecuteFlow` | `run_flows` |
| `Subscribe` | `view_content`, checked per event on the project it is about |

`CreateProject` requires `workspace_id`, and returns `INVALID_ARGUMENT` without
it. Set a project's properties after you create it. A member without the
permission receives `PERMISSION_DENIED`. A caller outside the workspace receives
`NOT_FOUND`, the response for a project that does not exist.

The message of a `FAILED_PRECONDITION` has the reason why the call can't be done
as things stand. `INTERNAL` and `UNAVAILABLE` mean that the server or a service
behind it failed, and you can send the call again.

### Streaming {#streaming}

Two RPCs use server-side streaming:

- **ExecuteFlow**: streams progress updates during flow execution
- **Subscribe**: streams events matching the subscription filter, for the
  projects you may view. An event carries the fields the workspace event stream
  sends.

A stream ends with `UNAUTHENTICATED` when the token it was opened with expires.
Open it again with a new token to continue. `Subscribe` also ends that way within
30 seconds of a sign-out or of the deletion of its API token.

Block content is not sent through this service. It moves over the canonical
`neokapi.content.v1` sync wire (`core/proto/sync/v1/sync.proto`), which
transports runs, overlays, segmentation and source-locale losslessly.

### Client Example {#client-example}

Pass a configured client and an authenticated context with a deadline.
The server requires the project ID. `ExecuteFlow` takes a YAML list of
tool names under `tools`. Handle errors from both starting and reading
the stream. A setup message can arrive before the server finishes
validating the project.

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

### Proto File Location {#proto-file-location}

The proto definitions are at `bowrain/proto/v1/neokapi_service.proto`. Generate Go code with:

```bash
make -C bowrain proto
```

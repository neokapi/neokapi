---
id: push-and-pull
sidebar_position: 2
title: "Push, pull and the sync tree"
description: "Architecture decision: how a checkout and a server exchange a project. A push compares the checkout's scan with the server's tree, uploads content-addressed chunks and commits one manifest. The manifest contains content, declared context, decisions, terms and context operations. A pull reads translations and decisions back in pages and writes them through the pull gate."
keywords: [push, pull, sync tree, record hash, scope, manifest, chunk, ingest, freshness ref, compare-and-swap, pull gate, last known, release tag, server protocol, architecture decision, neokapi]
---

import { SwimlaneDiagram } from "@neokapi/docs-shared";

# Push, pull and the sync tree

## Summary {#summary}

A **push** sends the content a checkout read to the server. A **pull** copies
the server's data back to the checkout. Both use the server's **tree**, which
lists every item of a stream with its block keys and hashes. A push compares its
own scan with the tree and uploads only the blocks the server does not have.
It then commits one manifest, and the server applies the manifest as one
state. A pull reads the stream's translations and decisions in pages from a
cursor. It writes each translation through the **pull gate**, which skips any
translation that would break its file.

Every step is idempotent. A push retried after any failure sends nothing the
server already has. A pull retried from the same cursor writes the same files.
Within one command, kapi repeats a request by itself while the server is
[away for a moment](#short-absence).

For each block, the server records the source text that the file contained in the
last push: its **base**. A block that only the checkout changed lands. When both
sides changed the source text of a block, the server keeps its own text and
opens a conflict, which waits in the review queue. The rest of the push lands.

## Context {#context}

A checkout and a server store the same project in different forms. The
checkout has files, a `kapi.yaml` and a decision record in git. The server has
blocks for each stream and the identities it assigned to them. It also has
translations and decisions from its own loop and its reviewers. Several
checkouts push to one stream, for example laptops, CI runners pinned to older
releases, and fresh clones with no local state. Each checkout has only the
content it read.

The exchange therefore determines three things without relying on any one
checkout's local state: the content the server is missing, the content that
was removed, and the checkout changes the server accepts.

## Decision {#decision}

### Identity in the protocol {#identity-on-the-wire}

An **item** is a file, identified by its path in the project. The server
assigns each item an id and keeps the id when the file moves, so a renamed file
keeps its translations, its approvals and the record of who wrote each
translation. A **block** is identified by its durable key. Decisions
and translations are stored under this key ([Identity](../foundations/identity.md)).

Each block has a **record hash**. It combines the block's content hash, its
context hash, the revision of its source, whether the block is translatable, its
place in a table and [how the document shows it](../foundations/content-model.md#appearance)
(`venue.RecordHash`). The checkout
computes the source revision under the project's source language, the same way
the server does. As a result, a block whose only change is in its inline codes
or its colour counts as changed. A change of only the place or the look makes no
translation stale. The push sends the language it used for revisions. If the
server's project uses another source language, the server rejects the push,
because every decision in the push would appear stale there.

### The tree {#the-tree}

The server returns a stream's **tree**, optionally limited to a scope. Each
item in the tree has the server's item id and, in document order, its block
keys, content hashes, context hashes and record hashes. It also shows whether
the server has the document order of every block, and which blocks have the same
verdicts. Both distinguish [equal
texts](../context/block-state-and-decisions.md#a-decision-stays-with-its-text).
The tree also contains a root hash over the whole tree. The response has the
stream's present freshness ref beside it
([Freshness and the composite ref](../context/freshness.md)).

The request of a push lists the languages the project has translated files in.
For each of them, the tree then also shows which blocks have no translation on
the server, and whether the member may translate into that language
([Translations in files of their own](#translations-in-files)).

Besides that, a push uses the tree for two purposes:

- The keys and record hashes show which blocks the server already has. The push
  sends only the blocks that the tree does not list under their key with their
  record hash. A block that moved between files keeps its key, so it is not sent
  again.
- The keys and hashes are the **priors** that block identity resolves against.
  A cold checkout and a warm one therefore assign the same keys to the same
  blocks.

The push never uses the checkout's own sync cache for either purpose. A fresh
clone has no cache, and a push from another machine makes the cache wrong.

#### A tree the checkout has kept {#a-kept-tree}

Most pushes find the same tree as the push before. So a checkout keeps the last
trees it fetched, each with its **tag**. When it sends the same request again,
it adds the tag, and the server returns the tree only if it changed. The
contract has these parts:

- **The server compares, and the checkout does not.** The tag means something
  to the server alone. The checkout uses a kept tree only after the server has
  returned that it is unchanged, in this request.
- **Unchanged means equal.** The kept tree is then equal to the one the server
  would return. A write that commits while the server reads the tree is in the
  next tree, because the server reads the tree and its tag from one state of the
  database. A write that leaves the tree as it is can cost a full response, and
  never a missed one.
- **A tag is of one request.** It covers the project, stream, scope and
  languages, and the languages the member may not translate into. The server
  checks the member's permissions before it compares a tag.
- **An unknown tag is a changed tree.** The server returns the whole tree for a
  tag of another release, a damaged tag and a tag of another request.
- **The ref is always the present one.** A term or a collection that changes
  moves the ref and leaves the tree as it is, so a client cannot infer from the
  ref whether the tree changed, or the reverse.

A kept tree is derived state. A checkout without one, such as a fresh clone or a
CI runner, gets the whole tree. `kapi push --force` always fetches the whole
tree.

### The push {#the-push}

<SwimlaneDiagram
  actors={[
    { label: "checkout", sub: "kapi push", role: "io" },
    { label: "server", sub: "sync API", role: "translate" },
    { label: "object storage", sub: "chunks by hash", role: "tool" },
  ]}
  messages={[
    { from: 0, to: 1, label: "tree (scope)", detail: "keys · hashes · ref" },
    { from: 0, to: 0, label: "diff scan against tree" },
    { from: 0, to: 1, label: "init", detail: "hashes · epoch · source language" },
    { from: 1, to: 0, label: "upload id · parts · transport · ref" },
    { from: 0, to: 1, label: "upload grant (chunk hashes)" },
    { from: 0, to: 2, label: "PUT chunk", detail: "skipped when stored" },
    { from: 0, to: 1, label: "commit manifest" },
    { from: 1, to: 0, label: "202 · push id" },
    { from: 0, to: 1, label: "status (push id)" },
    { from: 1, to: 0, label: "applied · governance · parts" },
  ]}
  caption="One push: negotiate, upload the missing chunks, commit one manifest, wait until it is applied."
/>

**Init** negotiates the push. The checkout sends its item hashes, its context
hash, the collections `kapi.yaml` declares, the content-model epoch it reads
into, and the source language. The server returns:

- an upload id, which is also the id of the push;
- whether anything differs;
- the collections it stores that `kapi.yaml` no longer declares;
- the **parts** it accepts in addition to content;
- the **transport** for uploads;
- the stream's ref.

If nothing differs and the push has no other part, the push stops there and
reports the stream as unchanged.

**Upload** sends blocks in chunks. A chunk's name is the SHA-256 of its bytes.
The checkout requests a grant for a set of chunk hashes. The server lists the
hashes it already has. For direct transport, it also returns a presigned URL
for each remaining chunk. With proxy transport, the chunk goes through the API.
With either transport, the server verifies each chunk against its hash at
commit.

**Commit** sends one manifest. It lists the chunks, the metadata for each
item, and every part in the next section. The server returns 202 with a push
id and applies the manifest in one transaction. A commit of the same upload
that arrives again returns the same push id, and the server applies the push
once. A commit of the same upload with other content is rejected
(`upload_already_committed`, 409), and the earlier push stays as it is. The
checkout then polls the push's **status** until the push has been applied or has failed:

- **applied**: the server stored the push. The checkout records what it sent
  only at this point, so the next push compares against the server's actual
  state.
- **failed**: the command ends as an error, with the server's reason. The
  checkout records nothing as sent, so the next push sends the same content
  again.
- **queued** or **unknown**: the wait has a limit, for a server that is still
  applying the push at the end of it, and a shorter one for a server that cannot
  be reached. The command succeeds and reports that the push is not confirmed.

A checkout keeps a record of the push it sent, with its content, until the
server has confirmed that it was applied. An interrupted command leaves that
record too. `kapi status` requests its state from the server: a push that landed
since counts its content as sent, and any other is listed with its state and its
reason.

### A short absence of the server {#short-absence}

A server is away for a moment when it is replaced or restarted. `kapi push`,
`kapi pull` and `kapi up` wait for it and print one line. They repeat a request
that ended with 502, 503 or 504, or whose connection broke, with growing pauses
for about two minutes. The limit covers one absence, however many requests fall
into it. After that the command ends as it does for a server that cannot be
reached: a pull writes the [last known](#pull-levels) translations, and a push
fails.

A request is repeated only when a second one has the same effect as the first:

| Request | Why a second one changes nothing more |
| --- | --- |
| every read | it stores nothing |
| the init of a push | it compares and stores nothing |
| a chunk or an asset file | its name is the hash of its bytes |
| the commit of a push | one upload is one push |
| a batch of context objects | each operation has its own id |
| a mark on an applied settings change | the first mark stays |
| the start and the cancellation of a run | a stream has one open run at a time |

Every other write is sent again only when no connection was made, because the
server then has nothing of it. A 4xx is never repeated, and neither is a
request that ran into its time limit, because the server may still work on it.
A 503 that the server itself sends is repeated when it has a `Retry-After`
header, and not before the time in it.

Other commands, such as `kapi status`, send each request once and report at once
that the server is away.

### Push contents {#what-a-push-carries}

| Part | Contents | Specified in |
| --- | --- | --- |
| Content | The changed blocks, with runs, overlays and skeleton | This AD, [Concurrent edits](#concurrent-edits) |
| Scope and tree | The paths the push covers, and every item read within them with its block keys | [The scope](#the-scope) |
| Block property keys | The property keys this checkout's readers emit | [The scope](#the-scope) |
| Translations | What the project's translated files contain, for blocks the server has no translation of, and the translations somebody corrected in those files | [Translations in files of their own](#translations-in-files) |
| Declared context | The project manifest's collections, their coordinates and resolved governance, when the context hash differs | [Coordinates and governance](../context/coordinates-and-governance.md) |
| Decisions | The project's decision record | [Verdicts](#verdicts), [Block state and the decision record](../context/block-state-and-decisions.md) |
| Edition writes | The origin of each translation: its source basis and its writer | [The review model](../surfaces/context-centric-review.md#a-push-carries-decisions-the-venue-settles-them) |
| Terms | Ordinary concept edits, applied directly, and governed ones as one proposal for review | [Terms](../context/terms.md) |
| Context operations | The log segments the server lacks, including any governance write, which contains the project settings of `kapi.yaml` (converge policy, `translate_after`, target and frozen languages, term rules) and the commit `kapi.yaml` was read from | [Context operations](../context/context-operations.md#governance-writes), [the context store and graph](../context/context-store-and-graph.md#hosted-venue-governance) |
| Expected ref | The governance components the checkout last observed | [Guards](#guards) |

The server applies all parts in the push's transaction, or none of them. A
push that contains decisions, writes, terms or context operations commits even
when no block changed.

A push can contain a new concept twice: as a concept edit, and as the log
operation that recorded it. Both refer to the concept by the id the checkout
gave it, so the server stores one concept. The same applies to a relation.

- The id comes from a client. The server accepts a well-formed one and looks it
  up only among the terms of the project's own workspace.
- The server keeps one range of ids for its own copies of terms. A push with an
  id in that range is rejected, whether an edit, the proposal or a log operation
  contains it. So is one with a date outside the years 1 to 9998 in UTC.
- A log operation may build on an earlier one of the same push, as a relation
  between two new concepts does. It needs the rights both operations need, so it
  is recorded as a suggestion when the earlier one is. A relation to a concept that
  neither the workspace nor the push contains is rejected, and so is the removal of
  one.
- A create under an id the workspace has changes nothing when the two are
  equal. Otherwise it is an edit of that concept, under the rules of an edit: a
  governed change is rejected as an edit and is sent in the proposal.
- A create without an id takes the id of the concept in the same push's log
  operations that equals it in every field the create has. Concepts that share
  a spelling and differ in their definition stay separate.

The server reports that it kept the ids, and lists the edits it recorded as
suggestions. The checkout then counts the confirmed edits as sent. It sends a
proposed or suggested edit again until a pull brings the result, except a
proposed edit whose change-set was abandoned or rejected, which it
leaves out until the edit changes. When governed terms wait for review, the
report lists them and the change-set they wait in ([governed writes in a shared
log](../context/terms.md#governed-writes-in-a-shared-log)).

### Translations in files of their own {#translations-in-files}

Most formats keep each language in a file of its own: `nb/app.json` beside
`en/app.json`. A push reads the originals, and it also sends the translations
in such files.

- **Only what the server lacks.** The checkout sends a translation of a block
  that the tree lists as untranslated. The server stores it only where it still
  has none in that language when the push is applied. An empty translation
  counts as one, because somebody emptied it.
- **What somebody corrected in the file.** A wording that the server never had for
  the block is somebody's correction, and the push sends it
  ([Corrections](#corrections)). For any other difference, the server's wording
  stays: the file is only behind.
- **Before anything is drafted.** Translations land in the push's transaction,
  with the blocks they belong to. A run that starts at that moment drafts none of
  them, and a draft from a run already under way is rejected, because its block
  got a translation since the run read it.
- **Not approved.** A translation lands as translated, made from the original in
  the checkout. An approval on record in the checkout is sent with it and
  settled as every other ([Verdicts](#verdicts)). When the server keeps a
  corrected original, the translation is marked as made for the earlier one.
- **With the right to translate.** The pusher needs the permission an edit in the
  web app needs, for the language and for the block. The server leaves out what
  they may not write and reports the number for each language. The blocks land
  all the same.
- **Paired by key or by place.** The checkout pairs a translation with its
  original as `kapi status` does. It leaves out a file whose blocks can be
  paired only by a guess, such as a page with a paragraph more than its original,
  and reports the file. It also leaves out a translation equal to its original,
  because a catalog often contains the original as a placeholder.

The push reports the number of translations and corrections for each language, and
`kapi push --dry-run` reports what it would send. Reports, logs and events contain
counts and file names, never the words.

A format that stores both languages in one file, such as PO or XLIFF, sends its
translations with the blocks. A preview sends no translations, because it shows
the stream's own.

#### Corrections {#corrections}

A person can correct a translation in its file, where the server has the earlier
one. The checkout finds such a correction in two steps:

1. Its history shows which wordings a pull wrote and which ones a run made. The
   push sends none of these. A run that came to a wording the file had already did not
   make it.
2. For the rest, it sends the server a hash of each wording, and the server
   returns the ones that it never had for that block, on the stream or on those the
   stream took its content over from. These are the corrections. A file from an older branch
   contains wordings the server had, so it changes nothing.

A push reads a translated file for corrections when the file changed since the last
push that read it. `kapi push --force` reads all of them.

A correction is sent with the wordings that it replaced in the file, as far as
the checkout has them on record. In the push's transaction, the server compares
them with the translation it has:

| The server's translation | Outcome |
| --- | --- |
| has the words of the correction | Nothing changes |
| is one of the wordings the correction replaced | The correction takes its place, also when the translation was approved: the approval was for the earlier words |
| is neither, and a push or a run brought it | The correction takes its place |
| is neither, and somebody wrote, approved or emptied it on the server | It stays. The push reports the correction as not replaced, and the [`unsent` rule](#the-pull-gate) keeps it in the file |

A checkout without records, such as a clone in CI, sends no replaced wordings. Its
corrections take the place of drafts and of earlier pushes, and never of an approval
or of an edit on the server.

A correction lands as translated and as written by a person, or by an agent
where the checkout's record shows one. No run writes over it. When its original
changes, it is marked for review. When the original had changed before the push, the correction
is marked as made for the earlier one.

A push does not send a corrected plural or select, a correction in a file that can
be paired only by a guess, a wording that the server had for the block before, or a
correction in a file that contains the original too, such as a PO file or a string
catalog. A server that does not support the request gets no corrections.

### Scope {#the-scope}

A payload of changed blocks cannot show which content was removed. The
**scope** and the declared **tree** provide that information. The scope is the
set of paths the push is authoritative for. It is either the project manifest's globs
with their exclusions, or the paths given to `kapi push <path>`. The tree lists
every item the checkout read inside the scope, with the block keys each item
currently has.

Inside the scope, a push to main [retires](#retired-items) any item missing
from the tree, and removes blocks that an item no longer lists. The server
changes nothing outside the scope. A push without a scope removes nothing, so an
older producer only adds content. If `kapi.yaml` stops declaring a collection,
the server reports it back and does not delete it, because its content still
exists. A push of the whole project manifest also reports how many items no pattern of
`kapi.yaml` mentions, such as items made on the server or by a connector.

A pattern in the scope counts only when the push read at least one file under
it. A pattern with no files can mean that the files were deleted, or that this
checkout never generated them, so the server removes nothing the pattern
covers. This applies even when another pattern also covers the item. As a result,
deleting the last file under a pattern leaves its item on the server, where a
person can delete it.

The checkout narrows the scope further before it sends it. It excludes each
missing file that git still tracks, because a sparse checkout lacks files nobody
deleted, and each missing file in a submodule that is not checked out. A
deletion therefore counts once it is staged or committed. When git cannot list
its files, or the checkout could not read the server's tree, the push removes
nothing.

### Notes and marks on a sentence {#recorded-marks}

People leave notes on a sentence and mark names and terms in it, and the server
marks names and terms of its own. A checkout's files contain none of these, so a
push that lacks them deletes nothing. A push, and a connector that reads its
pages again, writes the new text and keeps:

- **Every note.** A note on words the new text no longer has moves to the whole
  sentence.
- **A name or a term a person marked,** as long as its words are still in the
  text. The mark stays on those words.
- **A name or a term the server marked,** while the text is unchanged. The
  server reads a changed text again.

A note or a mark is deleted only where it was made. The server's own record is
the only source of what a person wrote or marked. A push that contains a note, or
a mark with a person as its author, has that part dropped, because the server
can verify who sent the push and not who wrote the note.

### Retired items {#retired-items}

An item whose source file is gone is **retired**, not deleted. Reads of the
project leave it out: trees, counts, coverage, work queues, review, search, the
context graph and pulls. The server keeps its translations, its history and its
decisions.

- **Only main retires.** The server enforces this. A push to another stream
  leaves that stream's copy as it is. A preview records which files its pull
  request removes.
- **A returning path restores the item.** The push that declares the path again
  brings the item back with its translations and approvals, under the block keys
  the file arrives with. A paragraph whose words changed keeps its earlier
  translation, marked stale. A translation in the push itself takes
  precedence over the retired one, and so does one the item already has on main.
- **Review permission covers retired approvals.** A push that would lower or
  withdraw an approval needs review permission, whether the translation is on
  main, is returning with its file, or has only its decision left in the ledger.
  A rejection of an approved translation is such a withdrawal, whatever source
  revision it has. The server reads each decision's edition in its canonical
  spelling, so `FR` and `fr` are one edition, and fails a push with a decision
  that has no edition. A decision without a revision is evaluated, and recorded,
  for the translation the push lands, a unit's first translation included. A
  decision the server has already, sent again without a revision, keeps the
  translation it was recorded for, or none where the server has none. It does
  not apply to a newer one.
- **Retiring and restoring are part of the push's transaction.** If any part of
  the push fails, no item changes.
- **The push reports both.** Its status lists the retired and the returned
  items, and the server records one event that lists the retired ones.
- **Deleting an item or a project on purpose** deletes its retired content too.

A renamed file is not retired. Its item moves to the new path.

Block properties follow the same rule. The push declares the property keys its
readers emit, and the server removes only properties with those keys. A CI
runner on an older release therefore cannot delete a property its readers do
not emit.

### Guards {#guards}

The push is rejected in the following cases. Where possible, the rejection
happens before any upload. A rejection at init has a stable code in its
`code` field, beside the sentence in `error`. The codes are declared in
`host/venue/client` (`Push*Code`), and a client branches on the code rather
than on the sentence.

- **The content model is older** (`content_model_newer`, 409). A stream
  records the highest content-model epoch of the content it stores and rejects
  a producer with a lower epoch. An older kapi therefore cannot flatten content
  a newer one wrote. The first push to a new stream is compared with main,
  which the stream starts from. `kapi push --force` sends an explicit downgrade.
- **The source language differs** from the project's
  (`source_language_mismatch`, 409).
- **The stream does not take this kind of push** (`preview_target`,
  `overlay_needs_preview`, `preview_content_only`). See
  [Streams and previews](streams-and-previews.md#preview-streams).
- **Governance changed.** The manifest lists the governance components it was
  computed against. These come from the ref the checkout last observed, never
  from one fetched during the push. The server compares only the components
  the push writes. On a mismatch it returns 409 `governance_moved` with the
  name of the changed component. The checkout pulls and pushes again ([Freshness and the composite ref](../context/freshness.md#compare-and-swap-per-component)).
- **A part is unsupported.** If the server did not list a part at init, the
  checkout itself rejects a push that contains it.

### Other writes during a push {#writes-during-a-push}

A push locks its stream from its first write until it ends. A review decision,
a saved translation or an upload made in that time waits for it. A request
waits a few seconds and is then rejected with `503`, a `Retry-After` header and
the code `busy` or `push_in_progress`. The rejected operation stores nothing,
and the same request can be sent again. A waiting request uses no database
connection, so the server still responds to requests that write nothing to the
stream. The server's own jobs wait until the push ends, because nobody is there
to send their work again.

The status a review decision sets and the record of the decision are stored
together or not at all.

### Concurrent edits {#concurrent-edits}

The source text of a block can change in two places between two syncs. A
reviewer corrects it on the server, and meanwhile the file still contains the old
text, or somebody edited it there too. A push must neither replace the
server's change nor drop the file's.

**The base.** For each block of a stream, the server records the version its
file contained in the last push that read the file. That version is the base. Two
rules follow from it:

- A base is the version in the *file*, never the version on the server. A
  pull that does not write the server's text into the file leaves the base where
  it was. Otherwise a file that is only behind would read as a file somebody
  edited, and the next push would undo the correction.
- The base is the server's to keep. A push from a fresh clone or a build runner
  is evaluated like one from the checkout that pushed last, because both read
  the same files. A push contains no base, so a kapi of any version gets the
  same result.

**What the server does.** Inside the push's transaction, under the stream's
lock, the server compares three versions of the source text with its inline
codes: the one in the file now, the one it stores, and the base.

| The file contains | The server stores | Outcome |
| --- | --- | --- |
| the stored text | any text | Nothing changes. The two sides agree, and the text becomes the base. |
| any text | the base | Only the file changed, or nobody did. The file's text lands and becomes the base. |
| the base | another text | Only the server changed. The stored text stays, and the push reports the block as kept. |
| another text | another text | Both changed. The stored text stays, and the server opens a **conflict** that contains the file's text. |
| no such block | the base | The block is removed. |
| no such block | another text | The block stays, and the server opens a conflict: a person decides whether to remove it. |

The rest of the push lands in every case: a conflict keeps one text from landing and
does not fail the push. The block's name, type, declared properties and place
follow the file. The [verdict rules](#verdicts) apply to the block's
translations.

`kapi push --force` sends every block again, and the same table applies.

**The translations of a block whose stored text stays.** The file's translations
were made and approved beside the file's text. None of them counts as made or
approved for the stored one:

- A translation on the server stays, with its approval, if it was made or
  approved for the stored text.
- Any other pushed translation lands as made for the file's text, unapproved.
- A decision without a source text is recorded for the file's text. It
  never replaces a verdict given for the stored one.

**A block without a base.** A block stored before the server kept bases has
none. The server then reads the block's history. If the last change of its
source was an edit on the server, the stored text stays, and a file that contains
another text opens a conflict, because the server has no record of whether the
file changed too. If the last change was a push, the stored text counts as the
base. The history of edits must therefore outlive the first push after that.

**A conflict.** A block has at most one open conflict. It contains both
texts, who pushed the file's, and when. A person who may edit the source text
answers it by keeping the server's text, taking the file's, or writing a third.
For a block the file no longer has, the answer keeps the block or removes it,
and its translations go with it. An answer moves the base to the text in the
file, so a push that repeats that text opens no new conflict.

Every answer is subject to the rules of an edit of that block's source, the one
that keeps the server's text too, because it discards the text of the file. A
restricted or published block keeps its own rules. A member sees the conflicts
they can answer, and no others. An answer that changes the block is an edit with
its author. Two rules differ, because an answer settles what a push brought:

- It is taken in a collection whose source is edited in the repository, where
  the server rejects any other edit of it.
- The file's text lands with its findings, as the push would have landed it. A
  text the person writes is subject to the checks.

The edit and the answer are one transaction. An answer applies to the texts
the person read: if either changed, it is rejected and nothing is written. The
server's text reaches the file with a pull, and the file keeps its own until
then.

An open conflict changes without an answer in two ways:

- A later push that contains another text updates it.
- A push whose file contains the server's text, or the base again, ends it.

Conflicts wait in the project's review queue
([the review model](../surfaces/context-centric-review.md)).

**Bringing the correction to the file.** A pull compares the file with the base.
If the file still contains the base, nobody edited it, and the pull may write the
server's text into it through
[the change contract](../engine/the-change-contract.md). If it contains another
text, the file has an edit of its own. The pull leaves the file alone, and the
next push opens the conflict.

**Streams.** Each stream keeps its own bases. A new stream copies its parent's,
because its files start as the parent's. A merge of streams moves content and
leaves the parent's bases alone, because the parent's files did not change. A
[preview stream](streams-and-previews.md#preview-streams) that still stores its
parent's text takes the change request's text without a conflict. The
correction on the parent meets the change when the change itself is pushed
there. Two branches of a repository that push to one stream in turn share its
bases, so each push reads the other branch's text as an edit of the file. The
last push wins, as with any two pushes, and a correction made on the server
stays through both.

### Verdicts {#verdicts}

The server is authoritative for the changes it accepts
([Block state and the decision record](../context/block-state-and-decisions.md#a-venue-is-authoritative-for-what-it-accepts)).
The server checks each approval and each lowered rung in a push with the same
gate its own review surfaces use. The gate requires review permission for the
language and applies the workspace's separation-of-duties policy, under which
the writer of a translation's wording cannot approve it. Everyone credited with
writing that wording in another file of the project counts as its writer too,
and an approval by one of them is rejected with `RefusedMovedOwnWork`
([the review model](../surfaces/context-centric-review.md#the-decision-set-is-the-same-on-every-client)).
A translation an agent, a model or a tool wrote for a member is work the
member directed. The gate applies the rule for credited writers before it counts
direction. The director's approval settles directed work when the policy is off
or they are the workspace's only reviewer. Otherwise the approval is rejected
with `Refusal.SelfReview` set, recorded as their self-review, and another
member's approval settles the translation. The gate rejects approvals from an
API token. If a verdict fails the gate, the server discards the verdict and
still stores the content, at translated.

A new rejection takes the review permission too, because it ends the wait for a
reviewer. Without it, the push is accepted, the text is stored at draft, and the
translation waits for a reviewer. The server reports the rejection with
`RefusedRejection`, or with `RefusedTokenApproval` when it was pushed with a token.
Taking back a rejection takes the same permission: without it, the server keeps
its rejection of the wording and sends it back (`RefusedRejectionWithdrawal`).

Parking a unit and assigning it are a reviewer's to change. Every record in a
push keeps the parking and the assignee the server has for its unit,
or none where it has no record, unless the pusher may review the record's
language. This applies to a basis, a rejection and a verdict alike, and to every
record a token pushes.

The server evaluates a push inside its transaction, while the stream is locked.
It first moves the files the push renames and restores the retired content the
push brings back. It then reads what it has under the paths and keys in the
push, and evaluates every block and decision against that. A decision record for
a path that a moved file left, and that the push no longer declares, is filed
under the file's new path. A moved file is evaluated with the approvals it moved
with, a returning paragraph with the approval it returned with, and a decision
on a removed paragraph or file with the decision the server still has on record.
Review permissions and the workspace policy are looked up before the
transaction, for every language in the push. A language that was not looked up
is rejected. If the server cannot read what it has, the push fails.

A verdict on an edition of a block that neither the server nor the push has,
as content or as a recorded write, and that the decision record contains nothing
for, is rejected with `RefusedUnheldEdition` and not recorded, or with
`RefusedTokenApproval` when it was pushed with a token. A record with no review state
and no rung above translated asserts nothing and is stored as sent. A checkout
keeps its own record of a verdict rejected this way and sends it again with the
translation.

The server records when each verdict was given, by its own clock
(`UnitDecision.VerdictAt`), and sends that time with each record a pull
returns. A pushed record contains the verdict time the checkout last read. The
server accepts a changed verdict only while that time is still the record's.
Otherwise it keeps its own verdict, rejects the pushed one with
`RefusedNewerVerdict`, and returns its own record with that response. A record
without a time is rejected only where it removes a rejection the server has from
the same wording. A block that states a rung without a record is rejected only
where it approves the wording the server has a rejection of.

A decision is made once. A checkout that has no record of the document a
decision was made in, such as a fresh clone, can file it under another text with
the same words and translation, where equal texts were added or removed. The
server finds the units that have the decision by the time it was made. It takes
an approval on no more blocks than had it, and no such copy in place of another
verdict. It rejects the rest with `RefusedRepeatedVerdict` and lists each unit,
with the verdict it has there. The text itself lands. The checkout then leaves
its copy out or takes the server's verdict. A rejection that arrives on one more
text without a verdict is taken, because it only withholds that text. A pull
settles a copy in the same way: a decision that the server has on another text
of the document, or on one that is gone, is left out of the checkout. Neither
revokes the decision for a checkout that has it on its own text.

Where two records of one unit meet, when decisions are copied onto main or where
a moved file lands on a path that kept decisions, the later verdict applies; of
two given at the same time, the one that does not approve.

The push response includes:

- rejections counted by language, kind and reason;
- the rejected units, up to a limit, with a flag when the list is truncated;
- approvals the server recorded as proposals for a reviewer;
- rejections that also withhold another text with the same words, counted by
  document and variant;
- the verdict time the server gave each record it wrote, up to a limit, with a
  flag when the list is truncated.

Each reason is a stable string the checkout compares against. For each rejected
verdict, the checkout resets its own record to the basis the server kept, or
to the record that the server returned with the rejected verdict, so the next
push does not send it again.

The checkout keeps the verdict time of each record by the server's own item and
unit keys. A pull replaces it, and so do the times a push response lists and the
record returned with a rejected verdict. When the server did not confirm a push,
or truncated its list of times, the checkout drops the time of every record that
push contained until the next pull, so its next change falls under the no-time
rule and is not rejected as stale. A push sends one record per unit
and language: when the project has a pulled record and a local one for the
same unit, it sends the one with the later record time.

The full rules are in
[The review model](../surfaces/context-centric-review.md#a-push-carries-decisions-the-venue-settles-them).

### The pull {#the-pull}

A live pull follows two positions. A reviewer can approve a translation
without changing its text. The checkout must therefore request new
decisions even when no block has changed.

- The **content cursor** pages through changed blocks. A page contains their
  current translations as full runs for the requested languages: those set for
  the pull, or else the project manifest's target and frozen languages. If an
  item no longer exists in the checkout, the pull skips that translation
  and moves on. A rename or deletion cannot block the stream.
- The **ledger position** selects the decisions written since the previous read.
  The checkout passes the position the server returned to the next
  request. The position is opaque. A read may repeat records so a write
  that commits late still reaches the checkout. The latest record wins
  for each item, unit and variant. Removing a row from the server's ledger
  sends no deletion.

A position of zero returns the whole ledger. A position beyond the
server's history does too, as after a restore. Without support for ledger
positions, the two sides can exchange the whole ledger on each page.
The context log is read outside the pull, through the context object
routes, and follows the same rules with a position of its own. A server
without one lists every object name on each read.
[Checkout state](../../implementation/context/checkout-state.md#resuming-a-live-pull)
shows how the checkout saves progress and recovers a missed page.

Every live page includes the available collections and their owners.
A collection declared in `kapi.yaml` belongs to that file. The pull
reports a difference in governance and leaves the project manifest's choice intact
([the project model](../context/project-model.md)). The last live page
also contains the stream's ref when available. The ref identifies the
governance the server published, independently of how much the checkout
consumed. See [the wire format](../../implementation/server/server-wire.md#pull).

A pull also applies changes to `kapi.yaml` a reviewer approved on the server. Each
change sets one `kapi.yaml` field through the same setter as a local fix. If
`kapi.yaml` already has a different value, the pull reports a conflict. The pull
then marks the change as applied on the server. Marking a change twice is
harmless.

The pull reports each translation it skipped because its item's source file
is not in the checkout, with the item's collection and one of two reasons. No
file matches the collection's pattern, as when a build generates the files
and this checkout did not. Or other files under the pattern are present and
this one is gone. The text output groups them into one line per collection
and reason.

A pull **limited to some collections** writes only the files of those
collections, and an unknown name fails it. It reads the same pages
and records decisions and context as a full pull does. It moves neither
position and keeps no translations for a later pull, so a later full pull
still writes the other collections' changes.

A pull **at a release tag** reads the translations stored with the tag, from
the tag's start. It does not read or change the checkout's position in the
stream. The server repeats the tag in each page, and the pull rejects a page
without it.

### Pull gate {#the-pull-gate}

A pull writes into files that a build ships, and no person reviews them
first. Before it writes a translation, the pull checks it against the source
this checkout reads:

| Rule | Skips a translation when |
| --- | --- |
| `source` | the server's source is not the checkout's source |
| `stale` | the server has the checkout's source, and its record shows that the translation was made from an earlier one |
| `rejected` | the latest decision on this wording is a rejection, or a rejection without the wording it was made on |
| `approved` | the file contains another wording, approved for the source as it is now, and a machine made the server's |
| `unsent` | the file contains another wording that the server never had |
| `codes` | it drops or changes an inline code, or the plural or select used by its source |
| `placeholders` | it drops an interpolation placeholder |
| `markup` | its text adds or drops a tag, link or template action that is not in the source |
| `message` | its source is an ICU message and it no longer parses as one |

The pull takes only the translated text and the position of each code from
the server. Every code it writes comes from the source. The pull reports a
skipped translation with its rule and does not fail. That language lags for
that string. The block keeps the file's existing text. In a file no earlier
pull wrote, that text is the source. A pull does not report a translation that
the `stale` rule skips when the file has the same words already.

The `stale` and `rejected` rules read the server's record of the translation:
the source it was made from, and the latest decision on it. A decision counts
only for the wording it was made on, so one on an earlier wording does not apply
to a translation written since. The server shows a translation as stale or
rejected by the same functions (`venue.TranslationStale`,
`venue.RejectsWording`), so a pull never skips by them a translation the server
shows as current. A rejection without a wording is the exception: the pull skips
the translation until the server returns the rejected wording, which it does
when a new translation replaces it. An approval for the source as it is now ends
both. A translation with no record is written. A pull of a release tag or a
bundle reads only what the release contains, so every build of it gets the
same translations. The pull tries a skipped translation again each time, and
writes the new one when the server has it.

The `approved` rule reads the checkout's record, after the server's decisions
are merged into it. The server can have a draft of its own beside the approval, for
example from a run that started before the push. The latest decision counts: when somebody approves the draft later, the pull writes it. An
approval for an earlier source ends the rule. What a person wrote on the server,
or an agent working for one, is newer work on the text, and the pull writes it.
It also writes a translation whose record does not show who made it. The rule
does not apply to a pull of a release or a bundle, nor to a target in another
format than its source, because nobody can approve a translation there.

The `unsent` rule protects a wording that only the file has, such as a correction
somebody made in the repository. The checkout is checked first: its history
shows which wordings a pull wrote and which ones a run made, and the pull writes
over both. For the rest it sends a request to the server, which has a record of
every translation the project has had. The request contains each text's key and
a hash of the wording, and never the wording itself. The next push sends the wording
as a [correction](#corrections). When the server keeps its own, the file keeps the
wording until somebody enters it on the server or removes it from the file. With a
server that does not support the request, the pull runs without this rule. When
the request fails, the pull writes nothing to the file and does not move its
position.

The rule ignores a difference in spaces, in line breaks or in the inline codes
alone, and it does not cover a plural or a select. A wording that the
server once had for another text of the project counts as one it had, because a
text can move. For the other texts, the server may use what it read a few
minutes ago. The file then keeps a wording that moved until a later pull. An
offline pull keeps the wordings that the last pull kept. The rule applies where
the `approved` rule does, and also over what a person wrote on
the server.

### Translations a file lacks {#translations-a-file-lacks}

The server sends a translation once, to the first pull after it changed. A file
can lack it later: the language file was put back as a commit has it, or the
source text reached the checkout after its translation did. So a pull compares
each file with the translations that earlier pulls recorded in the
[last known](#pull-levels) file, and writes the ones the file lacks. It reports
how many it filled in, and its JSON output lists each one with its file and
language.

A file lacks a translation when it has no text there or contains the source's
words, unless the translation has the same words. Any other wording in the file
stays. The recorded translation is written only where its source is the
checkout's source, and through the pull gate. The current state of the server
takes precedence over the record:

- A text that this pull was sent takes the translation that came with it, or
  none.
- When a pull is sent a text that no longer has a translation in a language the
  pull requested, the record drops that translation.

A pull limited to one language fills in that language alone. An offline pull, a
pull of a release tag and a pull of a bundle write what they read.

### Targets in another format {#targets-in-another-format}

A target in another format than its source, such as `nb.yaml` for `en.json`, is
written whole by its writer, while the server sends only what changed. The pull
takes every other translation from the [last known](#pull-levels) file, through
the same gate. Without that file, it reads the stream from the start.

A text the pull has no translation to write for keeps what the target contains. The
pull finds it by its name, in a format that keeps the names of the source. A
format that cannot be read back, such as a compiled catalog, is written from the
last known translations alone.

The pull leaves a target as it is in two cases: the target does not read in its
format, or its texts cannot be read back and the pull skips one of them, so the
target may contain that text's earlier translation. It reports the translations
that wait for the target and tries them again on the next pull.

A pull of a release tag or a bundle writes the target from the release alone.

### Pull levels {#pull-levels}

Every pull reports the level of the translations it wrote:

| Level | Meaning |
| --- | --- |
| `live` | the server's translations, read on this pull |
| `pinned` | a release tag's translations |
| `bundle` | a published bundle's translations ([Content delivery](content-delivery.md)) |
| `last-known` | the server could not be reached; the translations of the last pull that reached it |
| `source` | nothing could be reached and nothing was recorded; every file stays as it was |

Each pull that reaches the server records the translations it received in a
**last known** file. Each such file belongs to one server, project, stream and
tag. A pull that cannot reach the server writes from that file through the same
gate and changes nothing else. A build never fails because a language lags or
the server is down. Only `--fail-on-unwritten` turns the `source` level into an
error.

### Shared context {#shared-context}

A `kapi.yaml` may keep its context on the server it connects to
([the context store and graph](../context/context-store-and-graph.md#sharing-through-a-backend-and-a-remote)).
The server then stores the context layout's objects for the project. It lists
a directory, reads objects (one at a time, or many in one framed response), and
creates objects in batches, with one transaction per batch. It never replaces
an object. It rejects a write of an existing name with different bytes. It also
rejects:

- operations bound to another project key;
- operations bound to a key derived from one checkout;
- governing operations outside the pusher's permissions.

When a batch leaves governed terms waiting for review, the server returns the
change-set they wait in and the terms, and `kapi context sync` reports them as a
push does. Otherwise the server returns no content.

A push includes the objects the server is missing as one of its parts, so the
server stores context and content together.

`kapi pull`, `kapi push` and `kapi up` exchange the context without being
asked:

| Command | Reads the context | Sends the context |
| --- | --- | --- |
| `kapi pull` | first, before the translations | no |
| `kapi push` | first, before it selects what to send | as one part of the push |
| `kapi up` | first, and again with the results | as one part of the opening push, then what the run recorded at the end |

A dry run of a push reads the context and sends none. A preview, a dry run of a
pull, a pull at a release tag and a pull of a bundle exchange none. Neither does
a project outside a workspace, or a server without the routes. The report
contains that reason as `skipped`.

The contracts are:

- **A failed read never fails a pull.** The pull reports why under `not_read`
  and continues with the context this machine read last.
- **A push sends nothing when it could not read.** The terms it sends are the
  difference between the local terms and what the server has. Without the
  read, a change another member made would be sent as this member's edit.
- **A dry run of a push continues when it could not read.** It sends nothing. The
  report contains the reason under `not_read`, and uses the context this machine
  read last.
- **A term another member changed is never sent back.** The comparison treats
  operations read from the server as part of the server's state
  (`projector.TermsArrived`).
- **Nothing is sent while a choice is open.** When two members changed one field
  of a term or a voice, a push ends with the code `both_changed`, both versions
  and the command that keeps each. A pull reports the same under `conflicts` and
  succeeds ([Terms](../context/terms.md#changed-in-two-places)).
- **A term edit lists its changes.** The server makes those changes in the
  concept as it is at that time. It rejects an edit without them if the edit
  differs from the concept, because nobody can tell what its author changed.
- **The closing send of `kapi up` does not change its exit code.** A failure
  is reported as `send_error`, apart from `sent`, because zero sent also means
  that there was nothing to send. The operations stay in the local log, and
  the next push sends them.
- **A decision left to a reviewer is reported.** The server records a decision
  on a rule as a suggestion while [somebody else's change to the rule
  waits](../context/terms.md#governed-writes-in-a-shared-log).
  The report lists the rule under `left_to_review`, and the push succeeds.
- **What the owner decided alone is reported.** Where nobody else may approve a
  change, the
  [owner's push puts it in force](../context/terms.md#an-owner-who-decides-alone).
  The report lists the terms and rules under `in_effect`.
- **A term outside the pusher's region is reported.** The server records a
  change as a suggestion when it [reaches a point the pusher does not
  manage](../context/context-operations.md#effect-reach). The report lists the
  terms at those points under `outside_region`, only from what the push sent, so
  the person can send the others in a change of their own. An edit that
  became a suggestion is never counted as applied.
- **A pull reports what waits for approval.** A rule applies in the checkout
  that wrote it until a pull reads that the server keeps it for approval. From
  then on a new rule is a suggestion there, a changed rule applies as it was
  before, and a removed rule applies again. The pull that reads this lists each
  change under `waiting`, with what applies until somebody approves it. It
  leaves out a change that is decided by then, for example a word that a
  reviewer dropped. A machine that never had the change in force lists nothing.
- **A rejected context part is reported.** The server returns a code. The
  message then states the number of operations and that nothing was stored,
  content included (`transfer.ContextRefusedError`).
- **Rules files follow the context.** A pull that read the context rewrites
  kapi's own rules files when the rules changed, and reports each file it wrote.
  With no change it writes nothing.

`connector.ContextExchange` is the report, with the same fields on every
surface. A plugin that exchanges context declares the manifest feature
`context.exchange`. kapi prints a notice when the installed plugin does not.

## Consequences {#consequences}

- Several checkouts, such as a fresh clone, a laptop and a pinned CI runner,
  can push the same project without deleting each other's work. The server
  treats a missing item as removed only inside a declared scope, and a missing
  property only for declared keys.
- A file deleted by mistake, or on a branch merged too early, costs no
  translation. Restoring the file and pushing brings the translations back.
- A retried push sends at most the chunks that never arrived. If the server did
  not confirm a push, the next push sends the content again.
- A push takes as long as the server needs to apply it. A build that pushes
  fails when the server rejects its push, and not at a later run.
- A server that is replaced while a build pushes or pulls delays the build and
  does not fail it. During a longer outage, a build uses the last known
  translations and does not fail.
- An edit made on the server and one made in a checkout are both kept, unless both
  change the source text of the same block. A person decides only the texts that
  the two sides changed differently.
- A server must hash, scope and grade exactly as `core/venue` does, and must
  store a block without loss, on both wires. The shared fixture in
  `core/venue/venuetest` contains every field, run kind and overlay kind a
  block can have, and every field of each run, such as the mark on text kept
  as written. A server's own round-trip test can use it ([Note: Content-model parity](../../implementation/foundations/content-parity.md)).

## Related {#related}

- [Server protocol](server-protocol.md)
- [Streams and previews](streams-and-previews.md)
- [Block state and the decision record](../context/block-state-and-decisions.md)
- [Freshness and the composite ref](../context/freshness.md)
- [The change contract](../engine/the-change-contract.md): how a
  checkout changes content locally before it pushes.
- [The review model](../surfaces/context-centric-review.md)
- [Note: Decision ledger](../../implementation/context/decision-ledger.md#a-venue-answers-a-pushed-record)

## Implementation notes {#implementation-notes}

- [The server protocol wire](../../implementation/server/server-wire.md#push): the tree, ref, push and pull routes and their bodies, context objects and assets.

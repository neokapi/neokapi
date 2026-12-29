---
id: the-change-contract
sidebar_position: 9
title: "The change contract"
description: "Every change to content, to a review decision or to a context asset is an operation in one change set, kapi.change/v1. One service in core/change applies it, through the home that stores the document's text."
keywords: [neokapi, architecture decision, core/change, change set, kapi.change/v1, if_match, edition revision, change service, file home, commit check]
---

# The change contract

## Summary {#summary}

There is one way to change content. A caller describes the change as a
**change set** (`kapi.change/v1`). A change set is an envelope of ordered
operations. Each operation addresses one edition of one block of one document,
and each states the revision of that edition that its sender read. One service
in the framework, `core/change`, applies the change set. The service reads
each document through the **home** that stores its text. It applies the
operations in memory with `change.ApplyBlock`, checks what changed, and
commits every document or none.

A file in a working tree is one kind of home. The file home commits by
renaming a staged file onto the document under an advisory lock. If the file
moved since the home read it, the home applies the change again. A flow
commits each document it writes through the same home and records it as the
flow's edit.

The service is below every surface. It imports `core/model`, `core/format`
and `core/safeio`, and nothing from the host, the CLI or a surface. So the
CLI, the agent tools, Kapi Desktop and an application that embeds the engine
all build the same service. They differ only in the home and the hooks they
give it.

## Context {#context}

Any change to content, wherever it comes from, raises the same questions:

- Which block does it address?
- Does that block still contain what the sender read?
- Does the result keep the inline codes and structure the format needs?
- What does the change do to the edition's status?
- Does governance allow it?

When a document changes in two places at once, the result must contain both
changes, or the service must reject one clearly. One change must never
silently replace the other.

The engine reads documents into blocks whose editions contain runs
([the content model](../foundations/content-model.md)). Format writers write
them back by replaying a skeleton ([the format system](format-system.md)).
Tools in flows change blocks through their views
([the tool system](tool-system.md)). The change contract treats both cases the
same way. A tool's write and a person's edit are the same operations, applied
by the same function, under the same rules.

## Decision {#decision}

### Change sets {#the-change-set}

A change set has an envelope and operations.

| Field | Meaning |
| --- | --- |
| `schema` | `kapi.change/v1` |
| `mode` | `apply` (the default) or `preview`. A preview computes and checks everything, writes nothing, and returns a diff per document |
| `gate` | `enforce` (the default) or `report`. Sets what happens when the change introduces a failing governance finding |
| `require_basis` | reject a write to a derived edition, or a decision, when its authoritative edition moved since the sender read it |
| `note`, `evidence` | the text a person reads in history, and where the wording behind the change was found: a file's `path`, the `block` key a read reports, a `quote` or a `url` |
| `ops` | the operations, applied in order. A change set with no operations changes nothing |

The content operations are `set_content`, `replace_text`, `set_attribute`,
`mark`, `remove_edition`, `annotate`, `unannotate`, `insert_block`,
`delete_block` and `native`. `decide` records a review decision. `term`,
`memory` and `recipe` change the project's terms store, content memory and
`kapi.yaml`.

The envelope has no actor field. The transport that delivers a change set
identifies the sender. A `set_content` or `replace_text` can state how a tool
produced its content (`origin`: the tool, and the kind and engine it used). A
run printed with `--print-ops` states each translation it wrote in this way.
The service does not record a stated origin. An edit gets the origin of its
sender: a person's edit or an agent's edit records that person or agent. A
tool in a flow records how it produced a translation with the in-process
provenance operation.

`change.Decode` reads a change set strictly. It rejects an unknown field or
operation and returns the JSON pointer of the error. `changeschema.Schema` is
the JSON Schema generated from the same Go types. TypeScript clients use
`@neokapi/contract-types`. Its change set and operation types are generated
from that schema. Its result, read and description types are generated from
the structs the service marshals. A drift gate regenerates them on every
change. The note
[the change applier](../../implementation/engine/change-applier.md) covers the
types, the decoder, the schema and the TypeScript types.

`kapi.change/v1` is frozen for release 1.3.0 and can only be extended. A
frozen file beside each golden stores the contract as it was published:

- the change set's schema
- the result's schema (`kapi.change-result/v1`, `changeschema.ResultSchema`)
- the read's schema (`changeschema.ReadSchema`)
- the MCP tool surface. Its tool names can only grow, and its input schemas
  follow the request rule below.

A test compares each frozen schema with the one the Go types generate. It
fails on a change that breaks the side that depends on it:

- For a request: a property, `$defs` entry or operation removed or renamed; a
  type, `const`, `$ref`, pattern, format or bound changed; a property newly
  required; an enum value removed; or `additionalProperties` changed.
- For a result or a read: the same list, except that a property dropped from
  `required` counts instead of a newly required one.

An optional property, an operation, an enum value, a `$defs` entry and any
description extend a schema. A breaking change needs `kapi.change/v2` and a
new frozen file. Decoding stays strict. An older binary therefore rejects a
field that a newer sender adds, as `invalid`, and the rule accepts this. The
sender receives an error for the unknown field, and the service never
silently ignores the field.

### Addressing and revisions {#addressing-and-revisions}

An operation addresses `{doc, block, edition}`:

- `doc` is a project-relative path, `container!entry` for an archive member,
  or another home's document key.
- `block` is the key a read reports. This is the durable key where
  reconciliation assigned one. Otherwise it is the name the format gives the
  block, and otherwise the reader's id (`change.BlockKey`).
- `edition` is an edition key such as `fr` or `en;channel=short`. An empty
  value means the document's own edition.

In many formats, the key of a block comes from its place. A text added above it
then gives it another key, and an operation made from an earlier read refers to
another text. The service rejects it as `stale`. If another block now has the
revision in `if_match`, the error message includes the key of that block. The
result then includes no current content, because a resend over it would replace
another text.

In text, a reference is `doc#block@edition`, with `%`, `#` and `@`
percent-encoded inside a document name or a block key. `change.Ref.String`
writes this form and `change.ParseRef` reads it. A surface that needs the exact
words inside a block uses
[an address](../surfaces/passages.md#the-address), which adds them to the
reference.

An operation that changes existing content includes `if_match`, the revision
of the edition its sender read. `model.EditionRevision` hashes the edition key
and its runs, including codes and their attributes, and nothing else. So the
same token is valid in every home. `absent` creates an edition. `*` writes
over whatever is there. This is a blind write, and only a person may send it.
The service checks every `if_match` against the content as it was when the
change set began. A sender therefore never computes an intermediate revision.
When several operations target one block, each sends the revision its sender
read.

A `set_content` on a derived edition records its basis on the edition itself,
as its derivation (`Edition.Derived`). The derivation is the authoritative
edition plus a revision: the one the operation gives as `basis`, or else the
revision the earlier operations left. An edit with no basis keeps the
edition's existing derivation. A read takes a derived edition's basis from
that derivation, where the edition has one, and from the host otherwise. The
same applies to whether the authoritative edition has moved since. A KBF
bundle includes each edition's derivation, so a bundle read back has the
basis it was written with.

A `decide` can also give a `basis`: the revision of the authoritative edition
its sender read beside the edition being decided. Under `require_basis`, the
service rejects a decision as `stale` on `basis` when the authoritative
edition has moved from that basis. The result then includes that edition as
it is now. An app sends the basis and `require_basis` with every decision
made beside an original, so a person's decision covers only what the app showed
them. A screen that shows no original sends no basis. Readers use different keys
for a document's own edition, and the service accepts the revision of the same
content under any of them. When a correction and its approval are in one change
set, both send the same two revisions, read before the change set began. The
decision binds to the content that the change set writes.

A derived edition that was made for an earlier authoritative edition can still be
right, for example after a corrected typing error. Only a person who reads both can
tell. An approval of such an edition therefore needs the revision of the current
authoritative edition as its basis, with or without `require_basis`. Without that
basis, the service rejects it as `stale` with the subcode `earlier_original`, and
the result includes the authoritative edition as it is now. When the project has a
newer edition that the document does not have yet, the service rejects the approval
with the subcode `newer_edition`, whatever its basis: that edition is written first
and then reviewed. A correction and its approval in one change set need no more,
because the correction is made for the current edition. The host reports both states
through `EditionStates`. A host without that hook gets no such check.

A failed read never approves. An edition counts as made for an earlier authoritative
edition when the host cannot read its records, and the message includes the reason.
When the host cannot read whether a newer edition is stored, the service rejects the
approval as `unreachable`. An edition without any record is accepted.

Positions also refer to that content. An edit's `start` and `end`, a run
`range`, and the run index a `path` walks through all refer to the edition at
the revision the sender read. The applier moves each position through the
text that earlier operations on the same edition changed, in the order they
were sent. For example, `kapi check` can print two fixes for different words
of one block. Each fix is guarded by the revision the check read, and both
land where the sender intended.

A position can fall inside text an earlier operation replaced, or after a
`set_content` of the sequence it is in. Such a position has no place in the
current edition. The service rejects the operation as `guard` (`overlap`),
with a message that identifies both operations by their place in the change
set. A `find` matches the text as the earlier operations left it, and an
annotation's anchor marks that text.

A `find` is placeholder text, so a sender can send back the text a read shows
without changes. An inline code has zero width unless a `<x id="…"/>` token
refers to it, and a token matches only the code it refers to. An edit of text
alone changes only the words in which the old and the new text differ. The words
that both start or end with stay as they are, and so do the codes beside them. The new
text is placed where the first replaced character was, and a code among the
replaced words that is kept is placed after it. Words that the edit only adds go
into a code or a mark when the whole range of the edit lies in it, and beside it
otherwise. A `replace_text` takes a `path` to the plural form or select case
that contains its edits. The `path` can be on the operation, for every edit, or
on a single edit, where it overrides the operation's `path`.

Some in-process callers build each operation on the result of the one before,
as a transform's passes do. They apply the operations with
`BlockEnv.Chained`. Under it, every position refers to the edition as the
earlier operations left it.

### Applier {#the-applier}

`change.ApplyBlock` applies content operations to one block in memory and
returns one result per operation. It enforces the rules that apply to every
content operation:

- It parses placeholder text against a reference code set.
- Inline codes keep their editing constraints.
- Plural and select structure is kept.
- Run flags are kept.
- Overlays follow the edit on every edition.

`change.Consequences` returns the effect of an applied edit on an edition's
status and origin. `change.Diff` turns two blocks into the operations between
them. The applier note describes each rule.

### Service {#the-service}

`change.NewService(formats, homes, options…)` builds the service.

- **`Read`** reads a page of a document's blocks. Each block in the page
  includes:
  - the reference to copy into an operation
  - the revision to send as `if_match`
  - the content as placeholder text
  - its inline codes with their attributes, and the attributes `set_attribute`
    can write
  - its plurals and selects, with the path to each branch
  - its other editions, with their status, their own plurals and selects, and
    their codes where they differ from the block's. An edition is `stale` once
    the edition it was made from has changed, until somebody approves it for
    that edition's current text
  - the operations it accepts

  A read of the file that contains one edition, such as the German file of an
  English page, shows that edition as each block's own. The document's own
  edition appears among the others. A reference copied from that read
  therefore edits the German. A page ends with a cursor. If the document
  changed since the cursor was issued, the service rejects the cursor as
  `stale`. For a document that a home keeps whole, a page also lists the
  writes to it that did not land (`Page.Divergent`, from a
  `change.DivergentSession`). Each entry includes the blocks a rebase left
  contested. `ReadEach` reads every block of a document in one pass and passes
  each to a callback, beside the block it was read from. A command line uses
  it to stream a whole document.
- **`Apply`** applies a change set in two phases.
  - First it validates. It checks each operation's body as `Decode` does,
    because a sender inside the process never went through the decoder. It
    checks every operation against the policy, groups the operations by
    document, and opens each document in its home.
  - Then it prepares every document. The home reads it, the service's editor
    applies the operations for each block, and the home stages the result.
    The service rejects an operation on an edition that the staged file does
    not change, because the format has no place for that edition there. It
    runs the commit check over every changed edition.
  - If the service rejects any operation of any document, it writes nothing.
    Each rejected operation reports the reason, and every other operation is
    `not_applied`.
  - Otherwise the service takes the commit locks and settles each document.
    If a home applied a document a second time, the service checks that
    document again, because the second pass is the one that lands. It then
    commits each document. While the documents are still locked, it applies the
    decisions and asset operations, which bind to the content that landed,
    and records the change.
- **`Describe`** reports what a format supports. `DescribeFormat` gives
  `FormatOps` two things. The first is the operations the format's round trip
  supports: `set_content` in either form, `replace_text`, and
  `remove_edition` where the format stores its editions in one file, or keeps
  each in a file of its own and its writer removes a block there. The second
  is what its writer declares
  ([the format system](format-system.md#edits-a-writer-can-write)). This
  includes `insert_block` and `delete_block` where the writer can add and
  remove blocks. For a document, the declaration is the one its home reports
  for the document's writer (`DocInfo.Capabilities`), minus the structural
  operations the home cannot write there. `ApplyBlock` applies every operation
  with this declaration. `WithDescriber` replaces `DescribeFormat`. That one
  function sets what `Describe` reports, what a read lists per block, and the
  limit beyond which `Apply` rejects an operation.
- **`History`** lists the recorded changes to one edition, most recent first,
  beside the edition's current revision. It reads the block from its home, so
  a reference resolves the same way as in a read. It gets the changes from the
  `EditionHistories` hook. Each change includes its record, the revisions
  before and after it, the basis a derived edition was made from, who made it
  (null when unknown, as for an edit made outside kapi), the surface it came
  through, and when it happened.

A document's edition is in one of three places:

- in the document: its own edition, or one that a bilingual file contains
- in a file of its own: a project's target file
- nowhere: a monolingual document outside a project, or an edition with a
  tone or a channel in a bilingual file, which keeps one translation per
  language

The service rejects an operation on an edition with no home as
`unsupported`.

### Adding and removing blocks {#adding-and-removing-blocks}

`insert_block` and `delete_block` change which blocks a document contains. A
writer replays a skeleton that has a slot for every block its reader read and
no slot for a new one. So the format writes these two operations. The service
passes them to the home, and the format's writer writes the shell of each
block added or removed. A writer declares the operations it writes and writes
them through `format.StructureEditor`. `Describe` reports them where a writer
declares them. Every other format rejects them as `unsupported`. The JSON,
YAML and ARB writers declare both. In a key-value catalog, a block's shell is
its key and the value beside it. A writer's declaration can depend on its
configuration. So when the service describes a document, it reports the
operations the home can write in that document (`StructuralSession`). A
read's per-block operations and `Apply` follow the same list.

- `delete_block` addresses a block and includes `if_match` as a map from
  edition to revision. The map must include the block's own edition, and can
  include any other edition its sender read. A map without the own edition is
  `invalid`. An edition in the map at another revision is `stale`, and the
  service returns the edition as it currently is. An edition in the map that
  the block lacks is also `stale`. The block is removed with every edition it
  has, its own and each translation in a file of its own, whether or not the
  map includes it.
- `insert_block` specifies the document, the new block's key (`name`), the key
  it goes `after` or `before`, and the content of each edition. The new block
  goes into the object or mapping that its key path refers to, beside its
  anchor. With no anchor, it goes last there. The document's own edition is
  required, and any other edition must be in a file of its own. If a block
  already has the key, the result is `stale`. If no block has the neighbour
  key, the result is `not_found`. The content follows the rules of every
  content operation. A new block has no inline codes to refer to, so text
  with a code placeholder is a `guard` rejection.

Operations apply in order, and each works on the result of the earlier ones.
A block can go beside one that an earlier operation added. To replace a block
in its place, add the new one beside it and then remove the old one. The
service rejects as `invalid` an operation that changes the content of a block
that the change set adds or removes. A new block's content goes in its
`editions`.

A home writes the structural edits first. It then applies the rest of the
change set to what the writer wrote. A new block's content is therefore what
the format reads back. For example, an ICU argument in an ARB message reads
as a protected code. The result's `after` is the revision a later read
reports. The service rejects as `unsupported` a new block that the format
reads differently from its content, or does not read at all, and a removed
block that the format still reads. The commit check treats each new edition
as created, and the record includes every edition added or removed.

### Homes {#homes}

A home stores the text of documents and detects when two writers conflict.

```go
type Home interface {
	Name() string
	Open(ctx context.Context, doc string) (Session, error)
}
```

`Name` is the home's name in a result: `file`, `workspace` or
`stream:<id>`. A session reads the document at its head. It stages a change
by running the service's editor over the blocks, and returns a staged change.
The staged change lists the commit locks it needs. It can settle (confirm
that the change still applies under those locks), commit and release. A
home that reads a document whole streams every block through the editor. A
home that stores rows looks up only the blocks the change addresses.

In a home that keeps whole files, a read can also return which pictures the
document shows, and at which block (`Want.Pictures`), and the home can open one
of them (`change.PictureSession`). A picture is no part of a block, so it
changes no revision and no operation addresses it. `Service.Picture` checks its
kind and its size before it returns it
([Passages](../surfaces/passages.md#pictures)).

The service takes the locks of every document in a change set in one order,
sorted by key. Two change sets therefore take their shared locks in the same
order and wait for each other without deadlock. The service rejects as
`invalid` a change set that reaches one file through two documents, such as
two members of one archive, or a file and a link to it. Each document would
otherwise stage the whole file from what it read.

`changetest.Run` is the conformance suite that every home passes. It checks
that:

- an edit lands and reads back
- a replayed change set is stale, returns the current content and writes
  nothing
- edits to different blocks commute, also when one lands between the other's
  stage and commit
- a rejection in one document leaves every document unchanged, whether the
  rejection happens at the stage or at the commit
- a preview writes nothing
- a missing block is not found
- the same content sent again is unchanged
- a file keeps its mode
- a removed translation reads back absent, a replay of its removal is stale
  and writes nothing, and a `set_content` creates it again
- a change set with no operation applies and writes nothing

Each home runs the removal on each kind of translation it stores:

- the stream home: its own rows
- the file home: a PO catalog, and a JSON file's translation in a file of its
  own
- the project homes: the catalog that a PO source's target template refers to
  (`po/fr.po` beside `po/en.po`), and the JSON file that a JSON source's
  template refers to
- the workspace home: the French of a PO catalog and of a JSON file, which it
  keeps while their files do not exist

Where the translation is stored apart from its source, the suite also checks
that the removal is written there and that the source keeps its bytes.

**The file home** (`core/change/filehome`) keeps each document as a file. A
stage reads the document through its format's reader, with the writer's
skeleton store connected. It writes the result through the same format's
writer into a temporary file beside the document, with the document's mode.
The home hashes every file a stage reads before it reads it. A commit takes
the advisory lock of each file and hashes the files again. If each file is
still what the stage read, it renames the staged files onto them. If one
moved, the home reads them again under the locks, applies the change once
more, and renames that result. It rejects as `stale` an operation whose
`if_match` does not match the new content. If a file also moves during
that second pass, the result is `doc_changed`. Two processes that edit
different blocks of one file both land.

An edition kept in a file of its own is written through that file's
skeleton, so everything else in the file stays. The layout can state which
block of the document each block of the file translates, and which of these
pairs are guesses. Three rules follow:

- A change reaches the translation of its own text, wherever that text is in
  the document now.
- If the file has no place for a text, because the document gained it since,
  the home writes the file from the document again. Every other translation
  keeps its text. It does so only when none of the pairs is a guess.
- The home rejects a change to a guessed pair as `unsupported`. The error
  message includes the file and what a person can do.

If the format's writer cannot make a removal or a creation, or cannot read it back,
the home rejects it as `unsupported`, and the other operations of the change
set are `not_applied`. A home never deletes a file. The home reports what the
document's writer declares. A home configured with a backup suffix copies
each file a commit replaces to a backup beside it.
[The file home](../../implementation/engine/file-home.md) describes how it
locates a document, stages and commits it, writes editions in files of their
own and in bilingual files, and adds and removes blocks.

**The workspace home** (`core/workhome`) keeps the editions that no file has
yet: a withheld locale's drafts and the edits made to them
([the context store and graph](../context/context-store-and-graph.md#the-workspace-home)).
Such an edition belongs to a document whose own edition is a file, so the
file home handles it. The layout specifies the file the edition will be
delivered to. A keeper (`filehome.Keeper`) stores the edition until then.

- A read joins the kept edition to the document's blocks by block key. It
  uses the status and origin that the workspace home stores beside the runs.
  It reports the workspace home as the edition's home (`change.Place.Home`,
  `Page.Home`).
- A stage passes the editions the editor changed to the keeper.
- The commit lock is the lock of the file the edition will be delivered to.
- The commit appends the change's record only while the edition's head in
  the log is still the one the stage read (`workspace.Backend.RecordIf`). If
  the head moved before the settle, the stage reads and applies again, as for
  a moved file. If the head moves after the stage settled, the service
  rejects the change set as `doc_changed` and nothing lands.

An edition can also be in both places. The file then has some blocks, and the
keeper the others, such as the new translations that a ship gate withholds beside
a file that exists. The layout determines the place of each block. The guarantees
are the same as for one place:

- A read shows each block's edition from its place, and a stage writes a change to
  that place. What the other place has of the block stays as it is.
- Where the document gains a block, the layout also determines the place of its
  edition. Where the document loses one, the file loses its edition.
- The settle checks the file and the head in the log. If either moved, the stage
  reads and applies again.
- The keeper commits first. If the head moves after the stage settled, nothing
  lands in the file either. If the file then cannot be written, the result is
  `partial`, and the operations on the file are `not_applied`.
- The result has one entry for each place, and `change.PlacingStaged` gives the
  entry of a block. The service records only the blocks of the file. The keeper's
  commit records the others.

The record is the commit. `change.RecordingStaged` passes the staged change
the record of its document before `Commit`. The result reports the workspace
home for that edition (`StagedFile.Home`). The service's recorder records
nothing more for it (`StagedFile.Recorded`).

The conformance suite runs on the workspace home, with the edition files of a
withheld locale as its documents. It removes the French that the home keeps
of a PO catalog and of a JSON file. A removal drops the kept block, for the
formats whose description lists `remove_edition`, in the same way it would
leave the file the translation will be delivered to.

`kapi.yaml` sets the home of a translation whose file does not exist. Under
`materialize: on-converge`, the home is the workspace home, whether or not the
workspace contains anything of that translation yet. Under `manual`, the home
is the file, unless the workspace still keeps a draft of it. When the file
exists, the home is determined for each block
([the context store and graph](../context/context-store-and-graph.md#the-workspace-home)).
An operation on a block that the workspace keeps nothing of is written to the
file. A project that
declares redaction records a kept edition in redacted form and reads it back
from the vault
([the context store and graph](../context/context-store-and-graph.md#the-workspace-home)).

**A stream home** keeps the documents of one stream of a server's project as
rows. There is one row per block, and each row contains every edition of its
block. Its commit lock is the set of rows a stage read, locked in one database
transaction for every document of the change set. A settle applies the
operations again to rows that moved. The commit stores the rows with their
history and commits the transaction, so the change set lands whole or not at
all. A result reports it as `stream:<id>`.

A write that did not land can still refer to a kept block, for example after a
conflict left by two machines' logs. While it does, the file home's session
reports that block as `Contested` (`change.ContestedSession`). If a person or
an agent then sends an operation that leaves the block unchanged, the service
reports it as `unchanged` and still records it. The record is the decision to
keep the head's wording. Every way of deciding a conflict is therefore a
change set with `if_match`, like any other.

The workspace home also serves **whole documents** (`workhome.Documents`). A
whole document is a native document opened for editing that has no file. It
is kept as a blob in the log, with its head in `document_head`. A KPZ's
sources are its documents, with names such as `work.kpz!guide.md`. The kapi
host routes such a reference to the KPZ's workspace home, so `kapi apply` and
the MCP edit tools edit a KPZ in the same way as a file.

- A session reads the head into a private working copy, and the file home
  stages against that copy.
- `Settle` reads the head again when it moved and puts it in the copy. The
  file home then applies the change once more.
- `Commit` records the copy's bytes, with the head the settle found as the
  expected head.

Edits to different blocks of one document commute. A KPZ can include a
document as a skeleton only. Such a document has no text to edit, and the
service rejects edits to it as `unsupported`. The conformance suite runs on
whole documents with two JSON documents and a bilingual catalog.

A whole document **diverges** when someone wrote to it from a version that is
not its head. Suppose two machines each edit one document from the same
head. When their logs meet, one write becomes the head and the other stays
beside it. The kapi host records a third case in the same way: a `.kpz`
replaced on disk while its cache contains edits that nobody packed. Each
edited document that the new file contains with different bytes becomes a
write made from the version the cache opened. A read reports each such write
in `Page.Divergent`. A person or an agent then settles it in one of two ways.

`Documents.Rebase` reads the document at its head. It sends the write's
changes through the change service, block by block and edition by edition
(`change.Diff` between the version the write began from and the version it
left). Each operation is guarded by the revision its block had where the
write began, so it lands only on a block the head did not change.

- A block the write added becomes an `insert_block`. It is anchored before the
  next block, or after the previous one, that both the write's base and the
  head contain. Blocks added in a row therefore keep their order.
- A block the write removed becomes a `delete_block`, guarded by the revision
  of every edition the block had at the base.

A block stays **contested** when the head changed it too, or when the
structure around it conflicts. This happens when the format adds or removes
no block, when the head contains neither neighbour of an added block, when
the head contains a block with the same key and other content, or when the
block contains a translation that an insert does not write. A later write
that gives the divergent write as its cause then records the contested
blocks. If none are left, it settles the write. `Documents.Discard` records
that cause with nothing contested and keeps the head. Each contested block is
decided in the same way as an edition's conflict: a change set guarded by the
head's revision, where keeping the head's wording is recorded as the decision
(`change.ContestedSession`). `kapi status` lists each divergent write with the
`kapi resolve` command line that settles it. Kapi Desktop offers both choices
on the project's conflicts card, and for every `.kpz` on the machine, on the
workspace home ([Kapi Desktop](../surfaces/kapi-desktop.md)).

### Flows {#flows}

A flow writes a document whole. Its writer renders every block the run passed
through, either into the file it reads or into a target-language file built
from the source's skeleton. The file home also commits that document
(`filehome.Home.Produce`):

1. The run computes a digest of the destination before it reads.
2. The writer's output is staged beside the destination.
3. The commit renames it under the destination's lock, but only while the
   destination still contains what the run began from
   ([the processing engine](processing-engine.md#the-write-stage)).

Every flow that the kapi host runs commits this way: `kapi translate`,
`pseudo-translate`, `run`, `exec` and `up`, the same runs in Kapi Desktop and
over MCP, a pull's target files, and the delivery of a `kapi up` pass's
drafts. The host's flow home takes its locks in the same place as the
project's change service. So a flow and a change set on one file take turns.

A gated run that withholds a locale writes that locale's drafts into the
workspace home instead (`workhome.Home.Produce`). It makes one write per
document. Each draft is guarded by the revision the run first read of it, and
includes its basis and the stamp by which its producer serves it again. If
another writer changed a block in the meantime, or a person or an agent wrote
it from the same source, that writer's edition stays. A run that delivers a
locale first replaces, in the same way, the drafts the workspace kept of it
from an earlier run. A delivery (`kapi merge`, or `kapi up` for a locale that
passed its gate) writes each edition's file from what the workspace home
keeps, each draft with the basis it was made from. It then releases what it
read there (`workhome.Home.Release`), but only while the edition's head is
still the one it read.

Inside a project, the host records each document a flow wrote as one
`content.edit`. It uses the same recorder as a change set's commit, with the
actor `tool:<flow>` and the origin `flow:<flow>`. `kapi exec` uses the project
the command resolves, as `kapi apply` does, for a file in the project. The
record stores revisions and hashes and no text.

Its transitions are the run's effect on the file as the service reads it. The
service reads the document before the run and again after the commit. If the
commit finds that the file already contains the run's bytes, as it did when
the run read it, the second read reuses the first. Each edition whose
revision moved is a transition. A transition includes:

- the stamp the producing tool left, as its producer
- the kind of operation the change amounts to (`change.EditionKind`, as
  `change.Diff` would send it): `set_content` for an edition created or
  rewritten, `replace_text` for text moved around the same codes, or
  `remove_edition`
- the tool that made it: the tool in its stamp, or the run's only tool,
  without the counter a `kapi up` pass adds

The read before the run is an ordinary read. So if someone edited the file
outside kapi since the last recorded change, that read records the edit as
observed, before the run's own record. The read after the commit is not
recorded as observed, because the run records that change itself. A
translation's basis is the source the run read before it ran, with that
source's content hash. The commit guards the file the run writes. So if
someone edits the source while the run works, that edit counts as drift
against the basis and does not become the basis.

The host also records a translation that the run reproduced unchanged. It
does this once, when the block history does not already show that it was made
from the source the block contains. A person's or an agent's write of the same
wording for the same source stays theirs. So the history keeps the basis of
every translation made through kapi. An operation that changes part of a
translation (`replace_text`, `mark`) contains no source, so its record keeps the
source the translation was made from. Coverage grades an undecided translation
by that basis, whoever wrote it. It grades a decided one by it too, once the
wording has changed after the decision and the source after that. A decision on
the translation starts from it, and the staleness gate uses it to find what governed the
translation. The decision ledger stores decisions only, so the block history
is the only place that keeps that basis.

If the destination moved while the run worked, the service applies the run's
operations again. These are a `set_content` on each edition the run changed,
guarded by the revision read before the run, followed by the provenance the
producing tool left. The service reads the file under its lock. The document
lands when no edition the run changed has also moved. Otherwise the service
rejects the whole document: when an edition has moved (`stale`), or when the
run wrote a block the file does not contain yet. The run then reports the
document as moved, and the next run writes it. A target-language edition that
the run left without a translation is rendered from the source by the writer.
When the run's changes are applied again, that edition stays as the file has
it.

Under `--print-ops`, the run commits through a home that writes nothing
(`filehome.Options.WriteNothing`) and records nothing. The run turns what it
changed in each document into operations: the difference between each block
as the reader produced it and as the writer received it (`change.Diff`). Each
operation is guarded by the revision the service read before the run. Each
`set_content` of a translation includes its basis. Like every operation on a
translation, it also includes the `origin` the producing tool left.

Before a document's operations join the change set, the run applies them to a
private copy of the file through the same service `kapi apply` uses. It
prints them only when the copy then contains the bytes the run would have
written. A run writes a target-language file whole from its source, while the
service edits the file as it is. The two results differ when the file has an
entry or an order of its own, or when the source gained a block that the
file's writer adds nowhere, or adds beside a different neighbour than the run
does. The run lists such a file on standard error and leaves it out. It also
leaves out a file where the service does not keep the edition (an output path
given on the command line instead of the project manifest's target), a conversion, an
export and an archive.

`kapi apply` of the change set writes the bytes the run would have written.
Under `materialize: on-converge`, a translation that its file does not have yet
lands in the workspace home, which is its home until a delivery, and
`kapi merge` writes those bytes. `kapi apply` records the edit as made by the
person or agent who ran it. So the `origin` that the operations state is not
kept on the translation, and `kapi apply` prints one line that lists the tools
and states this. A run with nothing to change prints a change set with no
operation, which applies and writes nothing.

A printing `kapi up` runs one pass. A gated pass drafts into its private tree
as any pass does (`Options.WriteUnder` lets the printing home write there).
The gate evaluates the drafts, and delivery prints what it would commit for
each locale that passes its gate. For a withheld locale, it prints the
locale's name and no operations. A printing run records no change, adds
nothing to the content memory and stamps nothing. Like any pass, it extracts
the source into the derived store and caches under the checkout's `work/`. It
also records the identity of a document it reads for the first time
(`document.adopt`). In a project, a `kapi translate`, `pseudo-translate` or
`run` without `-o` writes no file and prints nothing, with a note.

### Hooks {#hooks}

The service calls six hooks that a host supplies. Each is optional.

| Hook | Called | Without one |
| --- | --- | --- |
| `Policy` | for every operation, before anything is read | every operation is permitted |
| `CommitCheck` | over the changed editions, before anything is written. It returns findings before and after, standing findings, and the governance fingerprint it used | nothing is checked |
| `Assets` | to prepare `decide`, `term`, `memory` and `recipe` before anything is written, and to apply them after the content landed | those operations are rejected as `unsupported` |
| `Recorder` | after the homes committed, with the transitions and the fingerprint | nothing is recorded |
| `EditionStates` | once by each read of a document, with the maximum number of blocks the read shows, for the status and basis of its derived editions and whether one without a basis is stale, and once by each document of a change set that approves one | a read shows the status in the document and no basis, and an approval of an edition made for an earlier authoritative edition is accepted |
| `EditionHistories` | by `History`, for the recorded changes to an edition | a history lists nothing |

The service rejects a change only for a failing finding that the change
introduces (`change.Introduced`). Under `report`, the change lands with its
findings, and a person's overridden findings go to the record.

The context of the commit check has the actor of the change set
(`change.Sender`), as the record stores it. The check depends on it for one kind
of finding: the values that an edit changed. When an agent or a tool rewrites a
block, a number, a date, a time, a version or an address that changed, went or came
is a finding (`check.AddFactFindings`). Every implementation of the commit check
calls this function, so each home returns the same findings for an edit. These
findings have the following contract:

- They only report. A changed price can be the reason for the edit.
- What a person types is not compared. The recorded actor determines this, and not
  the surface that the edit came through. The fixes of `kapi fix` are not compared
  either, because they write only the words of a rule.
- Two ways to write one value are equal, such as `3` and `three`. A value that moved
  to another block of the same document is no change.
- The original and the editions in its language are compared. A translation is not,
  and neither is a block that the change set adds or removes.

No finding means that both versions have the same numbers, dates and addresses. A
statement without a value, such as "on every phone", is not compared. The comparison
takes any two lists of values (`check.MissingFacts`), so a check of a translation
against its original can use it too.

A standing finding (`CheckOutcome.Standing`) is about where an edition is
rather than about its text. An example is a voice binding to a profile that is
not in the store. No edit changes it, so the service never rejects a
change for it. The document lists each standing finding once.

The kapi host's policy (`ChangePolicy`) lets a person send every operation.
An agent may change content. The policy rejects an agent's operation as
`not_permitted` when it is a `term`, `memory` or `recipe` operation, a
`decide` with any outcome other than `prereview`, an `if_match` of `*`, or the
`report` gate. A tool in a flow may set `report`, and may send a `decide`
only with `prereview`. Only a tool may send the in-process provenance
operation. The policy rejects every operation from a sender of any other kind.

The kapi host's recorder writes each change set into the workspace's log as
one `content.edit` operation per document, in one write. The projector writes
it into the block history: who changed which edition, from which revision to
which, through which surface (the origin), and under which governance
fingerprint. A record of a person's or an agent's change stores the runs
around each change and the change set as sent. A tool's record stores
revisions and hashes, and the file contains the text. The workspace home's
commit records a document that the workspace home stores, and the recorder
records the rest of the change set. A project that declares redaction records
the runs and the note in redacted form, or records neither under a policy that
detects entities. It keeps no copy of the change set as sent
([Redaction and clearance](../context/redaction.md)).

The kapi host builds the service for a surface with `App.Changes` and
`App.ChangeService`. Inside a project, the file home's layout resolves a
reference in the same way as `kapi.yaml`:

- A source file is read with the format and configuration that its content
  item binds.
- The file of a translation is that edition of its source. Blocks are joined
  by key, then by translation-invariant address, then by position.
- A reference to the file of a translation can use a block's key in that file or
  its key in the source. While the source has gained or lost a block that the
  translation has not, one key can refer to two different blocks. Such a
  reference is rejected as `ambiguous`, with both blocks as candidates. A
  reference to the source document is never ambiguous in this way. A surface
  that shows the file of a translation has that file's keys, and `file_keys` in
  its reads shows this. The reads return the references that operations use.
- A translation with no file yet is written from the source's skeleton.

Outside a project, a reference is a path under the working directory. It is
read with the format that detection finds, first by name and then by content.

A file in a translation interchange format, or in a multilingual string
catalog (an Xcode `.xcstrings` file), stores its editions in the file. The
exception is a `kapi.yaml` that writes the source's translations to files of their
own. With a target `po/{lang}.po`, the French of `po/en.po` or of
`po/messages.pot` is read from and written to `po/fr.po`, in French. The
source catalog then contains no edition, on every surface.

Decisions and asset operations land through the host's review-queue and
asset functions. A decision binds to the wording that the change set wrote,
not to a later read of the file. For an edition with no content in its home,
such as a withheld locale's draft, the decision binds to the draft in the
project store. Such a decision gives the edition it read as `absent`. Once the
home contains the edition, the service rejects that decision as stale.

Each hook plugs in at one function of the host:

- The commit check is `App.CommitCheck`. Outside a project, it limits the
  service to hygiene checks.
- The policy is `ChangePolicy`.
- The recorder is `App.EditRecorder`, inside a project.
- For a derived edition with no derivation, a read takes the basis from the
  project's block history, where the most recent recorded change to the
  edition left the content it currently has.
- A history lists the edition's rows of that block history.

A decision binds to the revision of the edition it applies to, and to the
revision of the authoritative edition beside it (`DecisionTarget.Rev` and
`SourceRev`). The decision ledger stores them as a pair
([Block state and the decision record](../context/block-state-and-decisions.md)).

On the command line, `kapi apply` passes a decoded change set to the service.
`kapi inspect` prints the service's read records. `ksed` compiles its
substitutions into `replace_text` operations and applies them through the
service ([the kapi CLI](../surfaces/kapi-cli.md)). All three build the service
once per run:

- for the project the command specifies or discovery finds, for the files
  under its root
- over the working directory otherwise, where a reference can lead outside it,
  as a path on a command line can

Inside a project, a file outside the root is referred to by its absolute path,
and `kapi apply` edits a change set of such files over the working directory.
The hooks of a service outside a project get a command that resolves no
project. Discovery therefore never puts an edit made outside a project under a
project's governance. Only `ksed` reads a file that no format matches, as plain
text. A command that prints an edited document (`ksed` without `-i`) applies
the change to a private copy, located and read exactly as the file itself, and
writes the copy out.

A read takes no lock and leaves a project unchanged. The lock directory, and
the ignore rule that keeps it out of a commit, are written when a change first
commits. The recorder opens the project store at that point, before anything
is written. A read takes a derived edition's basis from an existing project
store and does not create one. A preview takes no lock and records nothing.
Its commit check reads the project store when the project has one, and does
not create one. When the project has no store yet, a preview checks an edit
without the voice and the terms that a store binds from the workspace.

A `set_content` on a code comment, in a source file that only the comment
layer reads, goes through the comment write path. That path has its own
guarantees: it reads the file again before writing, the result must parse,
and the language's formatter must accept it. A file is read for its comments
when no format reads it. That means no format given by `--format`, bound by
`kapi.yaml`, or found by detection from the extension or content. For example,
detection finds a Qt Linguist catalog in a `.ts` file. The comment path checks
what it wrote, scoped to the change. Under the enforcing gate, a failing
finding, or a check that read nothing, exits 3. The comment path runs neither
the commit check nor the recorder. The check runs after the write, and no
component records a comment edit.

The MCP tools `read_blocks`, `apply_edits` and `describe_format` build the
service for each call's project. They send every change set as the calling
agent ([Agent surfaces: MCP and skills](../surfaces/agent-surfaces.md)). The
browser engine's `kapiRead`, `kapiApply` and `kapiDescribe` build it through
the same function. They take and return the contract as JSON. A rejection,
including a change set that does not decode, comes back as a result. A call
on either surface reads a bilingual file that contains its translation, such
as a PO catalog, in the one non-source language that its read's editions or
its operations refer to. `kapi apply` does the same. The page sets the
sender, which is a person unless the page marks it as an agent. In a project,
the browser's workspace log records an applied change
([WASM Engine ABI](../../implementation/surfaces/wasm-engine-abi.md#the-change-contract)).

The verbs that write whole translations build the service with `Materialize`
set. The file home then writes each translation's file from its source's
skeleton. Where the change set leaves a block alone, the file keeps what that
block's partner in the file contained. A translation follows the source's
structure, even where the change set changes no content in a file whose
blocks do not pair with the source's. A bilingual translation file that
still contains every unit of its source keeps its own skeleton, including its
header.

`kapi merge -i` compiles a returned XLIFF, PO or `.kpz` file into
`set_content` operations. Each operation includes the `if_match` and `basis`
that its entry was extracted against. The command sends them as a person,
under `require_basis` and the enforce gate. `kapi extract` stamps each entry
with the revision of the source it contains, and with the translation's
revision from a read through the service
([Bilingual format interop](../multilingual/bilingual-interop.md)).
`kapi merge` with no `-i` sends the targets the block store contains for a
source and language as one change set from the tool `merge`. A stored target
never replaces a translation that a person or an agent edited or approved for
the present source. The change set leaves such a block out, and the command reports how
many. `kapi pull` sends the runs the server stores for each pulled translation as the tool
`pull`. Each `if_match` is the revision the read before it found. A pull
passes the writer of a document with locale-variant media through
`ChangeServiceOptions.WriterHook`. It writes a target in a different format
from its source, which no edition covers, with the target's own writer. The
record gives the surface as the origin: `merge` or `pull`.

Kapi Desktop calls the service through four bindings: `Read`, `Apply`,
`Describe` and `History`. Each takes and returns the contract's JSON as a
string. The app builds the service for the tab's project with `desktop` as the
origin. It sends every change set as the person at the keyboard. This
includes an edit in the review pane or the document view, a check finding's
fix, and Approve and Reject as `decide`
([Kapi Desktop](../surfaces/kapi-desktop.md)).

When a rule gives the words to write in place of the ones found
([Word rules](../context/voice-profiles.md#word-rules-are-terms)), `kapi check`
attaches to the finding the operation that applies them (`check.Fix`). The operation is a `replace_text` of
the flagged words, at the run range the checker reported, under the revision of
the block's own edition that the check read. Sent unchanged, it lands while the
block still contains what the check read. Once the block changes, the service
rejects it as stale. The fixes for one block point to places in the same text,
so they combine as the edits of one operation. As separate operations of one
change set, each would apply to the text the previous one left. A replacement is
plain text, and `ApplyTextEdits` moves a code inside the replaced words behind
the new text, or removes it. So a finding whose words contain an inline code
gets no fix. The fix identifies its document as the project's change service
resolves one, by its path from the project root. The file of a translation gets
no fix. The service reads that file as the translation's edition, but the check
read it as source and applied the source language's rules.

`kapi fix`, and **Fix** in Kapi Desktop, change the replaced words and nothing
else in the file. They preview the change set first, with the content each file
would have (`Set.WithContent`, `DocResult.Content`). These two fields are for a
caller in the same process, and the JSON form leaves them out. The content is
then compared with the file. A file that is a ZIP package, such as a Word,
PowerPoint or Excel file, is compared part by part. Its parts and their order
stay the same. Each part keeps its content except for the replaced words, and
an XML part keeps every tag. When anything else would change, the file is not
written, and its findings are listed as not fixed.

### Results and errors {#results-and-errors}

A result contains:

- a status: `applied`, `refused`, `previewed`, or `partial`. A result is
  `partial` when an I/O error stopped the final renames after some files
  landed, or when a store rejected a decision or an asset operation after the
  content landed.
- a record id
- one entry per file written or read, with its home, its digests before and
  after, and whether it was written
- one result per operation

An operation's status is one of:

- `applied`
- `unchanged`: its `if_match` matches and the edition already contains what
  it sends
- `refused`
- `not_applied`: blocked by another operation's rejection
- `previewed`

An operation result includes its revisions, the positions it resolved, and
the derived editions it left on an older basis (`invalidates`). For a
rejection, it includes an error from a closed set of codes. Each code maps
once to an exit code and an HTTP status (`Code.ExitCode`, `Code.HTTPStatus`):

| Code | Meaning | Exit | HTTP |
| --- | --- | --- | --- |
| `invalid` | the change set does not decode, fails its schema or contradicts itself | 2 | 400 |
| `not_found` | a reference resolves to no document, block or edition, or a `find` matches nothing | 3 | 404 |
| `ambiguous` | a key or a `find` matches more than one thing | 3 | 409 |
| `stale` | an `if_match` does not match, or under `require_basis` the basis moved. For an approval, also: the edition was made for an earlier authoritative edition (subcode `earlier_original`), or a newer edition is not written yet (`newer_edition`) | 3 | 409 |
| `doc_changed` | the document changed under the commit and one more pass could not settle it | 3 | 409 |
| `guard` | the result breaks an inline code, a plural or select, or a position (subcode `codes_changed`, `structure_lost`, `bad_position` or `overlap`) | 3 | 422 |
| `gate_failed` | the commit check found a failing finding that the change introduces | 3 | 422 |
| `unsupported` | the format, the edition or the home lacks the capability the operation needs | 3 | 422 |
| `not_permitted` | the policy does not permit the operation for its sender | 3 | 403 |
| `budget_exceeded` | a resource bound was reached | 3 | 413 |
| `unreachable` | a backend did not respond | 5 | 503 |
| `busy` | another write locks the content for longer than the change waits; sending it again can succeed | 3 | 503 |
| `self_reviewed` | the approval was recorded as the sender's self-review of work they directed, and another person decides | 3 | 403 |

A rejected operation reports no revision or position, because nothing was
written. A change set rejected after its documents were read lists each
document with `written: false`. A resolved position prints its run and its
offset, including a zero offset.

Each document includes the findings the edit introduced, failing or not
(`change.NewFindings`), and the standing findings. Each finding includes its range, where the rule
locates one, and for a term rule, the required wording. The list is empty
when the check ran and found nothing, and absent where no check applies. A
`gate_failed` rejection counts the failing findings and leaves them on the
document.

An operation has findings of its own for the formatting it removes. When an
edit leaves out a code that may be deleted, such as bold, a link or an image,
the operation applies and its result has one finding with the rule
`formatting.removed` for each such code. The message states the type of the code, the words it was on
and its token. These findings never fail, since a person can remove
formatting on purpose. They are about the edition after the last operation of
the change set, so formatting that a later operation puts back is not
reported. A translation set whole with `set_content` has none: it is made from
the source, and the placeholder check compares its codes with the source. A
tool in a flow has none either.

A `find` that matches nothing is rejected as `not_found`, with the
path and the text it searched for and up to three candidates.

In a `partial` result, the operations on the files that were not written are
`not_applied`. The decisions and asset operations are also `not_applied`,
because they wait until all content has landed. The record contains what did
land. A `stale` rejection includes the edition as it currently is, so the
sender can rebase without another read, unless
[its text has another key now](#addressing-and-revisions). A resource bound that `core/safeio`
reports is `budget_exceeded`.

Some change sets are rejected before the service processes any operation,
because they do not decode or because the request that delivers them is
rejected. The service returns the same result shape for these
(`change.ErrorResult`): status `refused`, no record, no files or operations,
and the error. `kapi apply --json` prints that result for a change set that
does not decode or contradicts itself, and exits 2. MCP and the browser return
the same result.

## Consequences {#consequences}

- The result always shows whether the change landed. When it did not, the
  sender can do one of a few things next: retarget, read again and resend, fix
  the content, or ask a person.
- Concurrent kapi writers of one file lose nothing. The service hashes each
  file a change reads before the read and again under the lock. The lock
  orders kapi's own processes. In the browser, which runs one process, it
  orders the page's calls. If an editor saves between the second hash and the
  rename, the result is a conflict that the next read detects.
- An operation reported as `applied` was written to the file. The service
  rejects an operation for which the format has no place in that file. For a
  file that contains translations beside their source, the home checks each
  translation: it reads the staged file back and rejects the change of every
  translation the file does not contain.
- An edit of such a file keeps the translations it does not refer to, also when
  the file and the project spell the language differently.
- Some bytes in a file in another encoding cannot be read as UTF-8. A read
  shows U+FFFD for them, and kapi never overwrites them with it. The service
  rejects an edit that would write it there as `unsupported`. Edits elsewhere
  in the file keep those bytes.
- A change set is all or nothing across documents, up to the final renames.
  Records follow the commit. If a record fails to write, the next read finds
  the content and records it as observed.
- A surface that adds a write path adds a home or a hook. The contract, the
  applier and the rules stay the same for all surfaces.

## Related {#related}

- [The content model](../foundations/content-model.md)
- [Format system](format-system.md)
- [Tool system](tool-system.md)
- [Agent surfaces](../surfaces/agent-surfaces.md)

## Implementation notes {#implementation-notes}

- [The change applier (core/change)](../../implementation/engine/change-applier.md): the contract types, `ApplyBlock`, `Diff` and the edit guard
- [The file home (core/change/filehome)](../../implementation/engine/file-home.md): how the file home locates, stages and commits a document
- [Edit capabilities of the built-in writers](../../implementation/engine/writer-edit-capabilities.md): what each built-in writer writes for `set_attribute`, `mark` and the structural operations
- [Comparing the values of a block](../../implementation/engine/changed-values.md): which numbers, dates and addresses are found, and when two are equal
- [The wasm engine ABI](../../implementation/surfaces/wasm-engine-abi.md): how the browser build passes the change contract to JavaScript

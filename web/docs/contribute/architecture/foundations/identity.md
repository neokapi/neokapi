---
id: identity
sidebar_position: 3
title: "Identity"
description: "How the framework follows blocks across moves and edits, checks the revision behind a decision and finds stored overlays."
keywords: [entity ID, base62, crypto/rand, block identity, block key, edition revision, content hash, context hash, reconcile, store key, architecture decision, neokapi]
---

# Identity

## Summary {#summary}

The framework has four identity primitives. Each one serves a different purpose.

- **Entity IDs** (`core/id`) are 8-character base62 strings from `crypto/rand`.
  Use them for short, opaque handles.
- **Block identity** (`core/model.BlockIdentity`) pairs a content hash of the
  source text with a context hash of the name, type and identifying properties.
- **Reconciled identity** (`core/reconcile`) connects a block to its history.
  The reconciler compares those hashes with a previous read and assigns `Block.Key`.
- An **edition revision** (`model.EditionRevision`) identifies one edition's
  key and runs. A change or decision can record the revision it was made
  against.

The block store (`core/blockstore`) uses a separate key to find overlays under
the source file that produced them.

## Context {#context}

Suppose two files both start with a unit called `tu1` with the text “Save”. A
reader can preserve `tu1` as `Block.ID` in each file. A memory lookup can reuse
the text across files. A reviewer still needs to know which button a decision
belongs to and whether its text or inline codes have changed.

| Change to the source | What changes | What can stay the same |
| --- | --- | --- |
| Rename the button, keeping “Save” | Context hash | Content hash and source revision |
| Change “Save” to “Save draft” in place | Content hash and source revision | Context hash and reconciled key |
| Change only a link destination in an inline code | Source revision and record hash | Both block hashes and reconciled key |
| A reader marks the block not translatable | Record hash | Both block hashes, source revision and reconciled key |
| Give the text another colour, or add a row to its table | Record hash | Both block hashes, source revision and reconciled key |
| Move the file without changing its contents | File namespace in the store | Document and block keys after a rename match |

This separates the question of which block to follow from the question of
whether a decision about its previous wording still applies.

## Decision {#decision}

### Short base62 IDs {#short-base62-ids}

`core/id.New()` draws eight URL-safe characters from a base62 alphabet.
That gives `62⁸` possible IDs, about 47.6 bits of entropy. The generator uses
`crypto/rand` and [rejection sampling](../../implementation/foundations/identity-in-code.md#generating-an-id)
to give each symbol equal probability. It requires no external dependency
and keeps no registry of previous values.

### Content-addressable block identity {#content-addressable-block-identity}

`ComputeIdentity` derives two signals from a block independently of its reader ID.

```go
type BlockIdentity struct {
    ContentHash string // SHA-256 of the normalized source text
    ContextHash string // SHA-256 of name, type, and identifying properties
}

func ComputeIdentity(b *Block) *BlockIdentity
```

`ComputeContentHash` normalizes only by trimming leading and trailing
whitespace. Case and interior spacing are part of the content. Equal trimmed
strings share a content hash across sources, even if their contexts differ. This
normalization is part of the wire contract. Adding case folding or Unicode
normalization could change stored hashes. A golden test pins the exact output
for a known input.

`ComputeContextHash` includes the block's name, type, and properties, sorted
deterministically. A structural change therefore changes the context hash, even
when the source text is the same. Properties whose key begins with `@` are
**advisory** and are excluded. They are derived locators, such as a line number
or a byte offset. A locator changes whenever anything above it changes. If the
hash included one, adding a blank line early in the file would mark every later
block as changed.

### The record hash {#the-record-hash-what-a-transfer-compares}

A third value is derived and not stored beside the pair.
`model.ComputeRecordHash` combines both hashes with the revision of the block's
source (`model.RunsRevision`, which covers the inline codes with their data and
attributes). For a block that is not translatable it folds one more part; a
translatable block folds none, so its record hash is the same with or without
the flag. For a block that is in a table, has a number in a list, has a look of
its own or is not shown on a page, it folds a short hash of these facts (`model.ComputeLayoutHash`).
The rest of the blocks fold none.
It controls **transfer**: it shows whether the other side already
has the current state of a block. A revision covers the key it is computed
under, so both sides of a transfer compute it under the project's source
language (`venue.RecordHash`).

For example, if a reader starts recording a new identifying property, the
context hash changes even when the text stays the same. If the destination
of an inline link changes, the source revision captures that change even
when both block hashes stay the same. If a reader starts marking a value as not
translatable, or a person colours a cell, only the record hash changes. Each of
these changes makes the record eligible for transfer. A shift in a derived locator alone leaves the record hash intact.

A field outside these inputs cannot trigger a transfer on its own.
Readers should reserve the advisory prefix for metadata that can tolerate
that behavior.

### Edition revisions {#edition-revisions}

A block stores its content as peer editions ([the content model](content-model.md)).
A change or a decision is about one of them. `model.EditionRevision(block, key)`
identifies an edition's content. Its value is `r:` followed by the first 16 hex
digits of a SHA-256. The hash input is the edition key's canonical text, a zero
byte, and the edition's runs as canonical JSON (`model.RunsRevision`,
`model.CanonicalRunsJSON`). Every key for the same edition gives the same
revision. For an edition the block does not have, the value is `absent`
(`model.AbsentRevision`).

What the revision covers is chosen for its uses:

- **Inline codes count.** A changed link target or a removed link changes the
  revision. The content hash, which covers trimmed plain text, stays the same.
- **Status and origin are excluded.** A review decision changes them and changes
  no words. So the decision binds to the revision it was made on and does not
  change it.
- **Other editions are excluded.** A derived edition stores the revision of its
  source edition separately, as its derivation (`Edition.Derived`). So a fix to
  the source wording does not block a concurrent save of a translation. When the
  source edition's revision changes, the derivation is marked stale
  (`Block.DerivationStanding`).

The same edition key and runs give the same revision in a file, on a server
or in a store. A change set puts the
revision it read in each operation's `if_match`. The operation applies only
while the edition still has that revision
([the change contract](../engine/the-change-contract.md#addressing-and-revisions)).
A recorded decision pairs two revisions: the edition it approves (`Revision`) and
the authoritative edition that edition was made from (`Basis`). It applies to the
block only where both revisions still match
([Block state and the decision record](../context/block-state-and-decisions.md)).
Different readers of one document can file its source under different keys. So
`Block.SourceRevisions` lists the source's revision under each key, and a basis
computed under any of them matches.

The revision and the identity pair have different uses. The content hash and the
context hash identify which block a read is. Sync, the content memory and
reconciliation match on them. The revision identifies which content of which
edition a write or a decision was made against.

### Producers at different versions {#two-producers-two-vintages}

If a newer producer sends a new field to stored content, an *older* producer
might remove it again. Not every machine runs the same version. A CI runner
pinned to an older release, or a laptop that has not upgraded, reads the same
files with a reader that records less.

Two mechanisms prevent this. Which one applies depends on whether the data can
be merged.

**Fields are declared, and a missing field is not a deletion.** A push declares
the property keys its readers write. The list is computed over every block the
push read, including blocks it did not send. The receiving side treats the push
as authoritative for those keys and leaves the other properties of a stored block
alone. So a note deleted in the source is deleted on the receiving side, and a
key this producer does not declare is kept. A producer that declares nothing
adds and updates properties and removes none. No version is involved. A reader
that starts to record something new needs no coordination.

**Structure is versioned, and a downgrade is rejected.** Segmentation, the run
model, overlays and block naming cannot be merged in part. So the framework
defines a **content-model epoch**. The stream records the highest epoch of the
content it contains, whether a push brought it or the server read the file itself.
A push from a lower epoch is rejected at init, before it uploads anything.
`kapi push --force` overrides the check, because a deliberate downgrade is
legitimate and an accidental one is not. The epoch changes only when
produced content gains fidelity that an older kapi cannot reproduce from the same
file. A new block property never changes it.

### Identity across revisions {#identity-across-revisions}

The two hashes show whether content is the same at one point in time. When
content changes over time, the project also needs to track whether a block is
the same block as before. Neither hash can show that alone, and neither can a
name:

- **Position.** A reader without a natural key numbers blocks in order
  (`para3`, `line5`, `tu2`). If an earlier block is deleted, every block below
  it gets a new name. A decision recorded for one paragraph then points to
  another, with no warning.
- **Content.** A name derived from the text fails in the opposite case. Fixing a
  typo renames the block. The block then looks like a deletion plus an addition,
  and its history is lost. It also makes the context hash repeat the content
  hash. The pair is meant to give two independent signals, and it would then
  give one.

Each choice only changes how identity fails. So identity is not a naming scheme.
It is the **result of matching** a read against the previous one, the way
rename detection works on files. `core/reconcile` keeps both signals and grades
the pair.

| Content | Context in this document | Match | Key |
| --- | --- | --- | --- |
| Same | Same | Unchanged | Reuse prior key |
| Same | Different | Moved or reused | Reuse prior key |
| Different | Same | Edited in place | Reuse prior key |
| Different | Different | New | Assign new key |

These grades describe the two signals. Even an unchanged match can have a
new source revision. Whether the target is stale depends on its recorded basis.

Each call to `reconcile.Blocks` claims each prior key at most once. A caller
can supply the project's priors to let a block moved between files keep its
history. Separate calls start with independent pools. A repeated phrase can
therefore match the same prior in different documents
([the passes](../../implementation/foundations/identity-in-code.md#the-reconciliation-passes)).

**The block's own document is searched before the rest of the project.** Short
strings repeat across a project. A change to the context signal breaks the exact
match for all of them at once. If the search were project-wide first, each block
would take the first unmatched prior with the same words, often from another
document. The translation and review attached to that prior would then move to a
different file. When the block's own document is searched first, the block keeps
its own key.

**Repeated text keeps its keys in document order.** When a paragraph is added
above two equal texts, the second one can get the name the first one had. The
name and the words then match the wrong prior. Equal texts are therefore matched
first, by their order between the texts that occur once. A caller supplies the
place of each prior in its document, which a server records with every push and
every file it reads. When the number of equal texts in one place changes,
there is no way to tell which one was added or deleted. They keep their keys
only when the same decisions are recorded for all of them. Otherwise each gets a
new key, so no decision moves to another text. A format whose blocks have keys
of their own needs none of this, except for the items of a list.

**Content is graded before context.** This resolves the ambiguous case. Suppose
a paragraph is deleted and the one below moves into its place. Its words match
the old lower block, and its position matches the deleted one. Grading content
first treats this as a move, which is correct. Grading context first would treat
it as a rewrite, and the neighbour's history would go to the next block that
arrived. An edit in place reaches the context pass if the new words have no available
content match.

Blocks that match nothing get a new key, built from both hashes and the
document's path. So a project with no history reconciles to the same keys on a
second run. Identical blocks in one document get an ordinal. A new key never
repeats a key that another block of the same read already has.

**Matching uses the scope and new keys use the path.** The path part of
a new key is `reconcile.DocumentKeyFor(path)`, the key a producer gives a
document it reads for the first time. Matching runs in the document's resolved
scope (see below). On a server, the scope is the item's own id. Two streams can
store one file under two item rows, for example a pull request's overlay and
main. A key built from the scope would therefore differ between them. A decision
made on a new file in the overlay would then point to a block that main never
stores. The path is the same on every stream and on both sides of a push. So a
producer and a server, or an overlay and main, build the same key for the same new
block. Only blocks that match nothing get a new key, so no key that a server
already stores changes. A file that moves keeps the keys of its blocks. A block
that is new in the moved file gets a key built from the new path.

#### Scope and document identity {#scope-and-why-documents-have-identity-too}

Different files can give a paragraph the same name. Matching on context
alone across the project could attach one paragraph's history to the other.
`reconcile.Identify(scope, block)` stores the document scope alongside the
two hashes from `model.ComputeIdentity`. Context matches require the same
scope. The content pass can still find a sentence moved to another file.

The scope is the document's resolved key. Resolving documents before blocks
lets a file keep its scope when it moves.

`reconcile.Documents` prioritizes path matches.

1. Same path, same contents.
2. Same path, changed contents.
3. New path, recognisable contents.

Path is graded first because a path does identify a document, and `para1` does
not. Two files never share a path. A file that stays in place while its contents
change is much more common than a rename. For a new path, the best unclaimed
prior needs a similarity of at least one half (`RenameThreshold`). The score
counts shared blocks relative to the larger file. A partial rewrite can
qualify. Files that share enough boilerplate can also look like a rename.

None of this affects readers. Their positional names stay as they are, and
reconciliation uses them as the context signal. Reconciliation runs beside the
readers, outside them, so readers keep reporting what the file contains.

#### Storing the key {#where-the-key-lands}

`host.ResolveIdentity(byPath, priors)` runs both gradings for a tree of
documents. It grades documents first, then each document's blocks against the
whole prior set. It processes paths in a fixed order, so two runs over the same
tree produce the same keys. The resolved key is written to the block as
`Block.Key` ([the content model](content-model.md)). `convergence.BlockKey` reads
it, and falls back to the name when it is empty. The priors come from the
server's own tree (`venue.Tree.Priors()`), fetched before a push declares its
contents. They do not come from a local store, so a fresh clone resolves the same
way as an existing checkout. A block that matches a prior takes that prior's key.
When neither signal finds an available candidate, reconciliation assigns a new key.

#### Identity across languages {#identity-across-languages}

The sections above match blocks within one language. Pairing a source file with
its translation is a different problem, and a structural name cannot solve it.
Ancestors' text is a valid input to a name. It makes `getting-started/install/p`
readable to a translator who opens the extracted file. But that text is in the
document's own language, so the translation refers to the same paragraph
`kom-i-gang/installer/p`. Matching on the name alone reached only the blocks
above the first heading.

So each name has a **translation-invariant twin**. It is the same structural
path, with every segment taken from another block's text replaced by that block's
own structural identity. A heading is already addressed by its parent trail and
its ordinal among siblings. This is so that rewording a heading changes one
signal and not two. Writing sections the same way gives `h/h#2/p`, which is the
same in every language. Readers build it beside the name and store it on the
block as `model.StructureAnnotation.Address` (`convergence.BlockAddress`). Only
formats whose names include ancestor text build one. A key path, an element path
or a catalog id is already invariant, so those formats build none.

The address is used only to pair blocks across languages. Everything keyed by
the name stays on the name: the context hash and the XLIFF `name`
attribute. The file-scan pairing (`host.OverlayTargets`) therefore matches on the
name first, then on the address. As a last resort, for formats with no address,
it falls back to document position, guarded by a check that both files have the
same block count.

### The store key {#the-store-key}

Reconciled identity determines which block is which. The block-addressed store
(`core/blockstore`) also needs one string that keys a block and its overlays
within a project. That string must stay stable across re-reads.

`blockstore.StoreKey` combines the source path with the reader's `Block.ID`.
The two `tu1` units in the example have different store keys because they come
from different files. If a reader supplies no ID, the source text takes its
place. Two such blocks with identical text in one file share a store key even
if reconciliation gave them distinct keys. Editing the text can change that
fallback key
([how the key is seeded](../../implementation/foundations/identity-in-code.md#seeding-the-store-key)).

Both ends of a split run must spell the path the same way. `blockstore.ProjectRel`
exists for this reason. It returns the file's path relative to the project root,
in exactly the spelling the store's keys use. It returns an error when it cannot,
and does not fall back to another spelling. A run that cannot spell its file's
path the same way merge does has nowhere to put its work. If the two sides
disagree, there is no error. Merge finds no translation for any block, treats
that as pending work, and writes source text into every target file with a zero
exit code.

A `Store` opens `Session` transactions. Tools can write `Overlay` layers
for targets, annotations and skeletons keyed by `(kind, blockHash)`. See
[the project model](../context/project-model.md) and
[the context store and graph](../context/context-store-and-graph.md).

### Operation ids and content addresses {#operation-ids-and-content-addresses}

Every change to a project's context is an operation in the workspace's log
([Context operations](../context/context-operations.md#operation-ids)). An
operation has two identities.

- Its **id** is time-ordered with a random suffix (`workspace.NewOpID`). Logs
  from two machines therefore merge by union and sort into one order. A person
  can type its first characters to refer to it, as with a commit.
- Its optional **content address** identifies its content. If a log already
  contains an operation with the same address, the two are the same operation.

A decision's operation (`decision.record`) contains the ledger entry's own
content address ([Block state and the decision record](../context/block-state-and-decisions.md)),
scoped by project. Large payloads that operations refer to are blobs, addressed
by the SHA-256 of their bytes.

## Consequences {#consequences}

- Paths and command output stay short and readable (`aB3xK9mL` in place of a
  36-character canonical UUID).
- ID generation needs no external dependency (`crypto/rand` is the only
  requirement), and rejection sampling keeps the distribution uniform.
- Callers that require uniqueness must account for possible random collisions.
- Repeated text can share a content hash across sources. Matching also considers
  the block's context and the set of priors available.
- A paragraph edited in place can keep its history. A change in revision still
  matters to a decision made against the earlier wording.
- The store separates file-local IDs by path. Readers need distinct IDs to
  address repeated identical text separately within a file.

## See also {#see-also}

- [The framework and its modules](framework-and-modules.md)
- [The content model](content-model.md): where `BlockIdentity` is stored on a Block
- [The format system](../engine/format-system.md): where reader-assigned IDs come from
- [The project model](../context/project-model.md): the store the keys address
- [The context store and graph](../context/context-store-and-graph.md): the durable content key in the graph
- [Block state and the decision record](../context/block-state-and-decisions.md): what is recorded against a reconciled block
- [The change contract](../engine/the-change-contract.md): how a change records the revision it read

## Implementation notes {#implementation-notes}

- [Identity in code (core/id, core/reconcile, core/blockstore)](../../implementation/foundations/identity-in-code.md): ID generation, the reconciliation passes and the store key seed

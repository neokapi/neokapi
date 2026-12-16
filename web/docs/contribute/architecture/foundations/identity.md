---
id: identity
sidebar_position: 3
title: "Identity"
description: "Entity IDs are 8-character base62 strings from crypto/rand. A block's identity is the graded result of matching a new read against the previous one, on a content hash and a document-scoped context hash. An edition revision identifies one edition's content. The store key namespaces a block by source file."
keywords: [entity ID, base62, crypto/rand, block identity, block key, edition revision, content hash, context hash, reconcile, store key, architecture decision, neokapi]
---

# Identity

## Summary {#summary}

The framework has four identity primitives. Each one serves a different purpose.

- **Entity IDs** (`core/id`) are 8-character base62 strings from `crypto/rand`.
  They are short, URL-safe and need no dependency. They are used wherever
  something needs an allocated, opaque handle.
- **Block identity** (`core/model.BlockIdentity`) is a pair of
  content-addressable hashes. They show whether two blocks have the same content.
- **Reconciled identity** (`core/reconcile`) shows whether a block is the same
  *block* as in the last read. This is harder. The package grades the two hashes
  against the previous read; it does not use a naming scheme. It stores the
  result as the block's `Key`.
- An **edition revision** (`model.EditionRevision`) identifies the content of one
  edition of a block. A change or a decision records the revision it was made
  against.

The block-addressed store (`core/blockstore`) uses a derived key that
namespaces the block by its source file, so blocks from different files never
collide.

## Context {#context}

IDs appear everywhere: command output, log lines, API responses, internal
references. UUID v4 is globally unique and collision-proof. But its canonical
form has 36 characters, which is too long for paths and terminal output. Its
hyphens also make it hard to read back.

A second problem is specific to content. The framework processes the same content
from many sources. An identifier derived from the content itself, in place of an
allocated number, lets identical blocks deduplicate. It also lets the framework
detect edits by comparing hashes. But format readers also assign their own IDs
from the source format (XLIFF `tu1`, `tu2`, and so on). Those IDs are unique only
within one file.

A third problem appears only in an iterative project. A decision, a translation,
and a content-memory entry are all recorded against a block. The source file is
read again after every edit. Something must match each block in the new read to
a block from the old one. Neither hash can do that alone.

## Decision {#decision}

### Short base62 IDs {#short-base62-ids}

All entity IDs come from `core/id.New()`
([the implementation](../../implementation/foundations/identity-in-code.md#generating-an-id)).

Properties:

- **8 characters**, base62 alphabet, about 47.6 bits of entropy per ID. That is
  enough for millions of entities per scope before collisions matter.
- **`crypto/rand`** for cryptographic randomness, with **rejection sampling** in
  place of a bare modulo. So every symbol is equally likely. A modulo over 256
  would favour the first eight characters of the alphabet.
- **Zero external dependencies.** The implementation is too small to justify a
  UUID or nanoid library.
- **URL-safe.** No special characters, no percent-encoding.

If reading `crypto/rand` fails, the function panics. A read failure means an
OS-level problem. Continuing with weak randomness would silently produce
predictable IDs, which is worse than crashing. The standard library follows the
same convention.

### Content-addressable block identity {#content-addressable-block-identity}

At the framework level, blocks have no allocated entity ID. `BlockIdentity`
derives identity from the block itself:

```go
type BlockIdentity struct {
    ContentHash string // SHA-256 of the normalized source text
    ContextHash string // SHA-256 of name, type, and identifying properties
}

func ComputeIdentity(b *Block) *BlockIdentity
```

`ComputeContentHash` normalizes only by trimming leading and trailing
whitespace. Case and interior spacing are part of the content. So identical
strings have one identity and deduplicate across sources. This normalization is
part of a wire contract. Changing it (for example, adding case folding or
Unicode normalization) would change every hash written. A golden-hash test
therefore pins the exact output for a known input.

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
attributes). It controls **transfer**: it shows whether the other side already
has the current state of a block. A revision covers the key it is computed
under, so both sides of a transfer compute it under the project's source
language (`venue.RecordHash`).

Neither hash is enough on its own. The content hash must change only when the
text changes. Decisions, memory entries and store keys are all filed under it.
But a stored block contains more than its text: its name, its type, and the
properties a reader recorded about it. Suppose a reader starts to record a new
property. The text stays the same. A comparison on the content hash would report
the block as unchanged, and the new field would never be sent. That would hold
for the next transfer and every later one, because the text does not change.

Including the context hash makes an ordinary transfer send the new field, per
block. Nothing has to be declared and no version has to change. Without the
advisory prefix this would be too costly: a shifted locator would resend the
whole rest of a file. The advisory prefix keeps derived locators out of the
context hash, so that cost does not arise. The source revision does the same for
inline codes. If a link target changes, the text and the content hash stay the
same. Without the source revision, the other side would never receive the new
link and would keep grading decisions against the old one.

This has a consequence for readers. A field outside this hash is never copied to
content already stored elsewhere. Anything stored with a block belongs in one
hash or the other. Anything computed, as opposed to read, belongs behind the
advisory prefix.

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
  no words. So the decision binds to the revision it saw and does not change it.
- **Other editions are excluded.** A derived edition stores the revision of its
  source edition separately, as its derivation (`Edition.Derived`). So a fix to
  the source wording does not block a concurrent save of a translation. When the
  source edition's revision changes, the derivation is marked stale
  (`Block.DerivationStanding`).

The revision depends only on content. So one revision is valid wherever the
content is stored: a file, a server row or a store. A change set puts the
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
defines a **content-model epoch**. The stream records the highest epoch it has
received. A push from a lower epoch is rejected at init, before it uploads
anything. `kapi push --force` overrides the check, because a deliberate
downgrade is legitimate and an accidental one is not. The epoch changes only when
produced content gains fidelity that an older kapi cannot reproduce from the same
file. A new block property never changes it.

### Identity across revisions {#identity-across-revisions}

The two hashes show whether content is the same at one point in time. An
iterative project also needs to know whether a block is the same block as
before. Neither hash can show that alone, and neither can a name:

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

| content | context | meaning | carries over |
| --- | --- | --- | --- |
| match | match | untouched | everything |
| match | differ | moved, or the same text reused elsewhere | identity and history |
| differ | match | edited in place | identity and history; the target is stale |
| differ | differ | new | nothing |

No single key can express the third row. That row is why the package exists. The
fourth row carries nothing over. When both signals change, nothing links the
block to an earlier one. A guess would attach a real decision to the wrong words.

Reconciliation grades a read in passes. Each pass removes the earlier blocks
(priors) it matches, so each prior is matched at most once. Two blocks can never
get the same key, so approving one block can never approve another. A caller can
pass the whole project's priors while reconciling one document at a time. This
lets content moved between files keep its identity. It also lets a removed block
return to its own history later
([the passes](../../implementation/foundations/identity-in-code.md#the-reconciliation-passes)).

**The block's own document is searched before the rest of the project.** Short
strings repeat across a project. A change to the context signal breaks the exact
match for all of them at once. If the search were project-wide first, each block
would take the first unmatched prior with the same words, often from another
document. The translation and review attached to that prior would then move to a
different file. When the block's own document is searched first, the block keeps
its own key. Repeated text inside one document keeps its keys in document order,
which is the order a venue returns priors in.

**Content is graded before context.** This resolves the ambiguous case. Suppose
a paragraph is deleted and the one below moves into its place. Its words match
the old lower block, and its position matches the deleted one. Grading content
first treats this as a move, which is correct. Grading context first would treat
it as a rewrite, and the neighbour's history would go to the next block that
arrived. An edit in place loses nothing with this order. Its words have changed,
so it has no content match, and the context pass still matches it.

Blocks that match nothing get a new key, built from both hashes and the
document's path. So a project with no history reconciles to the same keys on a
second run. Identical blocks in one document get an ordinal. A new key never
repeats a key that another block of the same read already has.

**A new key is built from the path; matching uses the scope.** The path part of
a new key is `reconcile.DocumentKeyFor(path)`, the key a producer gives a
document it reads for the first time. Matching runs in the document's resolved
scope (see below). On a venue, the scope is the item's own id. Two streams can
store one file under two item rows, for example a pull request's overlay and
main. A key built from the scope would therefore differ between them. A decision
made on a new file in the overlay would then point to a block that main never
stores. The path is the same on every stream and on both sides of a push. So a
producer and a venue, or an overlay and main, build the same key for the same new
block. Only blocks that match nothing get a new key, so no key that a venue
already stores changes. A file that moves keeps the keys of its blocks. A block
that is new in the moved file gets a key built from the new path.

#### Scope and document identity {#scope-and-why-documents-have-identity-too}

A block's name is unique only inside its own file: every Markdown document has a
`para1`. Matching on context alone across a project would let a paragraph in one
file take the history of an unrelated paragraph in another. In a project of a
few hundred documents, that would be the usual case. So the context *match* is
scoped to the document. `reconcile.Identify(scope, block)` stores the scope
beside the block's two hashes, which are unchanged from `model.ComputeIdentity`.
The pool looks up context by the pair (scope, context hash). The hashes stay the
ones that the sync wire sends and a venue stores, so a venue's stored hashes work
as a prior set. Content is matched in the block's own document first and then
across the project, so a sentence moved between files keeps its translation.

The scope is the document's **key, not its path**. If it were the path, renaming
a file would change the context of every block in it at once. A file that was
only renamed would then report every block as moved. So documents are matched by
the same grading one level up (`reconcile.Documents`). Blocks reconcile within
the document's resolved key.

At the document level the pass order is **inverted**:

1. same path, same contents;
2. same path, changed contents;
3. new path, recognisable contents.

Path is graded first because a path does identify a document, and `para1` does
not. Two files never share a path. A file that stays in place while its contents
change is much more common than a rename. A rename is detected by content
similarity to the prior document, at a `RenameThreshold` of half. That is enough
for a file that was moved and partly rewritten to keep its identity. It is
strict enough that unrelated files with shared boilerplate do not merge.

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
venue's own tree (`venue.Tree.Priors()`), fetched before a push declares its
contents. They do not come from a local store, so a fresh clone resolves the same
way as an existing checkout. A block that matches a prior takes that prior's key.
Resolving against keys a venue already has returns them unchanged. Only new
content gets a new key, and no block is ever re-keyed.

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
the name stays on the name: the context hash, the store key and the XLIFF `name`
attribute. The file-scan pairing (`host.OverlayTargets`) therefore matches on the
name first, then on the address. As a last resort, for formats with no address,
it falls back to document position, guarded by a check that both files have the
same block count.

### The store key {#the-store-key}

Reconciled identity determines which block is which. The block-addressed store
(`core/blockstore`) also needs one string that keys a block and its overlays
within a project. That string must stay stable across re-reads.

The key is neither the bare content hash nor the reader's block ID. Readers
assign file-local IDs that restart in every source file. Keying on the raw ID
would let blocks and target overlays from different files collide, and the last
write would win. `blockstore.StoreKey` namespaces the key by the source file's
project-relative path. Every `(file, block)` pair stays distinct and stable
across re-reads, and merge finds the overlays that a run wrote
([how the key is seeded](../../implementation/foundations/identity-in-code.md#seeding-the-store-key)).

Both ends of a split run must spell the path the same way. `blockstore.ProjectRel`
exists for this reason. It returns the file's path relative to the project root,
in exactly the spelling the store's keys use. It returns an error when it cannot,
and does not fall back to another spelling. A run that cannot spell its file's
path the same way merge does has nowhere to put its work. If the two sides
disagree, there is no error. Merge finds no translation for any block, treats
that as pending work, and writes source text into every target file with a zero
exit code.

A `Store` is opened once per process and opens `Session` transactions. Blocks
are written content-addressed and are immutable once written. Tools do not
rewrite blocks. They append `Overlay` layers (targets, annotations, skeletons),
keyed by `(kind, blockHash)`. Flows run against this store; see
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
- At about 47.6 bits, the collision probability is negligible for the number of
  entities in one scope. Random IDs also avoid the enumeration leaks of
  sequential IDs.
- Content-addressable `BlockIdentity` deduplicates identical content across
  sources and detects edits by hash comparison. The model has no allocated block
  ID.
- Identity is the *result* of matching, not a naming scheme. So a reader can keep
  writing the positional names its format supports, and a paragraph edited in
  place keeps the decisions recorded against it.
- The store key namespaces by source file. So a project can read twenty files
  that each call their first block `tu1`, and no three-part composite key is
  needed anywhere else in the stack.

## See also {#see-also}

- [The framework and its modules](framework-and-modules.md)
- [The content model](content-model.md): where `BlockIdentity` sits on a Block
- [The format system](../engine/format-system.md): where reader-assigned IDs come from
- [The project model](../context/project-model.md): the store the keys address
- [The context store and graph](../context/context-store-and-graph.md): the durable content key in the graph
- [Block state and the decision record](../context/block-state-and-decisions.md): what is recorded against a reconciled block
- [The change contract](../engine/the-change-contract.md): how a change records the revision it read

## Implementation notes {#implementation-notes}

- [Identity in code (core/id, core/reconcile, core/blockstore)](../../implementation/foundations/identity-in-code.md): ID generation, the reconciliation passes and the store key seed

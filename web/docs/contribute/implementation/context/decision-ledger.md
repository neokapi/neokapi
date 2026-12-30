---
sidebar_position: 7
title: "Decision ledger"
description: How a ledger entry is addressed and projected, how document keys are adopted, how a record is looked up, matched with its text and graded against the content, how stale and rejected blocks become work and are counted, how the plan prices them, how the record absorber reads a contradicted pairing, how a server responds to a pushed record, and the shards.
architecture: ../../architecture/context/block-state-and-decisions.md
keywords: [decision ledger, core/state, WorkStore, document adoption, pairing, basis, revision, stale, rejected, record absorber, shards, implementation note, neokapi]
---

# Decision ledger

Implements [Block state and the decision record](../../architecture/context/block-state-and-decisions.md).

The architecture document describes the model. This note describes how
`core/state`, the readers of the update loop and a server implement it.

## Entry addresses {#addressing-an-entry}

The address is the SHA-256 of the record, the actor and the withdrawal flag.
So two parties that reach the same decision about the same pairing write the
same entry. Recording an entry that the ledger already contains changes
nothing. So a project can read its shards in, pull the same server ledger
twice, and replay a change feed without the ledger growing. Recording the
entry that is already current for its pairing also changes nothing. Recording
an older entry again moves its moment forward, so it becomes current again.

## Journal and operation {#the-journal-and-the-operation}

`state.WorkStore` records through a journal. The host binds the journal when
it opens the project store (`WorkStore.SetJournal`, implemented by
`projector.Decisions`). Each entry becomes one `decision.record` operation
with the record, the actor, the origin and the moment. The projector writes
the row with `state.ApplyEntries`. The operation's content address is
`decision:<project>:<entry id>`, so it reuses the entry's own address. One
decision recorded twice, on one machine or on two machines whose logs are
merged, is one operation. A re-assertion of an older entry is a new event and
has no address.

As a result, `kapi store rebuild` rebuilds the ledger with the other stores.
A second machine that merges the log receives the decisions with it. Each
checkout's view stays out of the log. The view is a reading of that
checkout's files, and the store writes it next to the journal. The embedded
layout that a test opens has no log, and its store writes the ledger directly.

## Entry contents {#what-an-entry-holds}

The ledger contains only decisions. An entry records a decision when it has
any of these:

- a review state: an approval or a rejection, of a translation or of source
  wording;
- a rung above translated;
- a block that is marked as waiting for review;
- an assignee;
- a note;
- an agent's pre-review, which is a `decide prereview`
  (`state.UnitState.Decides`).

`WorkStore` rejects an entry that records no decision with
`state.ErrDecidesNothing`. A translation, its source and the rung its producer
set belong in the block history. Only an earlier release wrote shard lines or
log entries with no decision. Import and projection skip them, so a rebuild
contains only decisions. The same applies when a newer build migrates an
older store: it drops the entries with no decision and copies the decisions
after them. An import reports the decisions it recorded.

Each writer follows from these rules:

- A pull records the server's decisions. It leaves out the server's records of
  what the server produced. Those translations arrive as content, and the pull
  records their write in the block history. Where the source in the server's
  record is the source that the checkout has, the pull uses it as the basis.
  The server identifies a record's item by path, and the pull files the record
  under the document's key (`host.DocumentIndex.Key`), where the change
  service files a decision made in the checkout. A pulled record replaces the
  one under that key only when its `Updated` is later, compared as instants, or
  when it is the same decision and has the translation that the record in the
  checkout lacks. Each pull first moves records an earlier pull filed under a
  path to the key (`WorkStore.RekeyAddresses`). The later one of the two
  applies, and so does a withdrawal that is later than the record under the
  path. When the times are equal, a rejection takes precedence over a
  withdrawal.
- A decision that can't be read is an error (`state.UnreadableError`,
  `WorkStore.Held`) and never counts as no decision. The pull stops before it
  writes a file, reports the document, and leaves the records as they are.
- kapi writes a governing fingerprint read back from a content-memory bundle
  only to a decision.
- If the server rejected a verdict, kapi withdraws it (a revocation entry),
  unless the record still contains another decision.
- If the server kept an approval over a withdrawal by the project, kapi records
  the approval again from the record that the server sent.

The [checkout's two positions](checkout-state.md#resuming-a-live-pull)
let a pull collect decisions that changed without a corresponding
translation edit. A replay can deliver the same approval more than once.

## Adopting document keys {#adopting-document-keys}

A decision is filed under its document's key. So every checkout of a project
must give a document the same key. Each key that a checkout resolves is a
`document.adopt` operation (`state.Adoption`, recorded through the same
journal). The operation contains:

- the key;
- the path where the document was read;
- the content hash of each block in the document at that path;
- a digest over those hashes;
- the id of the key's previous adoption (`Prev`).

Its id (`state.AdoptionID`) is the SHA-256 over the key, the path, the digest
and the previous id. Its content address is `adopt:<project>:` followed by the
id. So when one document moves in two checkouts from one state to the same
path and content, the move is recorded once. A document that returns to an
earlier path or content is adopted again. A checkout records an adoption only
when the project does not have it yet. That is a key never adopted, or a key
now read at another path or with other content.

The projector writes `document_adoption`, with one row per key. The row
contains the most recent path, the block hashes at that path, the adoption's
id, and the time of the key's first adoption. The rows are the same whatever
the order in which the operations arrive. `WorkStore.AdoptDocuments` first
matches a read against the documents that this checkout has read, so a
checkout keeps its keys. It then matches against the project's adoptions
(`WorkStore.AdoptedDocuments`), earliest first. So a checkout that reads a
document for the first time takes the key that the project already uses. It
matches by the path that another checkout recorded, or by the file's content.
Only if both fail does it create a key from the path. Suppose a key derived
from a path belongs to another document that has moved away from that path.
That key stays taken, whether or not the other document is in the read, and
the new document gets the next ordinal (`d-…-2`). `host.DocumentIndex`
resolves a path that the checkout has not resolved yet from the same
adoptions. So a fresh checkout identifies a renamed document correctly before
its first extraction.

Two checkouts may create different keys for one document before either has
received the other's log. Both keys then remain. Each checkout uses its own key,
and the decisions filed under each key stay with it.

## Looking up a record {#looking-a-record-up}

`WorkStore.Lookup` returns the decision for the source and the translation in
a checkout (`state.Reading`). It matches an entry recorded with revisions when
the revisions equal the content's revisions. It matches an entry recorded
before revisions when the hashes equal the content's hashes. This applies
until an entry with revisions is recorded for the same hashes. From then on,
the later entry applies to that text, whether or not its revisions still equal
the content's. Among the matching entries, the latest applies. So an older
entry for the same text never undoes a later withdrawal, even after an inline
code changes in the text. Different translations of a block have separate
ledger entries, including two that differ only in an inline code. Checkouts
with identical source and translation share the same decision, regardless of
branch.

The ledger and each checkout's view store the revisions next to the hashes
(store migration 8). A store written before revisions gets the two columns,
empty. No process rewrites an entry to add them. Such an entry matches by its
hashes until the next decision on its block records the revisions.

Each checkout maintains a derived **view** of its current block pairings.
Content changes, including branch switches, rebuild this view without
modifying the ledger. `WorkStore.ClearView` clears only the checkout's view.
Decisions remain available if their source and target pairing appears again.

## Document key and fallback {#the-document-key-and-its-fallback}

The document's identity is a **durable key**, separate from its path. When
extraction reads a document, the checkout's view records the document's
content and its location (`project.DocumentAdopter`, implemented by the
project pool). `WorkStore.AdoptDocuments` matches each read against the
project's known documents. It moves the decisions filed under an address to
the identity. Where the identity already has a record for a unit, the record
with the later `Updated` stays. At an equal or unknown time, the identity's
record stays ([document keys are recorded in the log](/contribute/architecture/context/block-state-and-decisions#document-keys-are-recorded-in-the-log)).
A run resolves the scope of every decision it records or reads through one
`host.DocumentIndex`, read once from the store. A file that moves keeps its
approvals. The path is the document's *address*. Where the project has no
key, such as in a fresh checkout or a build with no store, the address is the
scope of a decision. `host.DecisionScope` is the single fallback definition,
so every party identifies an unresolved document in the same way. The
connector uses the same value as the item name, so the sync protocol sends a
decision scoped to the item where it was made.

## Pairing halves {#the-two-halves-of-the-pairing}

- `revision`: the revision of the translation that the decision approves
  (`model.EditionRevision`, the token in an `if_match`). It covers the
  translation's inline codes and their attributes.
- `basis`: the revision of the source wording that the translation was
  approved *for*, which is the authoritative edition's revision. It is the
  token in a change set's `basis` and in a derived edition's derivation
  (`model.Derivation.Rev`).
- `targetHash` and `contentHash`: the content hashes of the two halves
  (`state.TargetHash`, and `state.SourceHash`). `state.SourceHash` is
  `model.ComputeContentHash`, the same normalization that `core/reconcile`
  uses to match identity. So a block's basis by hash and its identity signal
  are the same number.

kapi grades a record by its revisions when it has them, and by its hashes when
it was recorded before revisions (`state.Reading`). The two give the same
result, except when only an inline code changed. A changed link target, or a
removed link, retires a decision recorded with revisions. It leaves a decision
recorded before revisions in force.

A revision covers the key under which its edition is filed. The readers of one
document file its source in different ways:

- the change service keeps a language that the file declares;
- a project read files every block under the project's source language;
- a reader that declares no language leaves the block with none.

So kapi matches the source half under every key that a reader of the document
gives it (`model.Block.SourceRevisions`). Every project read that files a
block under the project's language also keeps, on the block, the language that
its reader declared (`model.PropReadSourceLocale`). This includes the
workspace home's reading of the drafts of a locale that is not delivered yet.
The content is the same under every key, so the match finds exactly the
current source. A derivation's standing (`model.Block.BasisStanding`) and the
record absorber's recovery of the source at a basis match the same keys.

## Following a text {#following-a-text}

`state.Follow` takes the records of one document in one language and a fresh
read of the document. It returns `state.Names`, which contains the key under
which the record of each block was made. It stops there when every record finds
its pair under its own key and no [equal texts](#equal-texts) have different
verdicts. Otherwise `reconcile.Follow` matches the whole document, strongest
signal first:

1. A pair that one record and one block have. These are the anchors.
2. Equal pairs between the same two anchors, in document order. Records and
   blocks of one series go together first, because a reader counts paragraphs
   and pictures separately. The series of a key is the key without the numbers
   that count: `p#2`, `para7`, `sheet1.xml/B12` and `steps[3].title` belong to
   `p`, `para`, `sheet1.xml/B` and `steps[].title`.
3. A pair found elsewhere in the document, for a text that moved.
4. One half of the pair, the record's own block first. The record is stale
   there.
5. The record's own key, when the records around it kept theirs. A record that
   matches neither half goes as far as the records around it, when both went the
   same way.

A record compares by revision when it has one and by hash when it has none, as
in [Pairing halves](#the-two-halves-of-the-pairing).

### Equal texts {#equal-texts}

Between two anchors, the document can have fewer or more blocks with one pair
than before. Which record belongs to which block is then a guess
(`reconcile.Match.Guess`). If the records have the same verdict, they apply to as
many blocks as there are records. If the verdicts differ, none of them applies,
and the records are spare. `Names.Unsettled` lists them, and
`host.DocumentRecords` writes a warning for each.

A text nobody decided has no record, so the records alone do not show how many
equal texts there were. Each time a checkout files its records, it also notes
the equal texts of the document, decided or not, and the texts directly beside
them that occur once (`WorkStore.NoteEqualTexts`). The note has the key, the
source and the translation of each, as revisions and hashes. It is one row of
`state_meta` for each checkout, document and variant (`equal_texts`), and a
document without equal texts has none. `Follow` puts the noted texts beside the
records, with no verdict. For this comparison, "undecided" is a verdict of its
own.

The note can be about another version of the document than the records. `Follow` then
leaves it out. It detects this from a record whose words are in the document and
not in the note, where the note has other words under the record's key
(`matching.unnoted`). When the note has the record's words under other keys only, the
note is right: the text of the record was written anew, and the record kept its key.

A record and the note can have different revisions for one source
(`Reading.Bases`), for example when the decision came with an approval of the
source. `matching.sameWords` compares them by the text of the document that
lists both.

A decision contains the translation it is about. The text can have another one
since, for example after a rejection. `Follow` therefore looks for the text of a
record by the translation in the note. The recorder of edits renews the note
when kapi writes the translation of an equal text
(`editRecorder.noteEqualTexts`). Before that, it files the records by the
translation each text had before the write. Another text can still have the
translation in the decision, and can take the key when the document changes.
`Follow` therefore puts the noted texts with that pair beside the records as
well.

A record is spare too when its text was written anew and another text has the
words and the translation in the record. Once the note no longer has the old
words, nothing would distinguish one from the other, and the decision would pass
to the other text. The ledger keeps the entry.

A translation typed into the file outside kapi leaves the note as it is, because
only the place of the block shows which text the translation belongs to. Two
cases are then a guess:

- The texts moved, and the document has fewer blocks with the noted pair than
  records. One of the blocks with the same source can be any of theirs.
- More blocks with the source have no translation than the note lists, beside
  others that have it (`reconcile.Text.Unsure`).

A checkout that imports another committed record of a document drops its note,
because the keys in it are those of the record it had. It also drops the note when a
line of that record has another decision than its own row under the same key.
`kapi store import` changes no document, so the note stays. Without a note,
`Follow` checks the block history for an added text: the history has the source
of every translation kapi wrote, by the key the text had
(`state.Document.Written`). The records keep their blocks when all of them are
in place, the anchors around them did not move and the history shows no added
text.

### Filing {#filing}

`WorkStore.Refile` files the records under the new keys. The entry in force for a
text is written again with the new key, the same actor, origin and moment, and
so is each rejection in force of another translation of the same source, because
the feedback to the next draft counts them. A document thus adds one entry for
each decision below an added paragraph. The entries under the old key stay in the
ledger, because a checkout of another branch may use that key. The checkout's
view points only at the new key, so a snapshot has one line per text, and a spare
record leaves the view. `host.RefileDecisions` does this for a project. The
callers are `kapi up`, a push (a preview files nothing), a pull, and each
decision. The recorder of edits files the records of a document in the same way when
kapi writes the translation of one of its [equal texts](#equal-texts).

The ledger applies one entry for a key and a pair, for all checkouts and
branches. `Refile` therefore writes nothing under a key where an entry on the
same pair already applies. That entry is about an equal text that has the key on
another branch, or had it before. There are two cases:

- **The checkout has that text too.** The entry is the one of another of its
  records, so the view row of the moved text points to the text's own entry
  (`unit_view.entry`), which stays under the old key. The row also points to the
  entry that applies under the new key (`unit_view.over_entry`). This is a pin
  (`core/state/pin.go`).
- **The ledger does not show whose entry it is.** The view points at it when it
  has the same verdict (`UnitState.sameVerdict`). When the verdict differs, or
  the entry withdraws a decision, the text gets no record. This happens, for
  example, when the equal text was removed in an earlier edit. `Refile` returns
  those records, and `host.DocumentRecords` writes a warning with the file, the
  block, the verdict, the person and the time.

Every read of a view row uses its pin first (`wording.applies`,
`resolveView`, `GoverningTallies`). A pin applies until a later entry ends it:

- Where its own entry is filed, an entry with another verdict ends it, and so does
  every withdrawal. A withdrawal ends all earlier decisions in its place, so an older
  snapshot doesn't bring one of them back.
- Under the key of the row, an entry with another verdict ends it, and so does the
  withdrawal of the same decision. The withdrawal of another decision does not
  apply to this text.

The row then has no decision, because the ledger doesn't show which of the
equal texts the later entry is about. It has none either when the ledger
doesn't have the pinned entry. `WorkStore.DropLost` takes such rows out of the
view, and `host.RefileDecisions` reports each.

### Where a decision is filed {#where-a-decision-is-filed}

A key and a pair don't show which of two equal texts an entry is about, and the
same key can be the first text's in one checkout and the second's in another.
Entries about different texts can therefore be beside each other under one key.
The column `unit_decision.beside` (store migration 11) is empty for the entries
that apply under the key. For the others it has the id of the first entry of
their text. Within one such place, the latest entry applies. A row reads an
entry that is beside the others only through a pin.

`wordings.placeOf` (`core/state/filing.go`) determines the place of a decision
or a withdrawal:

| State of the checkout | Where the decision goes |
| --- | --- |
| Its row has a pin that still applies | Where the pinned entry is. |
| The entry under the key is on another of its texts | Beside that entry. |
| No checkout has or notes equal texts with this pair | Under the key. |
| Otherwise, it is not recorded which text the entry is about | See below. |

In the last case (`inDoubt`), a decision with the same verdict takes the place under
the key, and so does a rejection over an approval. Every other checkout with a row
there is pinned to the entry it had (`WorkStore.doubt`). It keeps that entry when the
verdicts are the same. When they differ, its text has no decision, and its next
run reports the one it lost. An approval over a rejection is filed beside it,
and so is the withdrawal of a rejection. The withdrawal of an approval also ends
it under every other key where it can be the same text's, so no checkout keeps
an approval that was withdrawn.

When a decision replaces an entry that is known to be about the same text, the pins
of all checkouts move on to the new entry (`replaceEntry`). So do the pins to that
decision under another key, where somebody has decided later (`filing.named`).

### Reading a snapshot {#reading-a-snapshot}

A snapshot identifies each text by its key and has no pins. For each line,
`wordings.arrive` reads every entry on the same words and translation, the rows of the
checkouts, and the other lines:

- The entry under the line's key has the line's decision. That entry applies.
  Somebody can have decided several equal texts in one moment, though, and the
  entry can be another text's. When another checkout has a pin over it for that
  decision, the row takes the same pin. The text then loses its decision when
  either of the two ends.
- Another checkout has a pin under the line's key for the line's decision, and it
  still applies beside what was decided there later. The row takes the same pin.
- The line's decision is in force in another place. The import pins the row to it, so
  a checkout that changes to another branch and back has the same decisions as before.
  A place beside the entry under the line's key comes first. A later rejection
  under the line's key still applies over an approval, unless it is known to be
  about another text. Where the text has equal ones and this checkout had no
  decision on it, that is not known, and neither applies.
- The line's decision was made on several blocks in one moment, and it has ended on one
  of them. A snapshot from before that has more lines with it than it is in force for.
  Of these, a line under a key that the ledger doesn't have has no decision, and
  the next run reports it.
- A later decision or a withdrawal has replaced it there. The import pins the row to
  the replaced entry, so the text has no decision, and the next run reports it.
- A later decision has replaced it under the line's own key. That decision
  applies. Where the text has equal ones, it is not recorded which of them it is
  about, and the row is pinned to the line's own entry in the same way.
- The ledger doesn't have the decision. It is recorded beside an entry that is on an
  equal text. Where that is not recorded, the rules of a decision made in a
  checkout apply. An approval that is older than a rejection under its key counts as
  lost.
- A decision that was withdrawn under the line's key stays withdrawn, also where it
  was beside another one there.

An import of the checkout's own record keeps the rows that the checkout hasn't written
out yet (`unit_view.exported`), and `kapi store import` keeps all of them. Where a line
has another decision on the text of a row that stays, the later of the two applies. The
line is then filed like a decision made in this checkout.

A rejection that comes in with a snapshot is also recorded under the other keys of
the decision it replaces, so an older snapshot doesn't bring the approval back. This
doesn't happen when the snapshot has the replaced decision on another text, because
those keys can be that text's.

### Entries under several keys {#entries-under-several-keys}

A key can have entries about more than one text, one after the other or beside
each other. `state.TextHistory` reads the ledger by text: it leaves out an entry
that applies to a text whose record has another key now.

A decision, a rejection or a withdrawal replaces the entry under its key. It
is also recorded under every other key that has the same entry: the same pair,
decided in the same way by the same person at the same time
(`wordings.underEveryName`). Two equal blocks approved together look the same,
so four limits apply. A key that this checkout's view or the same batch uses for
another text is left alone. So is a key that any checkout has beside the replaced
entry, unless it is not recorded which of the texts that entry is about. A key
with a later decision is left alone. An approval is copied only over an
approval, so a rejected text never becomes approved in this way.

`state.PairTranslations` pairs the blocks of a translated file with the source,
for `host.OverlayRecordedTargets`. The three cases are:

- **The file states its source** (XLIFF, TMX, TS). Each translation belongs to
  the text it was made from.
- **The format has a key for each text**
  (`registry.FormatRegistry.NamesBlocksByKey`, from the family the format
  declares). Blocks with the same key belong together. A key that is left over
  has the translation of a text that was renamed, and the records show which
  one. The items of a list, as in `steps[3].title`, are counted, so they pair as
  in the next case.
- **The format counts its texts.** For each block, the block history and the
  ledger state which source the translation was made from. When that source is no
  longer at the block's place, `reconcile.Pair` matches the file in the same
  steps. A block without a record keeps its place between the blocks that have
  one. It is a guess (`state.Paired.Guess`) when the source has another number of
  blocks than the file between those two. `kapi up` never writes a guess to the
  content memory. When every block of the source has a known translation in the
  file, such a block belongs to none of them. Its text is gone, so it pairs with
  nothing.

`state.Paired.Outdated` reports a file in an earlier shape: a recorded text of it
is gone from the source, or two of its texts changed places. Coverage counts such
files (`outdated_files`), and `localesNeedingPass` selects their language.

The records come from the ledger and the block history (`state.Records`).
`Latest` lists the decisions and the latest write under each name. `Earlier`
lists every write of the document (`history.Store.Made`), and is read only when
the latest ones do not settle the pairs. A text whose name changed is recorded
under its old name, and the next write there is about another text.

A fresh clone, such as a CI job's, may have recorded nothing. A pull therefore adds
the translations the server has (`ChangeServiceOptions.Made`, `serverMade`): the
ones it was sent, and the ones earlier pulls of the checkout brought. A block with
one of those translations belongs to the text that has it on the server
(`state.MadeHere`). So does a block that repeats an original of the document, which
a text has in the file until it is translated. A wording the server does not
have now shows nothing about its text, and stays a guess where one is possible.

Coverage, `kapi check`, a run and the change service share this one pairing
(`host/checkservice.go`, `pairRecorded`). So an edit reaches the translation that
`kapi status` counts ([the file home](../engine/file-home.md#editions-in-files-of-their-own)).

A run hands every block to the writer in one place (`flowDoc.Leave`), and two
rules apply there for every pass:

- A block the run made no translation of gets the one in its file (`keepHeld`).
  The run records nothing about it, so it stays out of date or rejected.
- If that pair is a guess, the document is not written (`leaveAlone`). Coverage
  lists the file (`unpaired_files`), and `kapi status` and the run print the
  same sentence. The files count as neither stale nor withheld.

The write that left a translation is found by the translation, under any name in
the document (`loopWrites.wroteIn`). If more than one text has had the same
translation, the one made from the block's current source is used. So an
outdated translation stays outdated when its text moves.

Two blocks of a document can read the same in translation, and one of them can be
written into the file outside kapi. A write under another name, from a source the
block does not have, is then another block's:

- In a format with a key for each text, that write is never used. It is also not
  used in a file that no content item of `kapi.yaml` claims.
- In a format that counts its texts, it is used only when it is left over.
  `holdersOf` replays the changes that touched the translation
  (`history.Store.Document`), which gives one write for each text that still has
  it. `unclaimed` gives each write to the text of the document that has its
  source or its name. The writes that are left are used for the blocks that
  remain. If more blocks remain than writes, it is not recorded whose the writes
  are, and they are used for none. This is worked out once for each translation
  of a document (`heldTexts`).

A block without a write has an unknown basis. It is not stale, and no run drafts
it again.

## Server grading by revision {#a-venue-grades-by-revision}

A connected server identifies the pairing by revision only. The sync protocol
sends a decision as its two revisions, without the hashes, and the server grades
its ledger by them. The server stamps every block it stores with the revision of
its source under the project's source language (`venue.SourceRevision`). This
revision depends only on the source's runs and that language. So a write with
some of a block's translations, and without others, stamps the same revision.
A decision is current on the server while its basis equals that revision and
its revision equals the translation's revision. These all read the pairing
this way: the status projection, the grouped tally, the draft mark, the review
context's stale flag, and the governance check on a push.

A decision that raises a translation to *established* projects only with a
current basis. A rejection or a withdrawal projects unless its basis is stale.
So a rejection of a translation written outside kapi, which has no basis,
lowers the translation on the server in the same way as on the checkout. A push
selects what to send by a transfer hash that folds in the same source revision
(`venue.RecordHash`). So a change to only an inline code is sent to the server,
and it retires a decision there, as it does on the checkout.

The server files every revision under the one key. A checkout records a basis
under the key that its reader used for the source. So a push sends each basis,
of a decision or of an edition write, as the server's revision of the same
source (`venue.Basis`). If the basis is one of the block's source revisions,
the push sends it as `venue.SourceRevision` of the block it reads. The push
sends any other basis unchanged, and that basis reads as stale on both sides.
The server's revision is one of the source revisions that a checkout accepts.
So a record pulled from the server reads as current on a checkout with the same
source. A project's source language cannot change after its server has
content, because every stamped revision and every basis uses that language.

## Ship states {#ship-states}

A scope has one of three ship states. The coverage rollup computes the state
once, and every surface that reports a state reads it from there.

- **Shippable**: a ship gate matches the scope, the scope passes the gate, and
  no withhold applies.
- **Withheld**: the scope falls short of a matching gate, or a withhold
  applies. A withhold is stale wording, a rejected translation, a failing
  check, or a block with applicable terms and no terminology result.
- **Not gated**: no gate matches, and no withhold applies.

A not-gated scope makes no shippable claim. `kapi status` and `kapi up` show
it as not gated, and `ship.json` records `state: not_gated`. It keeps the
two-field reading `gated: false`, `shippable: true`, so a consumer that reads
only `shippable` includes it. A locale spread over several collections gets the
weakest state among them.

## Stale and rejected blocks as work {#stale-and-rejected-blocks-as-work}

**A stale block is work, and is also reported.** The fan-out of the update loop
treats a basis-stale block with a draft of a run in the same way as a block with
no translation:

- It is in the pending set on any scope, gated or not. Without this, the
  `draft` tally would read an ungated scope as complete.
- `kapi up --plan` prices it with the same recycle-versus-AI split.
- The pass produces a translation of the current source.

**An edit is left for a person.** `reviewedDocument.leftForPerson` finds the stale
blocks with a translation that somebody wrote. It reads the block history for the
revision of the translation on disk (`loopWrites.edited`). An edit is a write by a
person or an agent, a change outside kapi, or a pulled translation that a person or
an agent wrote on the server. The record has no more than that: an agent that
writes into the file is recorded as `external`, as a person in an editor is. So
one rule covers all of them. These cases need more than the row of the block:

- An `external` row is no edit when an earlier row already left the same wording. A
  read that overlaps a run records the draft of that run so.
- A paragraph added above gives a block another name in a format that counts its
  blocks. A run then writes the edit under the new name. The edit is found under
  the earlier name when no other block of the document has the same translation
  (`reviewedDocument.somebodyWrote`).
- An approved translation without any row counts as an edit.

The run gets each of these blocks as `tool.UnitReviewFeedback.Held` with its
translation (`tool.ReviewFeedbackGrant.Written`). `recycle` and `translate` write
nothing for a held block. A step that is not handed the grant, such as
`pseudo-translate` or the tool of a plugin, can write a translation. The document
follower then puts the edit back before the writer gets the block
(`flowDoc.leaveWritten`). `Redraft` overrides `Held` for the one block that a person
asked for. A delivery leaves the block too (`reviewedDocument.writtenOrApproved`),
and the plan counts it in `left_for_person` and in no other field.

An edit or an approval that fits the source stays in the same way, in each flow. The
drafting step leaves a block that has such a translation
(`tool.ReviewFeedbackGrant.KeepsTranslation`), as `skip_matched` does for every
block with a translation. A flow with no recycle step gets one more step before
its first drafting step, a `recycle` step without a content memory
(`App.keepingStep`). It puts these translations into their blocks, so the steps
after it read them.

The grant also has each translation that somebody made outside kapi for the source
it has (`Found`, `reviewedDocument.foundInFile`), and the pairs of a source and its
translation that the files of the run have (`InFiles`, `tool.FilePairKey`), with a
mark on each pair that somebody approved. A run reads the translated files of its
languages once for that. A recycle step fills a found translation (`keepFound`)
unless the content memory has another one for the same source whose pair is marked
in `InFiles` (`chosenInstead`).

A file can have its translations beside the source, as an Xcode string catalog
or an XLIFF file does. Each block then has its translation when a run reads it,
and a drafting step leaves a block that has one. So the run first takes out each
translation that is stale or rejected (`tool.ReviewFeedbackGrant.Owed`,
`App.owedHook`), and its steps work on the block as on one with no translation.
Where no step makes another, the run puts the translation back: the file is
unchanged and the block stays stale. Two kinds of translation stay in the block:
one that is left for a person because somebody wrote it, and one that is left for
a person after `tool.MaxRejections` rejections. A flow with no step that writes a translation
takes out none.

A draft made in place of such a translation is stored with a stamp of it
(`TargetOverlay.InPlaceOf`). A stored translation with the same wording and no
such stamp is a copy from the file, and no producer made it for the current
source. Neither a run nor the plan reuses it.

The server computes this from its ledger by revision. One grouped query
grades every recorded basis against the revision of the current source. A
stale block is withheld from the produced count until a pass drafts it. So a
run started by a source change has pending work and produces output.

For a block with no decision, the translation's edition stores the basis of
the latest draft (`Edition.Derived`, stored in `target_json`). The draft may
come from the server's own run, or from a run on a checkout. A push stores each
edition with its derivation. The push also sends an edition write next to the
decisions
([the review model](/contribute/architecture/surfaces/context-centric-review#a-push-carries-decisions-the-venue-settles-them)),
which sets the basis on the server's translation. The server's ledger gets no
row for it. So a basis never replaces a decision, and it leaves the rung, note
and assignee of an undecided row unchanged. The basis of an edition is cleared
by two kinds of write: a write that leaves a translation with no recorded
source, such as a hand edit or an edit outside kapi, and a pushed edition with
no derivation. A translation that a checkout pulled from the server sends no
basis, because the server's own record already has one. Each block history row
records the edition's derivation at the time of the write
(`block_history.basis` and `basis_from`). The history endpoint returns it
with the entry.

A **rejection** records the verdict, the rejected translation and the
reviewer. It keeps the basis from the last approval, or from the run that
produced the translation, so the block's staleness does not change. For a
translation without either, such as one put into the file outside kapi, it
records the source in front of the reviewer. For a translation with no decision,
the basis is in the block history, as the write that left it: a run's, a
person's or an agent's
([the context store and graph](/contribute/architecture/context/context-store-and-graph#edits-are-recorded-as-content-edit)).
A decision on that translation starts from that write: its basis, by revision
and by hash, and the producer's stamp. Coverage grades the write's basis by
revision, whoever wrote the translation (`madeFromSource`). Withdrawing an
approval returns the translation to the grade of its write. On the server, a
rejection also clears the draft mark, which schedules a new draft.

An edit made outside kapi has no recorded source. Its row has the hash of the
source that was beside it when a read found it. The translation is stale once
the block has another source (`reviewedDocument.besideEarlier`). An edit found
beside the present source has no grade, because the source can have changed
before that read. These cases have no grade either:

- The translation is a copy of the source that was beside it.
- The latest change to the block left another translation beside the present
  source. Somebody then put the edit back.
- The format counts its blocks, and several blocks of the document have the
  translation, or another block has the source that was beside it. The edit can
  belong to that other block.

A translation with nothing on record has a grade only where its first record
(`core/firstseen`) has another source than the block (`reviewedDocument.madeByHand`).
The entry is stale and has `byHand`: the coverage counts the unit at its rung, in
`OriginalChanged` and not in `Stale`. A flow that recycles the translation that a file
has already leaves a row whose two revisions are equal (`foundByFlow`). Such a row
does not make the flow the author. When a model came to the same words, the source of
the row takes the place of the one in the first record. A recycled translation leaves the
first record as it is, because the content memory can have the pair from the same file.
Without a first record, the source of the row is used
(`reviewedDocument.besideFirst`). The first records also pair the blocks of a translated
file with those of its document (`madeTranslations`).

**A rejected block is work, whatever the basis shows.** A comparison of the two
halves of the pairing shows whether a translation matches the current source.
It does not show whether the project accepts that translation. A reviewer who
rejects a translation of the current source changes neither half. A reader
that grades only the basis would report a settled record for a block at
`draft` with a rejection on it. So kapi reads the verdict together with the
basis. A rejected block needs a draft until a pass, local or remote, drafts it again
after the rejection.

Each side, local and remote, tracks "after the rejection" with data it already stores. On the
server, it uses the draft mark. The rejection clears the mark, and the next
pass sets it. So one rejection leads to exactly one draft, and a second
rejection leads to one more. Locally, it uses the decision's target half. The
rejection records the rejected translation. A pass that drafts different
wording moves the block off that pairing, and the decision stops applying.
Neither side can loop. If a pass reproduces the rejected wording exactly, the
block stays where it was: withheld from shipping and never silently delivered.

The rejected count is published next to the stale split, and kept separate
from it. A rejection on an unchanged source belongs to neither half of that
split. Adding it would break the subset relation that the derive step depends
on. The count is:

- `convergence.LocaleCoverage.RejectedAwaitingDraft` locally;
- `rejected_awaiting_draft_blocks` in the dashboard stats;
- `DecisionBasisTally.RejectedOwed` in the ledger's grouped tally. It counts
  the rejections that `Stale` does not count, so the two are disjoint.

A pass of the update loop drafts `Owed + RejectedOwed` blocks. The derive step
withholds this number from the produced count, and the worker's own predicate
selects the same set.

What withholds a scope from shipping is wider: every translation that still has
the wording its latest decision rejects (`venue.RejectsWording`, and below for a
rejection without a wording). It includes a block that no pass drafts again,
because a reviewer rejected its drafts too often or because the last draft gave
the rejected wording once more. Locally,
`RejectedLeftForPerson` counts the blocks that reached the limit. On the server,
`DecisionBasisTally.Rejected` counts every such translation, and
`rejected_awaiting_person_blocks` in the dashboard stats counts those that only a
person settles. SQL cannot compute the revision of a translation, so
the store reads the rejected ones and compares them in Go.

**A verdict can lack its translation.** A record with neither `revision` nor
`targetHash` does not show what was approved or rejected, so the two verdicts
count differently:

- An **approval** approves nothing (`state.UnitState.ApprovesUnknown`), and the
  text waits for review.
- A **rejection** blocks the translation that is there until somebody writes
  another one or decides again.

The write that ends such a rejection also gives it its name. On the server, a
write that replaces the translation stores the revision of the replaced one on
the ledger row, in the same transaction (`markWritten`). The rejected wording is
then rejected again if it comes back, and a pass does not keep a draft that
repeats it. Where the rejection blocked no translation, because the text had
none or was written since, the row gets the revision of an absent translation.
The ship state, a delivery and the document page all call
`platstore.RejectsTranslation`. It also reads the draft mark of the row, for a
translation written before the server gave the name.

In a checkout, the ledger keeps the record as it is, and each reader finds the
name in the block history (`loopWrites.replacedSince`): the translation that a
run or a person replaced first after the rejection. An edit of the file counts
too, before anything recorded it. A pulled translation does not end the
rejection, because the server sends the name with it when it has one. The
[pull gate](../../architecture/server/push-and-pull.md#the-pull-gate) skips the
translation until then. The record may lack a source too. The pull then adds
the content hash of the text it files the record on, so that the record can
[follow its text](#following-a-text). A push does not send that hash.

Only a reviewer can take such a record back on the server.

The server's ledger had such records from pushes that did not record which
translation was approved or rejected. Migration 118 of the content store fills
in the translation of each of them once (`nameVerdicts`), where `block_history`
shows the translation that the verdict found. The history has a row for each
change of the words, and none for a change of the codes alone. So the migration
fills in the present translation only where the state of the store matches: an
approved translation is still established, and a rejected one has no current
draft mark. Where the words changed afterwards, it fills in the earlier
translation. It leaves a record as it is when the verdict is not in the history,
or was recorded again after the words changed. It never fills in the source,
because the history of a translation does not show every change of its source. A
row's time stays as it was, and its `written_xid` moves, so the next pull hands
the record out again.

**A decided block is redrafted once per source change.** A redraft cannot make
a decision. So a stale decision stays stale until a person reviews it again. A
loop that read only the decision would draft the block again on every pass. So
each side, local and remote, records what it last drafted. Locally, the content memory absorbs
the redrafted pairing, and the next pass recycles it at no cost. On the
server, the ledger row stores the source of the platform's last draft next to
the decision (`unit_decisions.draft_basis`). The worker writes this for every
decided block that it drafts, and never overwrites the decision itself. A
translation with no decision stores its basis on the edition. The stream home
records the derivation (`Edition.Derived`) when a change set writes it. The
worker writes no ledger row for it, and the grouped tally grades that
derivation next to the decisions. If a stale block's mark refers to the
current source, the loop has no work for it. The block counts as produced
again, the run brings the project up to date, and the block waits for a reviewer with its ship
state withheld. If the source is rewritten again, it differs from the
mark, and the block needs a draft again.

**The stale count is split by the next step for the block.** A stale block
that the loop has not yet drafted against the current source needs a
pass of the update loop. A stale block that the loop has drafted needs a person's
review, and one that somebody wrote needs a person to bring it up to date. All are stale and both withhold the scope, but the work is different.
So the count is published as its two halves and as a total:
`convergence.LocaleCoverage.StaleAwaitingDraft` and `StaleAwaitingReview`
locally, and `stale_awaiting_draft_blocks` and `stale_awaiting_review_blocks`
in the dashboard stats. Each side, local and remote, computes the split from data it already
stores. Locally, the block waits for a person when the decision no longer
describes the translation on disk, or when somebody wrote that translation
(`leftForPerson`). `StaleRedrafted` counts the ones among them with a translation
that is on record as made from the current source
(`reviewedDocument.translatedAgain`). They count as `translated`, as on the
server, and `kapi status` prints `blocked: review` for them and not
`blocked: stale`. On the server, a stale block waits for a person when the row's
draft mark refers to the block's current source, or when somebody wrote the
translation and nobody has rejected it. The other stale blocks are the `Owed` half
of the grouped tally. `Owed` stays a subset of `Stale`. So the derive step can subtract it
from a produced count that already includes the stale blocks.

**The server reads the writer from the edition.** `store.WrittenByHand` is true for
an origin of the kind `human` or `agent` (`Edition.Origin`). The jobs, the estimate
and the tallies of both stores use this one rule, in Go (`decisionLedger.needsDraft`)
and in SQL (`storeutil.PgWrittenByHand`, `storeutil.SQLiteWrittenByHand`). The origin
comes from three places:

- An edit through the change service records it.
- A push carries the writes of a checkout. The store records a write of a person or
  an agent on the edition when the revision of the write is the one that it holds
  (`writeRecorder.recordOrigins`).
- A push of a file has the words alone. When they are the words of a translation
  that the server has as written by hand, its origin and its derivation stay
  (`pushGovernor.keepWriters`).

When its source changes, an approved edit goes back to `translated` and into the
review deck. A job never sends it to the model as a finished neighbor
(`decisionLedger.stands`), because it is a translation of an earlier source. A
person can ask for a new draft of the block, and that draft replaces the edit.

## Pricing the plan {#pricing-the-plan}

Staleness is one reason why a produced block is work. The plan tracks the
other reasons separately. The content memory determines which blocks need a
provider call, and the target files do not. The pipeline reads the source
documents, `recycle` fills the blocks that the corpus has a match for, and
`translate` drafts the rest. A block with an approved or an edited translation
in its own file needs no match: the host reads those
(`reviewFeedbackIndex.settledIn`, with the grading that `status` uses) and passes
them to `recycle`, which fills them first. The plan counts them as filled. So `kapi up --plan` looks up every counted block
in the corpus. It reads the project's content memory and writes nothing. So a
dry run prices the recycling of a real run without creating state.

A produced block that the record does not pair with its source is reported as
**unanswered** and priced. Examples are a rewrite, an identical pair without an
approval, and a pair rejected for asymmetric inline codes. Unanswered blocks
are counted separately from `stale`. Stale means that a decision's basis
moved, and it also drives the review worklist and shipping. If the two were
merged, the plan and the run summary would disagree.

The plan prices only the languages that the run's first pass works on. kapi
selects them from coverage, computed in the same way as the run computes it
before that pass (`localesNeedingPass`, with the bound checks unless the run
skips them). A pass drafts every unanswered block of each language it works
on, except for the ones that are left for a person. A language gets no pass when
nothing is missing, rejected, failing a check or below its gate, and each stale
block waits for a person (`stale_awaiting_review`). Its unanswered blocks are then
no work, and the plan skips their exact lookups. The plan still counts the edits
among the waiting blocks (`left_for_person`).

The drafting step determines whether a block costs a provider call. The step
returns a stored draft when the project block store has a translation of the
same source, made under its current configuration fingerprint and the
applicable governing context (`blockstore.TargetOverlay.ReusableFor`). The plan
runs the same check with a producer built in the same way as a pass builds one
(`tool.StoredTargetReuser`), and binds the source file as a pass does, so that
the producer reads the same earlier version of the block. So both use one
function for it. The plan counts such a block as a **stored draft**, at zero
tokens.

When the language file has that same draft already, the run writes the same
translation again. The block is then no work: `in_files` counts it, and no other
field does. Without `materialize: on-converge`, each draft that waits for a
review is such a block after the run that made it.

Under `materialize: on-converge`, some languages stay withheld whatever the next
run translates, because only a person can clear the gate (`waitsForPerson`). The
plan compares the shortfall in the coverage with what the run can add. In such a
language, a block with a draft that the workspace home keeps already is **held**
(`held`): a run changes nothing for it, so it is neither recycled nor a stored
draft. The review list has these blocks.

A match for a block that neither the file nor the workspace home has is work
once, because the run stores it in the workspace home. In a language that has
reached its gate, the drafts that the workspace home keeps are work: the run
writes them to the file. `to_translate` is every counted block without
the held ones. The first line of `kapi up`, the table of `kapi up --plan` and
the button in Kapi Desktop all use it.

The block store is a cache. The workspace home keeps each draft that is not
delivered yet with the stamp that its producer uses to return it: the
overlay's key, the configuration fingerprint and the source stamp. Before its
first pass, a run writes back any missing overlays. So a checkout whose
`work/` was deleted returns these drafts without a provider call. If a person
or an agent edited a draft after it was made, kapi restores it from the latest
producer draft, which the log keeps.

A run reads the committed translations into the content memory before its first
pass. The plan takes the same reading, from the same function
(`readCommittedRecord`), and writes nothing. `memory.Preview` then returns for
each lookup what the content memory would return after that write. So the count
before a run and the drafts of the run come from one decision. A lookup uses the
block's own point, as `recycle` does: where two collections translate one source
differently, each has its own result.

A checkout with no project store has no block store and no terms for the bound
checks to read. The plan reads the workspace's content memory, which every
checkout of the project shares, and creates nothing. It prices the languages
whose files show work, because a run is certain to work on those. In every other
language it counts the blocks without a match, as **not priced**
(`unread_targets`). `kapi up` creates the store before it prices its run, so its
first line has no such count.

The loop cannot make decisions, so a redraft never restores a withdrawn
approval. The block returns at its presence baseline, in the review worklist,
and the scope stays withheld until someone reviews the new pairing.

## Record absorber {#the-record-absorber}

The record absorber (`host/recordabsorb.go`) follows one rule for a pairing
that the project's own record contradicts. It absorbs a committed target
against the source that the target really translates:

- For a translation whose source is recorded, this is the wording recovered from
  that basis: the decision's, or the write's where nobody decided. It is found by
  its revision, or by its hash for a decision recorded before revisions.
- For an edit made outside kapi that a read recorded beside an earlier source,
  this is the wording with the hash in that record.
- For a source rewrite that affects every locale, this is the wording in the
  block store when the pass last read the working tree.

That wording is the text at the basis revision. So the content memory pairs the
translation with it, and a later lookup classifies the current source against
it (`edit.Classify`). If kapi cannot recover that wording, it does not write
the pair. So the corpus never stores a translation of a sentence that the
project has removed. Once the target has also changed, the record describes
neither half of the content on disk. The absorber then absorbs the pair as it
is. So a person who rewrites a sentence and its translation together keeps the
pairing they wrote.

The absorber also makes the first records (`firstReader`, `host/firstseen.go`). It
reads a file when its digest differs from the one that `first_seen_file` has, also
where the content memory has the pairs already. That is the first run after an update
from a kapi without first records. A block then gets the source it had at the last run
where the block store has another one and the content memory has its pair. This is the
only case in which a first reading marks a block. The pairs of a file replace the
earlier ones, except that a block with the same translation keeps the source it had.
A plain run (`kapi run`) of a flow that writes translations makes the first
records too (`reviewFeedbackIndex.firstRecordsOf`), before it extracts the source.

A copy of the source gets a first record as a translation does, with the source it is
a copy of. That is the source beside it, or the one the block had at the last run,
where the copy has its words. `reviewedDocument.copiesOriginal` compares the hash of
the words with that source. Without an approval, a copy is not put into the content
memory, and the coverage counts the block as untranslated
(`identicalTargets.holdsOriginal`), also when the source has changed.

A name that comes from the position (`takesNames`) can belong to another block after an
edit. `matchFirsts` first gives a record to the block with the same translation and
source, and then only where one record and one block with that translation are left or
where the names agree. No record goes to a block when another block of the document has
its source.

The first records are stored before the content memory and the digests. A run that
stops in between reads the file again. A reader skips a file whose digest is the
stored one and that has no block with another source (`loopWrites.originalsChanged`).

A run also records the edits made outside kapi in each file that it absorbs
(`observedEdits`). An edit then has the source that is beside it before the run
replaces either of them. If that record fails, the run stops. The digest of the
file would otherwise mark it as read, and the edit would never get stale. A plan
records nothing.

**An identical translation counts only with an approval.** The absorber drops
a target equal to its source when it has no approval. Such a pair is far more
often a catalog that copies its untranslated entries than a translation that
happens to match. Absorbing it would fill the block from its own source and
remove the block from the AI step for good. With an approval, the absorber
treats the pair like any other pair. A person read the pairing and confirmed
the wording. Proper nouns, product names and short labels are often identical
when correct.

**An approval resolves the `target-same-as-source` finding.** The rule
`target-same-as-source` is a heuristic for "nobody translated this". An
approval means that a person read that exact pairing and accepted it. So the
check does not report an approved identical target, and the ship gate does
not fail on it. The project's terms resolve it in the same way, for a term
marked do-not-translate and for an entry whose target equals its source. Both
cases are one rule (`host.identicalTargetRule`), because three surfaces use it:
the `kapi check` gate, the check exclusions that demote a block below
`translated` during `kapi up`, and the findings that Review shows and marks its
list with (`host.DocumentChecks`). This applies only to that one finding. A dropped placeholder on an
approved block is still a defect, and the approval does not cover it.

## Governing context of a decision {#what-governed-the-decision}

Two writers set the governing context:

- A **decision** (`kapi apply`, the desktop's approve action, an agent's
  pre-review, an approval on a connected server) resolves the context that
  applies where the decision is made. It records the context next to the
  verdict. Each writer resolves the context from the data it has. A project
  reads the project manifest's bindings at the block's point. A server reads the voice
  profile from its own ladder and the term rules in its workspace. Both fold
  the result with the same function that every producer uses for its stamp, so
  the two values are comparable. The same verdict on the same pairing under a
  changed context is a new decision, and kapi records it again.
- A **basis** that the update loop writes for its own output records the
  producer's stamp. The run that wrote the target is the run that records it.

A translation that a person or an agent writes through kapi records the context
that its commit check used (`CheckOutcome.Governing`), in the block history
only. The next draft of the block then gets that wording as its earlier version.
The staleness gate does not count such a translation as stale when the context
changes, and a push does not send the value. A translation typed into the file
outside kapi records the context in force when a read found it
(`observedRead.govern`), although nothing checked the translation against it. The
value has the same use there. The server ledger
has the same column for a decision, so a push and a pull agree on it. An
undecided translation stores the stamp on its edition's origin.

The fingerprint is independent of the record's identity signals. Neither can
be derived from the other. `contextHash` identifies *which block* this is
(`model.ComputeContextHash` over the block's name, type and properties). It
changes when the block's surroundings change. `governingFingerprint` records
*which context applied* to the translation. It changes when the voice or the
terminology changes. Either value can change while the other stays the same.

The record is the durable store for this value. A bilingual format keeps the
producer's stamp next to the words. Most delivered formats contain only
strings, such as a JSON catalog or a `.properties` file. For such a file, the
governing context is in the block's record, or nowhere. The record absorber
reads it in this order: first the target's own stamp, if the format has one,
then the record row for the block and locale, while that row still describes
the translation on disk. The value is stored in the content memory next to the
translation ([Content memory](/contribute/architecture/context/content-memory)).
Compiling a content-memory bundle back into the store writes the value to the
record row of its block, if that row has no value and refers to that
translation. A record written before the field existed falls back to the
producer's stamp on its `origin`.

## Responses to a pushed record {#a-venue-answers-a-pushed-record}

The project stores decisions locally, and each server enforces its own review
policy. A push sends the whole record, so it can include an approval that the
server rejects. The pusher may lack review permission for that language, or the
workspace may reject a verdict on work by the same author. The server keeps
such a record as its basis, with no rung above translated and no decider. It
reports what it rejected.

The project then adopts the server's result. It records a rejected verdict
locally as the same basis, with the server as the entry's origin, because the
server made that decision. Both ends compute the same record. So the decision
component of the freshness ref matches again, and the next push has nothing to
send. Without that step, the two folds would differ permanently, and every
push would send the same rejected approvals again.

A rejected approval of a source is the exception. The server stores the source
as unapproved. It counts the rejection under a separate reason and refers to
no unit. The project keeps its record. A later push by a user that the server
accepts sends the same record, and the server records the approval as that
user's.

The server applies the same rules in the other direction. A push whose record
removes the established state of a server block, for the same translation of the
same source, is a withdrawal. The server applies it only if the pusher has
review permission for the language. For a rejected withdrawal, the server keeps
its record, and the report sends that record back. The project writes it into
its own ledger with the server as the origin. So the two sides match again
without a pull.

In the same way, a rejection is bound to the translation that was rejected.
Suppose a push contains a rejection of a translation that the server has since
replaced. The server changes nothing. It keeps the block's record, reports the
rejection that it did not apply, and sends its record back. The project takes
that record. If the server has no record, the project keeps the basis without
the rejection.

A new rejection by a pusher without review permission for the language is not
accepted (`RefusedRejection`). The server stores the text at draft and the
record as its basis, or keeps the decision it has and sends it back. The project
takes the server's result in the same way. A rejection that the ledger already
has is no new one, and passes. A record without a decision that would replace
the server's rejection of the same wording and source is not accepted
(`RefusedRejectionWithdrawal`), and the server's record goes back with the
report. An approval that the server does not accept never replaces that
rejection either.

The server marks a rejection given with the review permission
(`unit_decisions.by_reviewer`). Only such a rejection takes a translation out
of the review queue. A rejection without the mark, from before the server
required the permission, still schedules a draft and leaves the translation in
the queue.

A pushed decision that the ledger has under another unit of the item, with the
same variant, basis, revision, verdict and `decided_at`, is a copy. The push
compares it as it was sent, before `nameVerdicts` fills in what it leaves out.
What happens to a copy depends on the record that the ledger has for its unit:

- The same verdict on the same wording: the stored record stays, with its time
  and its person. No code is reported.
- The opposite verdict on the same wording: the copy is not accepted
  (`RefusedRepeatedVerdict`), and the report sends the stored record back.
- No verdict on that wording, and the copy is a rejection: it is taken, and the
  report counts it (`PushGovernance.Repeated`). The text is drafted again or
  decided by a person.
- No verdict on that wording, and the copy is an approval: it is taken while
  there is a place for it, and otherwise not accepted
  (`RefusedRepeatedVerdict`).

A stored record without a revision counts as one on the same wording, and so
does a rejection without a basis. The places for an approval are the units to
which the decision applied before the push, less those to which it still applies
after it. When it applied to none, the places are the units of its records that
are no longer in the document. They go to the copies in document order. There is
no place when the document lost several blocks of the same source and translation
and they did not all have the same verdict.

A checkout identifies a decision in the same way (`venue.UnitDecision.Made`). A
pull reads the committed shards first, as a push does, because a fresh clone has
the decisions only there, under the names the texts had. Before it records what
the server sent, it looks for its own records of a decision that the pull
brought for another text of the document, or for a text the document no longer
has. When the server gave no verdict time for the unit of such a record, the
record is a copy, and `WorkStore.LeaveOut` takes it out of the checkout's view.
The ledger keeps the entry. The same happens when the pull brings a decision of
the text's own: that one is recorded, even when the copy is the later of the
two. The pull reports a record that is left out when the text the decision was
made on is gone.

A server also orders verdicts by when it recorded them. The hosted server
stores the time of each verdict in `unit_decisions.verdict_at`, which a write
moves only when the record's status, review state, revision or basis changes;
a note, an assignee or a draft mark leaves it. Rows written before the column
existed have NULL there. A pull returns the time as `verdict_at` on each record.
A pushed record with a `verdict_at` other than the stored one, or with one where
the stored time is NULL, is not accepted (`RefusedNewerVerdict`), and the report
sends the stored record back. For a record without one, this applies only where
it states anything but a rejection for the revision and basis of a stored
rejection; for a block approved without a record, only where it approves them.
When a preview's review is copied onto main, the server compares `verdict_at`;
where main's time is NULL, a rejection replaces an approval of the same wording
and nothing else does, and otherwise the review replaces a record last written
no later than the review. A fold of a moved file compares `verdict_at`; where
either time is NULL, only a rejection replaces an approval of the same wording.

The push report lists the `verdict_at` of each row the push wrote
(`PushGovernance.Verdicts`), up to `venue.VerdictTimeLimit` with
`verdicts_truncated` past it. A report in which every record was accepted still
includes the list. A checkout keeps the times in its own state, in the table
`venue_verdict_time` (venue, item, unit, variant), where the venue column
contains the server URL, project and stream. The item and unit are the server's
keys, so a time survives a rename of the checkout's own key. A pull writes the
times it returns, and a push writes the times its report lists, with the time of
each record it returns. The table stays out of the committed shards: a time
belongs to one checkout's view of one server.

A server also keeps a decision after its content is removed. Removing a file
from a checkout does not change the record, which still contains the decision.
A project sends its record again only when that record's fold changes. A server
that dropped the decision would have no way to restore it. So the server keeps
the decision and the entry it is attached to. Content that arrives at that path
again is attached to that entry, with the decision still recorded against it.
The server's content report leaves that entry out, so a project never has to
account for a file that it does not have.

## Shards {#the-shards}

A checkout can contain a [snapshot](/reference/serialization/project-state) in
`project.ExportLayout.UnitStateDir`. Each document has its own file. A change
to one block affects one line. The ledger can contain decisions for several
source and translation pairs for that block.

**Opening a checkout.** `checkoutID` uses the absolute path of the snapshot
directory, even when that directory does not exist. `WorkStore.start`
registers the checkout. Opening the store leaves the files
unread. A branch switch can replace them while the store stays open.

**Bringing in a snapshot.** `kapi store import` reads the project's
`.kapi/` directory by default. Give it a directory containing `state/`
to read another snapshot. In `host/contextimport.go`,
`importDecisionRecord` reads the supplied shards, imports the checkout's
own shards, then takes the incoming decisions in (`WorkStore.ReadIn`). Both
steps follow the same rule (`takeIn`). They skip rows without a decision. A
repeated entry has the same content address. An older entry for the same pair
cannot displace a newer decision or bring back a withdrawn one, and the report
of the import shows how many it left out (`decisions_left_out`). The second step
points the view at existing pairs last, which preserves the checkout's view.

**Writing the view.** The import calls `PersistRecords` to write the
checkout's view. Both `WorkStore.Commit` and `RecordDiff` call
`WorkStore.Import` before they write or compare shards. That call compares
`state.CommittedDigest`, a digest of the file names and bytes, with the
checkout's stamp in `state_meta`. A match skips the reload. A push, and a pull
that brings decisions, call it before they read or record one. A write leaves
unchanged files alone and removes shards for documents outside the view.
A ledger handle with no checkout reads and writes no shards.

**Moving the history.** `kapi store export` writes a `.kpz` file with
operations and a checkpoint. Importing that file merges the history.
See [Context operations](/contribute/architecture/context/context-operations).

To get the record *out* of kapi's own layout, use exchange: `kapi merge`, XLIFF
`<target state=…>`, or the `.kpz` bilingual profile. Exchange converts the
record into a format that a third party can read. Moving the files does not.

## The `core/state` package {#the-corestate-surface}

- `UnitState`: status, source status, origin, the pairing by revision and by
  hash, governing fingerprint, decision and the time of the last update. It
  has the `Stale`, `SourceStale`, `Fresh` and `Established` helpers that grade
  it against a `Reading`, and `Decides`, which reports whether it records a
  decision.
- `Decision`: the review state, the decider (where a hosted surface has
  it), the time, a note, the reason codes selected with a rejection or a
  correction (`wrong_term`, `meaning`, `tone`, `placeholder`, `grammar`),
  whether the block is marked as waiting for review, the assignee, and the
  agent host that a person declared. The next draft of a rejected block
  receives the reasons and the note.
- `Key`, `Pairing`, `Reading`, `Entry`, `Adoption`.
- `WorkStore`, the ledger and this checkout's view of it: `Lookup`, `Get`,
  `Put`, `RecordEntry`, `Delete`, `All`, `Priors`, `Entries` and
  `EntriesInScope`; `Ledger` for the whole of it and `OpenLedger` to open it
  without a checkout; `Commit`, `RecordDiff` and `Staged` for writing the
  shards; `Import` and `CommittedDigest` for reading them; `ClearView` for
  emptying this checkout's view while every entry stays; `Documents`,
  `AdoptDocuments`, `AdoptedDocuments`, `DocumentKey` and `DocumentPaths` for
  document identity; `Refile` for filing the records of a document under the
  keys its texts have now; `RepeatedDrafts` and `NoteRepeatedDraft`, which count the
  drafts that repeated wording a reviewer had rejected; and `SetPolicy` for who
  may record what.
- `Follow` and `PairTranslations`, which match a document's records and its
  translated file with its text.
- `Policy`, the one function that every write passes through, and
  `ErrDecidesNothing`, the error for an entry that records no decision.
- `AIReview`, an agent's advisory pre-review bound to the translation it judged.

The ladder types and rung helpers are in `core/convergence`. Outside the
package:

- `model.StatusLabel` shows the stored `established` as *approved*.
- `model.EditionRevision` computes a pairing's `revision`.
- `host.DecisionScope` keys a document by path where the project has no key.
- `projector.Decisions` is the journal through which a workspace's ledger writes
  become `decision.record` operations.
- `core/profile.GovernanceContext` computes the governing fingerprint that both
  a decision and a produced target store.

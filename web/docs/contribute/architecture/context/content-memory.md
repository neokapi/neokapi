---
id: content-memory
sidebar_position: 9
title: "Content memory"
description: "Architecture decision: the content memory stores multilingual entries as Run sequences with inline markup. An automatic run reuses an approved translation only for an exact match or a cosmetic edit. A substantive change goes to the AI with the block's own prior version, when the governance is unchanged. Fuzzy search is for a person. The memory is state in the project's store."
keywords: [content memory, runs, multilingual, matching keys, cosmetic edit, prior version, version chain, governed reuse, recycle, TMX, architecture decision, neokapi]
---

import { ReuseLadderDiagram } from "@neokapi/docs-shared";

# Content memory

## Summary {#summary}

The content memory is the framework's reuse store. An entry stores one
translation as peer per-locale `[]model.Run` sequences, so inline codes and
entity metadata survive storage and matching. Each entry records the point
where its translation was approved, the block it was approved for, and the
governing context in force at approval.

An automatic run reuses an approved translation in two cases. In the first,
the source matches an entry exactly. In the second, the source differs from an
entry by a cosmetic edit only. A substantive change goes to the AI. When the
governance in force has not changed, the AI receives the block's own prior
version (the previous source and its approved target) as reference. Fuzzy
similarity search is still available to a person on request.

Every producer reads the memory through one interface, the memory `Provider`.
Adding a pair to the memory is reuse. It does not mark a unit reviewed. The
decision record does that
([Block state and the decision record](block-state-and-decisions.md)).

## Context {#context}

A conventional store keeps flat source and target strings and ranks matches by
string similarity. This loses three kinds of information:

- **Inline codes** are stripped before matching. The match is found, and a
  person has to put the codes back by hand.
- **Named entities** count as literal text. *John works at Acme* and *Alice
  works at Globex* score low, although they differ only in substitutable values.
- **Meaning** is not measured by a score. Adding "not" to a long sentence
  scores 95 and inverts it. Adding a full stop to a two-word button label
  scores 91 and changes nothing. A fill floor between those scores fills the
  dangerous edit and rejects the harmless one.

The third point determines how automatic runs reuse. With a near match, a
reader must diff the stored source against the new one to find what changed.
That is harder than reading a clean draft. For a block whose source was
edited, the relevant history is that block's own previous translation. A
similarity search over the whole corpus does not find it.

## Decision {#decision}

### Content-aware, multilingual entries {#content-aware-multilingual-entries}

An entry stores each language as a peer variant in a map of `[]model.Run`
sequences ([the content model](../foundations/content-model.md)). The
persistence layer has no authoritative source language. The caller supplies
the lookup direction. Beside the variants, an entry stores entity mappings,
origins, a point (where the translation was approved) and a unit (the block it
was approved for). Each origin stores a context fingerprint: the governing
context in force when the translation was produced
([Freshness and the composite ref](freshness.md)). An origin also stores how
the target was made (the target's origin kind: `human`, `agent`, `memory`,
`mt` or `ai`) and the path of the file the block was in. An approval records
both, so the memory keeps them after the block itself is deleted.

An entry can contain several languages, and texts approved with the same pair share
its entry, in several projects or in one. So each origin records what it belongs
to: the language, the project, the text and its point. Each language keeps the
governing context it was approved under when another one is approved again. Each
text keeps its own approval when the pair is rejected on another, and the entry
goes with the last approval. An origin without a language, a project or a text
counts only where one alone can have written it.

An entry also has a review history: every approval and rejection of the pair,
with who decided, when, the note and the reason codes, the block and its file.
The history is filed under the entry id and is never removed with the entry, so a
rejection that evicts a pair leaves the record of who rejected it. Each decision
is bound to the content of the pair at that time, and an entry shows
only the decisions about the pair it contains now. Only the server's review path
records a decision as its own; a decision that comes in with a bundle or a push is
kept marked as imported, with the decider that the bundle or push gives, and one
about another pair than the one written is dropped. A decision delivered
twice is recorded once. The server records a verdict as it is stored in its decision
ledger: the time is the one the server stamped on the verdict, and a push
that sends again a verdict the ledger already contains changes none of the
ledger's attribution (decider, time, note, reasons, agent host, governing
context) and adds no history. Reading one entry, or every entry for an
export, returns its history; a lookup does not. One
translation is one entry. Each path that stores it again adds an origin to that
entry instead of a second entry. Locales are stored in canonical BCP-47 form, so
`nb_NO` and `nb-NO` find the same row.

The field list, the copy semantics and the entry-id schemes are in the
[matching note](../../implementation/context/memory-matching-algorithm.md#the-entry).

### Derived matching keys {#derived-matching-keys}

At write time, each variant is indexed under keys derived from its runs:

- **plain**: the flattened text, with each inline code contributing its text
  equivalent. It matches memories imported from tools that keep plain text.
- **structural**: inline codes rendered as numbered placeholders, so the
  position of each code counts.
- **generalized**: entity runs rendered as typed placeholders. *John works at
  Acme* and *Alice works at Globex* both become `{PERSON} works at
  {ORGANIZATION}`, an exact match.
- **cosmetic**: the words alone, as the edit classifier compares them.
  Punctuation, case and spacing are removed. A placeholder-shaped string such
  as `{name}`, `%s` or `<b>` stays as a separate token. A variable that
  appears, disappears or changes therefore counts as a change of words.

Every key goes through Unicode NFC normalization first, so a composed and a
decomposed spelling of one word produce one key.

### Automatic reuse: exact or cosmetic, then the prior version {#automatic-reuse-exact-or-cosmetic-then-the-prior-version}

An automatic run is the recycle step of a `kapi up` run, or the estimate that
predicts it. For each pending block, it uses the first of these that applies:

<ReuseLadderDiagram
  rungs={[
    { label: "exact match", sub: "plain, structural or generalized key", outcome: "fill the target", outcomeSub: "adapted to the block's entities" },
    { label: "cosmetic edit", sub: "same words as an approved source", outcome: "fill the target" },
    { label: "prior version", sub: "same block, governance unchanged", outcome: "reference to the AI", outcomeSub: "prior source + approved target" },
  ]}
  fallthrough={{ label: "fresh draft", sub: "the AI, no reference" }}
  caption="Each pending block uses the first rung that applies. Only the first two write a target."
/>

1. **Exact.** The block's source matches an entry under the plain, structural or
   generalized key. A plain match counts as full only when the inline-code
   structure also matches. Equal text with different codes is capped below
   full, which is the usual tag-mismatch penalty. A generalized match includes
   entity adaptations, so the filled target contains the block's own values.
2. **Cosmetic.** The block's source and the entry's source have the same words
   under the cosmetic key. The approved target is filled unchanged.
3. **Prior version.** Any other difference is a substantive change, and no
   stored target is filled. The translate step looks up the block's prior
   version (described below). When the governance is unchanged, it sends that
   version to the model beside the block as reference. The model then edits
   the previous translation. Without the reference, a fresh translation would
   differ even where the previous one was settled.

A fill takes the words of the approved translation, and every inline code (a
link, an image, a reference) from the text it is written into. One thing is kept
from the translation: where the text contains the same codes as the source the
approval was for, an address or a description the translation changed on purpose
stays as approved. An address is copied over only when every format can write it
as it is. When a code contains something else than at the approval, the
fill is a changed text, and the approval does not count for it. A sentence
repeated with other links is reviewed once for each of them.

A stored translation is written into a file under the same rule. The file is
read again when a translation is written into it, so its codes may have changed
since the translation was made: a link was corrected, or an Office file was
saved again with other numbers for its links. The words are the translation's
and the codes are the file's.

An entry pairs each source with a translation that has the same links, except
one a person changed for the language. A project's memory has one entry for a
source text at a point, with the links of one of the texts with those words. The
server's memory has one entry for each pair a person approved, and two pairs
with the same words and other links are two entries.

Three guards apply to every fill. A target whose inline codes do not balance
against the source is recorded as a candidate and is not written. A target
whose placeholder-shaped text differs from the source's is rejected. A target
that breaks a term rule governing the block is left for the drafter
([Terms](terms.md)). A filled target is stamped with the context that governs
its collection at fill time. A recycled target therefore becomes stale when
that governance changes, in the same way as a freshly translated one
([Freshness and the composite ref](freshness.md)).

An automatic loop does no fuzzy search. Similarity ranking finds text in the
corpus that looks like the source. An automatic fill requires a different result:
whether this text, in these words, has been approved before. The exact and
cosmetic keys return that by indexed lookup, one batch of pending blocks at a time.

### Approval points {#where-an-answer-was-approved}

A project can have more than one approved translation of one source string,
and each can be correct where it was approved. For example, a CLI help catalog
and an engine catalog, reviewed separately, may each contain a reviewed
wording for one English sentence.

Each entry learned from the record stores the **context point** where its
translation was approved. This is the coordinate that
[Coordinates and governance](coordinates-and-governance.md) resolves, rendered
as a containment ladder of three rungs: the product profile, the channel and
the collection. When several entries match in full but have different targets,
the entry nearest the caller's point wins. Nearness is a prefix comparison
down that ladder. An entry with no point (a seed or an import) is at the
project default, which is farthest from every point that includes a profile.
A source translated the same way everywhere stays one entry with no point.

The memory returns the same match for a text wherever the text occurs, so it
can't distinguish two blocks of one collection. A run therefore fills a text from
the memory only when it has no approved or edited translation in its own file. Such a
translation stays as it is in the file, with its codes and plural forms, as long
as the approval or the edit fits the source and the wording there and it breaks
no term rule. An edit is a change by a person, by an agent, or outside kapi, here
or on the server that a pull reads. A
run replaces an edit that lost a placeholder of the source. An edit whose source
changed also stays in the file and waits for a person
([Stale and rejected blocks as work](block-state-and-decisions.md#stale-and-rejected-blocks-are-work)).
The memory never gets it as the translation of the new source.

A translation that somebody made before kapi first read its file has no approval
and no edit on record. It stays too, also when another block with the same source
has other words or an import had them, as long as it has the placeholders of the
source and breaks no term rule. A match of the memory replaces it only when
the files have that match approved for the same source and language. The match must
be a full one, unambiguous, with all codes and placeholders of the source, and
without a broken term rule. The run reports each block it replaced in this way,
with both translations. A draft of a run has no such protection.

A text that a reviewer rejected, or that a person asked to have drafted again, goes to the
drafter.

Two rules keep the outcome reproducible:

- **The translation's own text breaks a tie.** The smallest byte sequence
  wins, and the tie is reported. A tie-breaker based on the rest of the
  corpus, such as frequency, would change when an unrelated string changed.
- **A caller with no point gets no full match** when entries disagree. All of
  them are demoted below full and flagged as ambiguous, so a full-score policy
  fills nothing instead of picking one at random. Identical targets are not
  ambiguous.

Results sort by score, then key priority, then entry id, so the order of
equal candidates never depends on storage order. A project flow resolves governance
once per binding group, so a recycle lookup uses its group's point
([Coordinates and governance](coordinates-and-governance.md)).

### Version chains and the prior version {#version-chains-and-governed-reuse}

When a block's source is rewritten, a new entry is written beside the old one,
because the key is the text. How kapi finds that the two entries are successive
translations of one block depends on how the block is identified:

- **In a project on disk**, a block has a name in its file. Another file has a
  block of the same name, and in many formats a text takes another name when one
  is added above it. So the earlier version of a text comes from the project's
  own record: the decision on a translation, or the write that left it. Each
  record has the document and the source the translation was made from. The
  memory has the words. An entry counts only when it contains the source and the
  translation of that record. A new text has no prior version, and a text that
  moves keeps its own. Where the record does not show which of several blocks a
  translation belonged to, there is none.
- **On a server**, a block has a history key, which stays the same when an edit
  rewrites the source or a reorder moves it. That key is stored in the entry's unit.

By the history key, a version chain is a query over the store, with no separate
storage. It returns a block's prior translations, newest first, at
one point or across every point where the block has been. Where several
projects share a memory, a chain is one project's: two projects that contain the
same file can give its blocks the same history key, and what the one approved is
no history of the other. A match can come from any project. An earlier version
comes from the block's own. A text approved with a pair another text brought in
finds that pair in its own chain, at its own point. A chain can also be read for
one language. Its newest version is then the newest one in that language,
whatever another language approved after it.

A chain is not a matcher. A lookup ranks candidates. A chain returns the
block's earlier text and has no score.

The provider returns the last translation of a block in the target language,
with the source it was made from. It returns it only when
that translation's context fingerprint equals the current one. An empty
fingerprint on either side returns nothing. The check is inside the lookup,
because a caller could omit a check that each of them must apply. That failure
is silent: wording approved under superseded rules steers a translation that
looks fresh. The source and target are returned as a pair, because a target
without its source cannot be read as an edit.

The translate tool sends the prior version under `reuse: prior`, its default.
`reuse: none` sends nothing, which suits a run that re-translates after a
voice change. The reference is per block. It is sent beside the block in a
batch, never in the shared preamble. It is part of the prompt's context
digest, so a cached translation is not served after the chain changes.

The record absorber ([Block state and the decision record](block-state-and-decisions.md))
writes the unit and the fingerprint when it adds a committed target to the
memory. It reads the fingerprint from the target's own stamp or from the
decision record. A server approval that promotes a translation into the memory
writes the same two fields, and on its origin the target's origin kind and the
item path. A pushed approval promotes only when the platform's review gate
accepted it, and its origin records the authenticated pusher. An approval that
the gate rejected moves no wording into the memory. The memory follows the
decisions record as it is after the write, and an approval promotes only for
the source it was given for: one re-sent after the source changed promotes
nothing. Each edition's approval has its own origin on the pair, so rejecting
one edition of a language leaves another edition's approval of the same wording
in place, and rejecting a pair in one project leaves another project's approval
of it. The `.kmb` bundle contains `point`, `unit`, everything each origin
records, and the entry's review history, so a seed keeps its chain and its
provenance on a round trip. A server approval or rejection whose revision
matches the stored translation appends to the history. Entries approved before
chains existed belong to no chain.

### One interface for producers {#one-interface-for-producers}

The `Provider` interface is the full set of operations a producer can perform
on a content memory. It has two methods. The lookup returns what is approved
for this content at this point, verbatim or adapted, with the edit kind
against the entry's source. The prior version returns the block's previous
text under this governance. A provider without a result returns false; it
still implements the method. One adapter connects the content memory to that
interface. A null provider returns nothing, for a run with no corpus. A host
provides a corpus through one config key to every tool whose schema declares
it: `recycle` requires a memory, and `translate` accepts one and also runs
without it.

Below the provider, the `ContentMemory` interface takes a block instead of a
string. The block contains the entity annotations and inline codes that the
generalized and structural keys need. A segment lookup uses one segment of a
segmentation overlay as its key
([Bilingual format interop](../multilingual/bilingual-interop.md)). A text
lookup uses flattened text, for entries that a block lookup cannot reach. A
lookup can be limited to a list of projects. It then returns the entries of
those projects and the entries of no project. In a memory that several projects
share, a person therefore gets matches only from the projects they may read. The
interface is in the [matching
note](../../implementation/context/memory-matching-algorithm.md#the-lookup-interface).

### Fuzzy search {#fuzzy-search-is-for-a-person}

Similarity search is still available to a person: `kapi memory lookup`,
`kapi memory search`, and the memory panels of the interfaces. It scores
candidates by Levenshtein distance over the derived keys. A trigram index
retrieves the candidates, so no table scan is needed. The results are ranked
for a person to read. A separate full-text index with relevance ranking
serves keyword search. Retrieval and scoring are in the
[matching note](../../implementation/context/memory-matching-algorithm.md#fuzzy-candidate-retrieval).

### Entity adaptation {#entity-adaptation}

A generalized match includes adaptations. These substitute the block's entity
values into the stored target, paired type by type in source order. An entity
is adapted only where the stored target contains it unambiguously: as its
placeholder run, or as the single whole-word occurrence of its value. The
recycle step applies the adaptations, so the filled target contains the
block's own values.

A match whose result would still contain a name from the other text fills no
target. This applies where the stored target gives a name in an inflected form,
gives it more than once in its text, or belongs to an entry that records no
names. Review and the ready-made fixes are stricter. They offer a stored
translation only when both texts contain the same names.

### Memory as state {#the-memory-is-state-not-source}

The content memory is accumulated machine memory. It is not authored content.
The terms store ([Terms](terms.md)) keeps its decisions as source. The memory
is **state** and stays out of version control:

- It is stored in the memory tables of the project's store in the user's
  workspace ([the context store and graph](context-store-and-graph.md)). A CI
  runner starts empty. When reuse matters, it reads the project's bundles with
  `kapi store import`. A shared backend serves a team that needs one
  accumulating store
  ([a second SQL dialect](../../implementation/context/memory-matching-algorithm.md#a-second-sql-dialect)).
- It is **additive**. Each pass imports pairs from the translations it reads,
  so it needs no locking, and last-write-wins is safe.
- A project has many memory bundles, one per content surface, under
  `.kapi/memory/*.memory.json`. The suffix identifies a bundle. An import
  reads every bundle in the directory.

### Absorbing the committed translations {#absorbing-the-committed-translations}

A run imports source and target pairs from the working tree. The collection's
own binding pairs each per-locale target with its source, and the run absorbs
them as pairs. Content digests skip unchanged inputs. The same digests keep an
unchanged file from overwriting a pulled decision or an approval. A run stamps
the targets it writes, so it never reads its own output back as a person's
work.

A pair whose target lacks its source's inline codes is rejected. When the
record has more than one translation of a source, the memory keeps one entry
per translation, under the point that approved it. The report lists each
contested source with its translations and their points. The absorber's
entries can be rebuilt from the committed translations. An entry created under
an older identity is therefore learned again, with no migration. An entry that
the pass writes again unchanged keeps its recorded instants. The procedure is
in the
[matching note](../../implementation/context/memory-matching-algorithm.md#absorbing-the-committed-translations).

### Interchange {#interchange}

The memory imports and exports TMX. It maps `<ph>` to a placeholder run and
`<bpt>`/`<ept>` to the halves of a paired code. A plain-text import produces
single-run variants that match on the plain key only. Entries must keep inline
markup as code runs. `kapi memory import` warns when variants have different
markup-token sets.

## Consequences {#consequences}

- Automatic reuse writes a target only when the words equal an approved
  source's words. No fill copies the translation of a changed meaning.
- A substantive edit reaches the AI with the block's own approved history,
  and only under the governance in force at approval.
- Fuzzy search adds no cost to an automatic loop. It runs when a person
  requests it.
- One source string can have a different reviewed translation per collection,
  and a rebuild reproduces the original wording.
- Inline codes and entities survive storage. Generalized matching turns entity
  variation into an exact match.
- Every producer uses one interface, so no tool reads the corpus by another
  path.

## See also {#see-also}

- [Coordinates and governance](coordinates-and-governance.md): the
  point recorded with an approval.
- [Block state and the decision record](block-state-and-decisions.md):
  the state that this store is not, and the absorber that adds entries to it.
- [Freshness](freshness.md): the fingerprint that gates a prior version.
- [Terms](terms.md): term rules that apply to a fill, and the
  source-versus-state contrast.
- [Content model](../foundations/content-model.md): runs, inline codes
  and entity annotations.

## Implementation notes {#implementation-notes}

- [Content memory matching algorithm](../../implementation/context/memory-matching-algorithm.md): the entry, the keys, the tiers, retrieval, absorption and TMX mapping.

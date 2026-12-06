---
id: c-09-content-memory
sidebar_position: 9
title: "C-09: Content memory"
description: "Architecture decision: the content memory stores multilingual entries as Run sequences with inline markup, reuses an approved answer automatically only for an exact match or a cosmetic edit, sends a substantive change to the AI with the block's own prior version under unchanged governance, keeps fuzzy search for a person, and lives in the project's store as state."
keywords: [content memory, runs, multilingual, matching keys, cosmetic edit, prior version, version chain, governed reuse, recycle, TMX, architecture decision, neokapi]
---

import { ReuseLadderDiagram } from "@neokapi/docs-shared";

# C-09: Content memory

## Summary

The content memory is the framework's reuse store, in the `memory/` package. An
entry holds one translation as peer per-locale `[]model.Run` sequences, so
inline codes and entity metadata survive storage and matching. Each entry
records the point its answer was approved at, the block it answers, and the
governing context it was approved under.

A run reuses an approved answer automatically in two cases: the source matches
an entry exactly, or the source differs from an entry by a cosmetic edit only.
A substantive change goes to the AI, which receives the block's own prior
version (the previous source and its approved target) as reference when the
governance in force has not changed. Fuzzy similarity search remains, for a
person who asks.

Every producer reads the memory through one interface,
`core/memory.Provider`. Adding a pair to the memory is reuse; it does not mark
a unit reviewed, which is the decision record's job
([C-04](c-04-block-state-and-decisions.md)).

## Context

A conventional store keeps flat source and target strings and ranks matches by
string similarity. Three things are lost that way:

- **Inline codes** are stripped before matching. The match is found and the
  codes have to be put back by hand.
- **Named entities** count as literal text. *John works at Acme* and *Alice
  works at Globex* score low although they differ only in substitutable values.
- **Meaning** is not measured by a score. Adding "not" to a long sentence
  scores 95 and inverts it. Adding a full stop to a two-word button label
  scores 91 and changes nothing. A fill floor between them fills the dangerous
  edit and refuses the harmless one.

The third point decides how automatic runs reuse. A near match asks a reader to
diff the stored source against the new one to find what moved, which is harder
than reading a clean draft. And for a block whose source was edited, the
relevant history is that block's own previous translation, which a similarity
search over the whole corpus does not identify.

## Decision

### Content-aware, multilingual entries

An entry stores each language as a peer variant in a map of `[]model.Run`
sequences ([F-02](../foundations/f-02-content-model.md)), with no authoritative
source at the persistence layer: the caller supplies the lookup direction.
Beside the variants an entry carries entity mappings, origins, a `Point` (where
the answer was approved), a `Unit` (the block it was approved for), and on each
origin a `ContextFingerprint` (the governing context in force when the answer
was produced; [C-05](c-05-freshness.md)). One translation is one entry, and
each path that learns it adds an origin rather than a second entry. Locales are
held in canonical BCP-47 form, so `nb_NO` and `nb-NO` find the same row.

The field list, the copy semantics and the entry-id schemes are in the
[matching note](../../implementation/context/memory-matching-algorithm.md#the-entry).

### Derived matching keys

Each variant is indexed under keys derived from its runs at write time:

- **plain**: the flattened text, inline codes contributing their text
  equivalents. It matches memories imported from tools that keep plain text.
- **structural**: inline codes rendered as numbered placeholders, so the
  position of each code counts.
- **generalized**: entity runs rendered as typed placeholders. *John works at
  Acme* and *Alice works at Globex* both become `{PERSON} works at
  {ORGANIZATION}`, an exact match.
- **cosmetic**: the words alone, as the edit classifier (`core/edit`) compares
  them (`edit.WordsKey`). Punctuation, case and spacing drop out; a
  placeholder-shaped string such as `{name}`, `%s` or `<b>` stays as a token of
  its own, so a variable that appears, vanishes or changes is a change of
  words.

Every key passes through Unicode NFC normalization first, so a composed and a
decomposed spelling of one word produce one key.

### Automatic reuse: exact or cosmetic, then the prior version

An automatic run (the recycle step of a convergence, and the estimate that
predicts it) offers each pending block the first of these that applies:

<ReuseLadderDiagram
  rungs={[
    { label: "exact match", sub: "plain, structural or generalized key", outcome: "fill the target", outcomeSub: "adapted to the block's entities" },
    { label: "cosmetic edit", sub: "same words as an approved source", outcome: "fill the target" },
    { label: "prior version", sub: "same block, governance unchanged", outcome: "reference to the AI", outcomeSub: "prior source + approved target" },
  ]}
  fallthrough={{ label: "fresh draft", sub: "the AI, no reference" }}
  caption="Each pending block takes the first rung it passes. Only the first two write a target."
/>

1. **Exact.** The block's source matches an entry under the plain, structural or
   generalized key. A plain match counts as full only when the inline-code
   structure matches as well; text equal across different codes is capped
   below full, the usual tag-mismatch penalty. A generalized match carries
   entity adaptations, so the filled target holds the block's own values.
2. **Cosmetic.** The block's source and the entry's source have the same words
   under the cosmetic key. The approved target is filled as it stands.
3. **Prior version.** Anything else is a substantive change, and no stored
   target is filled. The translate step asks for the block's prior version
   (below) and, when the governance is unchanged, sends it to the model beside
   the block as reference, so the model produces the edit rather than a fresh
   translation that differs wherever the last one was settled.

Three guards apply to every fill. A target whose inline codes do not balance
against the source is recorded as a candidate and not written. A target whose
placeholder-shaped text differs from the source's is refused. A target that
breaks a term rule governing the block is left for the drafter
([C-08](c-08-terms.md)). A filled target is stamped with the context governing
its collection now, so a recycled target falls stale when that governance moves,
like a freshly translated one ([C-05](c-05-freshness.md)).

There is no fuzzy search in an automatic loop. Similarity ranking answers
*what in the corpus looks like this*, and an automatic fill needs *has this
text, in these words, been approved before*. The exact and cosmetic keys answer
that by indexed lookup, a batch of pending blocks at a time.

:::note[Decided, not yet built]
Local kapi's `recycle` still finds cosmetic candidates through the fuzzy lookup,
fills sub-exact matches on its text and segment paths by score, and checks
placeholder parity only on the hosted venue. Tracked in #4057.
:::

### Where an answer was approved

A project can answer one source string more than once, and both answers can be
right where they were approved: a CLI help catalog and an engine catalog
reviewed apart may each hold a reviewed wording for one English sentence.

Each entry learned from the record carries the **context point** its answer was
approved at, the coordinate [C-02](c-02-coordinates-and-governance.md)
resolves, rendered as a containment ladder of three rungs: the product
profile, the channel and the collection. When
several entries match in full but disagree on the target, the one nearest the
caller's point wins, and nearness is a prefix comparison down that ladder. An
entry bound to no point (a seed, an import) sits at the project default,
farthest from every point that names a profile. A source answered the same way
everywhere stays one entry with no point.

Two rules keep the outcome reproducible:

- **A tie is broken by the answer's own text**, smallest byte sequence first,
  and reported. A tie-breaker that depended on the rest of the corpus, such as
  frequency, would flip when an unrelated string changed.
- **A caller that names no point gets no full match** when entries disagree:
  all of them are demoted below full and flagged ambiguous, so a full-score
  policy fills nothing rather than picking at random. Identical targets are not
  ambiguous.

Results sort by score, then key priority, then entry id, so equal candidates
never inherit storage order. A project flow resolves governance once per
binding group, so a recycle lookup asks from its group's point
([C-02](c-02-coordinates-and-governance.md)).

### Version chains and the prior version {#version-chains-and-governed-reuse}

A block whose source is rewritten writes a new entry beside the old one,
because the key is the text. `Entry.Unit` records that the two are successive
answers for one block. Its value is the block's history key,
`model.Block.ChainKey`, which survives an edit that rewrites the source and a
reorder that moves it. A version chain is therefore a query rather than a store:
`memory.VersionReader.Versions` returns a block's prior answers, newest first,
at one point or across every point the block has sat at.

A chain is not a matcher. A lookup ranks candidates; a chain answers *what did
this block say before* and carries no score.

`memory/leverage.PriorVersionFor` returns the last answer approved for a block,
with the source it was approved for, only when that answer's
`ContextFingerprint` equals the current one. An empty fingerprint on either side
is a refusal. The gate is inside the lookup, because a gate each caller applies
is one a caller forgets, and the failure is silent: wording approved under
superseded rules steering a translation that looks fresh. The source and target
travel as a pair, because a target with no source cannot be read as an edit.

The translate tool offers the prior version under `reuse: prior`, its default;
`reuse: none` sends none, which suits a run that re-translates after a voice
change. The reference is per block, sent beside the block in a batch and never
in the shared preamble, and it is part of the prompt's context digest, so a
cached translation is not served after the chain moves.

The record absorber ([C-04](c-04-block-state-and-decisions.md)) writes `Unit`
and the fingerprint as it learns a committed target, reading the fingerprint
from the target's own stamp or from the decision record. A server approval that
promotes an answer into the memory writes the same two fields. The `.kmb` bundle
carries `point`, `unit` and each origin's fingerprint, so a seed round-trips its
chain. Entries approved before chains existed belong to no chain.

### One interface for producers

`core/memory.Provider` is everything a producer may ask a content memory, in two
methods: `Lookup` (what is approved for this content, at this point, verbatim or
adapted, with the edit kind against the entry's source) and `PriorVersion` (what
this block said before, under this governance). A provider that cannot answer
returns false rather than omitting the method. `memory/leverage.Provider` is the
one adapter from the `memory` package to that contract, and
`core/memory.NullProvider` answers nothing for a run with no corpus. A host
grants a corpus through one config key, `core/memory.ConfigKey`, to every tool
whose schema declares it: `recycle` requires a memory, and `translate` accepts
one and still runs without.

Below the provider, `memory.ContentMemory` takes a `*model.Block` rather than a
string, because the block carries the entity annotations and inline codes the
generalized and structural keys need. `LookupSegment` keys on one segment of a
segmentation overlay ([M-01](../multilingual/m-01-bilingual-interop.md)), and
`LookupText` on flattened text for entries a block form cannot reach. The
interface is in the
[matching note](../../implementation/context/memory-matching-algorithm.md#the-lookup-interface).

### Fuzzy search is for a person

Similarity search remains for a person who asks: `kapi memory lookup` and
`kapi memory search`, and the memory panels of the interfaces. It scores
candidates by Levenshtein distance over the derived keys, with candidates
retrieved through a trigram index rather than a table scan, and returns them
ranked for the person to read. A separate full-text index with relevance
ranking backs keyword search. Retrieval and scoring are in the
[matching note](../../implementation/context/memory-matching-algorithm.md#fuzzy-candidate-retrieval).

### Entity adaptation

A generalized match carries adaptations that substitute the block's entity
values into the stored target, paired type by type in source order. An entity is
adapted only where the stored target holds it unambiguously: as its placeholder
run, or as the one whole-word occurrence of its value. The recycle step applies
the adaptations, so the filled target holds the block's own values.

### The memory is state, not source

The content memory is accumulated machine memory, not authored content. Unlike
the terms store ([C-08](c-08-terms.md)), whose decisions are kept as source, the
memory is **state** and stays out of version control:

- Its home is the memory tables of the project's store in the user's workspace
  ([C-03](c-03-context-store-and-graph.md)). A CI runner starts empty and reads
  the project's bundles in with `kapi store import` when reuse matters. A shared
  backend serves a team that needs one accumulating store; the `memory/schema`
  package declares the tables once, in a second SQL dialect beside SQLite's.
- It is **additive**: each pass imports pairs from the translations it reads,
  so it needs no locking and tolerates last-write-wins.
- A project holds many memory bundles, one per content surface, under
  `.kapi/memory/*.memory.json`. The suffix identifies a bundle, and an import
  reads every bundle in the directory.

### Absorbing the committed translations

A run imports source and target pairs from the working tree. Each collection's
per-locale target is paired with its source through the collection's own binding
and absorbed as pairs. Content digests skip unchanged inputs, which is also what
keeps a pulled decision or an approval from being overwritten by an unchanged
file. A run stamps the targets it writes, so it never reads its own output back
as a person's work.

A pair whose target lacks its source's inline codes is refused. A source the
record answers in more than one way keeps one entry per answer, under the point
that approved it, and each contested source is named in the report with its
answers and their points. Because the absorber's entries are reproducible from
the committed translations, an entry minted under an older identity is
re-learned rather than migrated, and an entry the pass re-asserts unchanged
keeps its recorded instants. The procedure is in the
[matching note](../../implementation/context/memory-matching-algorithm.md#absorbing-the-committed-translations).

### Interchange

The memory imports and exports TMX, mapping `<ph>` to a placeholder run and
`<bpt>`/`<ept>` to the halves of a paired code. A plain-text import produces
single-run variants that match on the plain key only. Entries must keep inline
markup as code runs; `kapi memory import` warns when variants disagree on their
markup-token sets.

## Consequences

- Automatic reuse writes a target only when the words are the same as an
  approved source's, so no fill carries the translation of a changed meaning.
- A substantive edit reaches the AI with the block's own approved history, and
  only under the governance it was approved under.
- Fuzzy search costs nothing in an automatic loop; it runs when a person asks.
- One source string can carry a different reviewed answer per collection, and a
  rebuild reproduces the wording it started from.
- Inline codes and entities survive storage, and generalized matching turns
  entity variation into an exact match.
- Every producer uses one contract, so no tool reaches the corpus by a side
  channel.

## See also

- [C-02: Coordinates and governance](c-02-coordinates-and-governance.md): the
  point an approval names.
- [C-04: Block state and the decision record](c-04-block-state-and-decisions.md):
  the state this store is not, and the absorber that teaches it.
- [C-05: Freshness](c-05-freshness.md): the fingerprint a prior version is gated
  on.
- [C-08: Terms](c-08-terms.md): term rules a fill is held to, and the
  source-versus-state contrast.
- [F-02: Content model](../foundations/f-02-content-model.md): runs, inline codes
  and entity annotations.
- [Content memory matching](../../implementation/context/memory-matching-algorithm.md):
  the entry, the keys, the tiers, retrieval, absorption and TMX mapping.

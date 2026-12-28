---
sidebar_position: 3
title: "Content Memory Matching Algorithm"
description: The entry, the derived matching keys (plain, structural, generalized, cosmetic), the exact tiers and the point rules, automatic reuse, fuzzy search, the version chain, absorption and TMX mapping in the memory package.
architecture: ../../architecture/context/content-memory.md
keywords: [content memory matching, cosmetic key, fuzzy match, memory, plain key, structural key, generalized key, version chain, implementation note, neokapi]
---

# Content Memory Matching Algorithm

Implements [Content memory](../../architecture/context/content-memory.md).

The content memory derives matching keys from each entry, matches in tiers, and
keeps a version chain per block.

## The entry {#the-entry}

```go
type Entry struct {
    ID          string
    ProjectID   string
    Variants    map[model.LocaleID][]model.Run // peer language variants
    HintSrcLang model.LocaleID                 // the locale the author treated as canonical
    Entities    []EntityMapping
    Properties  map[string]string
    Origins     []Origin                       // each carries a ContextFingerprint
    Note        string
    Point       string                         // where this answer was approved
    Unit        string                         // the block this answer was approved for
    Decisions   []Decision                     // the review history, oldest first
    CreatedAt   time.Time
    UpdatedAt   time.Time
}
```

`HintSrcLang` is used for display and entity direction only. An entity mapping
records a typed entity across every variant with its per-locale value and
position. Each `Origin` has a `ContextFingerprint`: the governing context at the
time the translation was produced. It is empty for an import, a seed, or a
producer that ran without governance. `TargetKind` is the target's
`model.Origin.Kind` (`human`, `agent`, `memory`, `mt` or `ai`) and `ItemPath`
the file the block was in. A server approval takes the kind from the stored
translation's origin; the local absorber takes it from the target's origin or,
when the file has none, from the flow's write in the block history. Both are
empty when the writer did not have them.

`Locale`, `ProjectID`, `Point` and `Unit` show what the origin applies to: the
language, the project whose approval it records, where that project had the text,
and the text's history key. A server approval writes one origin for each text, and
has the unit in its `Key`. The absorber writes one for each file and language, with
no `Unit`, because it applies to every text of the file that has the pair.
`Source`, `Key`, `Locale` and `ProjectID` identify an origin (`Origin.Records`), so
a writer that comes back replaces its own.

An origin written before these fields existed is read by the verdict it records,
where the review history has its person and its time. Otherwise it counts for a
language only on an entry that has no other, for a project only when the entry
and its history contain no other, and for any text. At that time an entry had
one approval origin for a unit and a language, whoever approved after, so a
rejection on that unit removes such an origin once the pair has no approval from
another project there (`Entry.ApprovedElsewhere`).

**Review history.** Each `Decision` contains the locale, the action (`approved`
or `rejected`), who decided and when, the note, the sorted reason codes, the
unit, the item path and the project. Both stores keep the history in
`memory_entry_decisions`, keyed by entry id with no foreign key to the entry,
and implement `memory.DecisionHistory`: `RecordDecision` appends, and
`Decisions` reads it whether or not the entry still exists. The instant is kept
in UTC to the microsecond (`memory.DecisionTime`), so a decision is the same
row in SQLite and PostgreSQL.

Each row has `pair_hash`, the hash of the two locales and the source and
target runs in their canonical form (`memory.PairHash` over
`model.CanonicalRunsJSON`, the form a revision is taken over). An inline
code's data and every plural or select branch count, so a pair that differs
only there has a hash of its own.
`GetEntry` and `Entries` attach only the rows whose hash matches the pair the
entry has now (`memory.MatchingDecisions`), so an entry written under another
pair's id inherits none of that pair's decisions. Lookups attach no history,
so the matcher pays nothing for it.

`RecordDecision` is the server's review path and the only writer of unmarked
rows. A decision that arrives with an entry write (a bundle, a push, an
import) is recorded through `memory.ImportedDecisions`: bound to the pair in
the write, with `imported` set. Its decider and time stay as the writer sent
them. A decision whose `pairHash` is that of another pair is dropped, and one
without a `pairHash` is bound to the pair written. A KMB bundle contains each
decision's `pairHash`, and `kapi apply` writes a corrected pair without the
history of the wording it replaces.

`recorded_by` is the authenticated user whose request wrote the row, kept apart
from the decider in the decision. It comes from the request context
(`memory.WithRecorder`), never from a payload: the push sets the pushing user,
and the review endpoint sets the member reviewing. A write whose context
contains nobody records it empty. The primary key (entry, pair,
locale, unit, action, decider, instant, import mark) makes a repeated delivery
a no-op and keeps an imported row from replacing or blocking the server's own
record.

Server promotion (`PromoteDecisionsToMemory`) records an approval or a
rejection once its revision matches the stored translation, before it promotes
or evicts the pair. It takes the ledger's record after the write, and the
row's time is the record's `VerdictAt`, or the server's clock when the ledger
has none, and the approval origin's `Reference` is the same time; the time in a
payload is never stored. The push's review gate gives a re-sent verdict the
ledger's decider, time, note, reasons, agent host and governing fingerprint
(`withLedgerAttribution`), and the push passes `RecordHistoryFor` with
the verdicts it gave, so a re-sent one promotes without a history row. The local absorber records no history: a local project's
decisions are already in its own decision record.

**Copies.** The in-memory store takes ownership of an entry when you write it,
and each read returns an independent copy of the entry and its metadata. The
store, the review editor and recycling jobs copy nested inline content with
`model.CloneRuns`, so editing a returned variant changes neither the stored text
nor its lookup keys.

**One translation, one entry.** The record absorber reads a pair from a
committed target file and creates the entry (`record:<hash>`). If a merge or a
delivery later writes the same source and target, it adds a `merge` origin to
the entry that contains the pair. A merge creates its own entry
(`merge:<batch>:<hash>`) only for a pair that is not in the store. A store
written before this rule may contain both entries for one pair. The lookup
returns them as one result, and resetting the store removes the second.

**Locales.** Every variant key, entity value key and lookup locale is stored in
canonical BCP-47 form (`locale.Normalize`), in the same write and the same
statement that normalize the text. The id that `kapi apply` creates for a
correction, `apply:<source>:<target>:<hash>`, contains both locales in that
form. A store written before locale normalization may contain rows under
another spelling. No lookup finds those rows, so `kapi status` and `kapi up`
report them and give the rebuild command.

## Derived matching keys {#derived-matching-keys}

Each variant stores its runs ([the content model](../../architecture/foundations/content-model.md)). Matching representations are derived from
those runs at storage time and indexed. The `memory` package computes them with
the projection helpers in `core/model`:

- **plain**: `model.FlattenRuns(runs)` (normalized via `NormalizeText`). Keeps
  `Text` runs verbatim, renders `Ph` placeholders as `\{equiv\}` and `Sub` runs
  as `[equiv]`, emits paired-code (`PcOpen`/`PcClose`) inner content but not the
  wrappers, and takes the 'other' branch of plural/select constructs (or the
  first form if 'other' is absent).
- **structural**: `model.RunsStructuralText(runs)`. Renders inline-code runs as
  positional placeholders: `PcOpen` as `\{1\}`, `PcClose` as `\{/1\}`, and `Ph`
  as `\{1/\}`.
- **generalized**: `model.RunsGeneralizedText(runs)`. Renders entity `Ph` runs
  (whose `Type` is an entity type) as typed placeholders (`\{PERSON\}`,
  `\{PRODUCT\}`) and other inline-code runs as in the structural key.
- **cosmetic**: `edit.WordsKey` over the plain key, the edit classifier's
  comparable form as one string. Punctuation, case and spacing drop out.
  Placeholder-shaped text (`\{\{x\}\}`, `\{x\}`, `$\{x\}`, `$x`, `%s`, `%1$s`,
  `/:id`, `<tag>`) is a token of its own, while braces around words (an ICU
  plural branch) stay text. The stored key has a version prefix, so a change
  to the word rules recomputes keys from an older version. The server store
  keeps it in `tm_variants.cosmetic_key` with an index. The column is filled on
  write and backfilled in the background after the store opens. A row without
  its key only misses the cosmetic rung until the key is filled.

Every key passes through `NormalizeText()`, which applies Unicode NFC
normalization (`golang.org/x/text/unicode/norm`) before whitespace
normalization. This covers Arabic tashkeel as separate or combined characters,
Hangul jamo against composed syllables, and accented Latin composed two ways.

## The exact tiers and the point rules {#the-exact-tiers-and-the-point-rules}

The exact tiers, in order of reuse:

1. generalized exact: score 1.0 (entities differ, structure identical)
2. structural exact: score 1.0 (inline codes match exactly)
3. plain exact: score 1.0 only when the structural key also matches;
   text-only equality across differing inline-code structure caps at
   `ScoreNearExact` (0.99, tag-mismatch penalty)

After the exact tiers, if several full-score matches have *differing* target
texts, the place where each translation was approved selects one.
`LookupOptions.Point` is the caller's point. Each entry stores the point where
its translation was approved (`Entry.Point`, the `point` column on
`tm_entries`, SQLite migration v4). `memory.NewPoint(profile, channel, collection)`
renders a point with a unit separator between rungs. `memory.PointDistance`
compares two points as a prefix walk. The distance is 0 when they have the same
collection, 1 when they share a channel, 2 when they share only a profile, and
maximal when they share nothing. The nearest match keeps score 1.0, and the
others are demoted to `ScoreNearExact`. A tie (two
approvals at one point, or two equally far) goes to the smaller target text
(`memory.NearerAnswer`).

When the caller passes no point, no match is selected. Every full-score match
is demoted to `ScoreNearExact` with `Match.Ambiguous` set. Exact-only consumers
(extract pre-fill, a full-score recycle) therefore skip these matches, and do
not pick one by storage order. Identical targets are not ambiguous. Results order deterministically by (score
desc, match-type priority, entry ID).

## Automatic reuse {#automatic-reuse}

An automatic fill checks one thing in the corpus, locally and on a server: whether this
source, in these words, was approved before. `LookupOptions.ExactOrCosmetic`
selects this check. `TieredLookup` then keeps every exact-tier match. Its only
other candidates are the entries whose source has the query's cosmetic key
(`CandidateSource.Cosmetic`). These are scored like fuzzy candidates and kept at
any score. It runs no trigram query. A store without a cosmetic index narrows its
fuzzy pool to the entries with the same key instead.

The SQLite store keeps the key in `tm_variants.cosmetic_key`, indexed with the
locale (migration 7) and filled for older variants by migration 8. The
in-memory store computes it beside its other keys. The server's PostgreSQL
store has its own versioned column. Its recycle pass and run estimate
read every pending block of a run in one query per exact key column, plus one
query for the cosmetic key.

`memory.ReuseFor` takes the best match whose target contains the source's text
placeholders (`memory.SameTextPlaceholders`) and can take the source's inline
codes. `edit.WithCodesOf` writes them: it pairs the codes of the source, of the
entry's source and of its target by id and type, and puts the source's own code
in each place of the target. When the source and the entry's source have the
same codes, an address the target changed is kept if the code's own data writes
it once, as a Markdown link does. It must contain no character that some format
escapes or ends an address with (a quote, a bracket, a space, an ampersand), and
an edit must be allowed to write it (`change.RunsCodeURL`). An Office link
refers to its address by a number of its own file, so it always takes the
source's code. Of several exact matches, one approved with the codes of the
source comes first. One that takes over other codes scores 0.99 at most.

`memory/leverage.Provider` looks up a block with `ReuseFor`, and reports a match
whose codes do not pair up as `Unfit`, which is recorded and never filled. A
text request contains no codes, and `memory.FirstReusable` matches it by its
text placeholders. The provider reports the edit kind on the match: `None` for
an exact tier, `Cosmetic` otherwise. The `recycle` tool fills based on the kind
alone, on its block, flattened-text and segment paths. It fills nothing that its
provider did not classify. Extract's pre-fill, the `kapi up` plan and the review
history (`review.ApprovedFor`) use `ReuseFor` too. The matches the server's
editor lists get their codes from `WithCodesOf`. A block with no exact or cosmetic match goes
to the drafter, which requests its prior version. A `kapi up` run that keeps its
drafts apart until delivery reads the prior version, the decisions and the
rejected wording from the translation outside those drafts
(`App.deliveredUnits`). So each pass makes the same request for a text, and the
second pass uses the draft that the first one stored.

### Codes of a stored translation {#codes-of-a-stored-translation}

A draft in the block store is an overlay on its block, and it is found by the
words of the block. `TargetOverlay.SourceCodes` contains the codes of the
source the draft was made from. `TargetOverlay.For(block)` returns the draft
for the block as it was read now. It writes the block's own codes
(`edit.WithCodesOf`), and turns an approved draft whose codes changed into a
draft for review. A draft stored without the codes of its source is used only
when its codes have the same content as the block's (`edit.OwnCodes`).
`kapi merge`, the pre-fill of `kapi extract` and a run's lookup of stored
drafts read through `For`. `kapi pull` writes no code the server sent ([push
and pull](../../architecture/server/push-and-pull.md)).

### Entries for texts with other links {#entries-for-texts-with-other-links}

`edit.CodesKey` returns what the codes of a text contain: where its links lead,
its images with their descriptions, its variables. It is empty for a text
without such codes.

The server's ID of a promoted entry (`tmseed-`) is a hash of the two languages
and the two texts. For a pair with a code key, the ID also covers the keys of
both texts. An entry promoted before the keys were part of the ID stays under
the ID of its words, and so does its review history. It applies to the pair
whose links it has. A rejection withdraws the approval from both IDs.

An entry learned from the committed translations (`record:`) is identified by its
source text and its point. `recordPair.set` writes each translation with the
codes of the source in the entry. The text of the record that has these codes
gives the translation where there is one.

## Entity Adaptation {#entity-adaptation}

When a generalized match is found, the match result contains adaptation
information. It is used to substitute entity values from the current source into
the stored target:

```go
type Match struct {
    Entry             Entry
    Score             float64 // 0.0-1.0 (1.0 = exact match, text AND structure)
    MatchType         MatchType
    ProjectID         string // provenance: project ID of the matched entry
    Ambiguous         bool   // an exact match demoted because no point was named
    EntityAdaptations []EntityAdaptation
}
```

`memory.ComputeEntityAdaptations` pairs the entry's entities with the entities
that the block's entity overlay locates (`memory.ExtractEntityAnnotations`, or
`ExtractSegmentEntityAnnotations` for a segment's lookup). It pairs them type by
type and in text order:

- the block's entities in the order their spans start, with a span inside a
  plural or select placed at the run that contains it;
- the entry's entities in the order of each placeholder (else its value) in the
  source variant, whatever order the store returns them in.

An adaptation is kept only when `memory.LocateEntity` finds the entity in the
stored target: placeholder runs with its id, or else exactly one occurrence of
the stored value with no letter, digit or mark joined to either end.
`memory.AdaptEntities` substitutes at that location. It locates every
adaptation in the target as stored, so one substitution never affects the next.
A placeholder takes the new value as its data.

## The lookup interface {#the-lookup-interface}

```go
type ContentMemory interface {
    Add(ctx context.Context, entry Entry) error
    Lookup(ctx context.Context, source *model.Block, sourceLocale, targetLocale model.LocaleID,
        opts LookupOptions) ([]Match, error)
    LookupSegment(ctx context.Context, source *model.Block, segmentIdx int,
        sourceLocale, targetLocale model.LocaleID, opts LookupOptions) ([]Match, error)
    LookupText(ctx context.Context, source string, sourceLocale, targetLocale model.LocaleID,
        opts LookupOptions) ([]Match, error)
    Delete(ctx context.Context, id string) error
    Count(ctx context.Context) (int, error)
    Close() error
}
```

`Lookup` keys on the block's whole content, the verbatim case when no
segmentation overlay is present. `LookupSegment` keys on a single segment span
for sentence-level leverage. `LookupText` is the flattened form, for entries that the
block form cannot find. A producer uses it after the block form finds nothing.
A store that keeps version chains also implements `VersionReader`.

## Version chains {#version-chains}

An entry has `Unit` (the `unit` column on `tm_entries`, SQLite migration v5). On
the server it is the stored block's history key (`model.Block.ChainKey`, its
durable `Key`), written with the item's collection point when an approval is
promoted into the memory. In a project on disk it is the text's name in its file,
which a text of another file can have too, so it only narrows a search
([below](#versions-in-a-project)). It is empty for a seed, an import, or an
entry written before the column existed, and is never backfilled.

`memory.VersionReader` is the optional capability of returning a block's prior
translations. Both the in-memory and the SQLite backends implement it:

```go
type VersionQuery struct {
    Unit    string // required
    Point   string // narrow to one point; empty = every point the block has sat at
    Project string // one project's answers, and those that name none; empty = every project's
    Locale  model.LocaleID // the answers in one language; empty = every language's
    Limit   int    // newest first; zero = DefaultVersionLimit (10)
}

type Version struct {
    Entry              Entry
    ContextFingerprint string // what it was approved under, in the language and project asked for; empty if ungoverned
}

Versions(ctx, q VersionQuery, excludeID string) ([]Version, error)
```

`Locale` is applied before `Limit`. The server writes an entry for each language
pair, and kapi's absorber one for each source and point with every language it
has there, so the newest entry of a unit can have no text in the requested
language.

An entry records the project and the unit whose approval made it. Another
approval of the same pair shares the entry, whether another project gave it or
the same one on another unit. With `Project`, the result contains the languages
whose last verdict by that project in the review history approves the requested
unit, dated by that approval. So a chain contains an entry of another unit when
the history has an approval of this one: SQLite and PostgreSQL select by the
unit on `tm_entries` and by the project and the unit on
`memory_entry_decisions`. A language that is not in the history counts for the
entry's own project and unit only, as approved before the history was kept. An
imported decision does not count. The fingerprint and the point are those the
unit's own origin recorded, so a draft with the point where its project has the
text finds it, and what was written on the entry about another text is left
out.

Without `Project` the history is not read, and the chain contains the entries
of the unit.

`review.PriorVersionOf` passes over an answer that is the block's current source
and translation: once a text is approved, it is the newest answer of its own
chain, and what a reviewer reads is the one before it.

`Version.GovernedBy(fingerprint)` is true only when both fingerprints are
non-empty and equal. `memory/leverage.PriorVersionFor` walks the chain with
`Limit: 1`, applies that gate, and returns the source and target texts of the
prior translation, or nothing.

### Versions in a project {#versions-in-a-project}

`host/textversions.go` provides this for a project on disk: for a run
(`recordedMemory`, a `Provider` over the project's memory), for the review pane
and for the `previous_versions` shelf of the context graph.

1. The document is read as coverage reads it
   ([Following a text](decision-ledger.md#following-a-text)). So the text has the
   decision and the write that are its own, whatever its name was.
2. `said` lists the translation in the file, with the source in its record, and
   the ones before it. Each write contains the translation it replaced
   (`Before`). A rejected translation is left out.
3. In a format with a key for each text, the writes are those under the text's
   own key. In a format that counts its texts, the list ends at a translation that
   the record gives to texts with different sources (`ofOneText`).
4. `worded` takes the words from the memory. It requests the entries with the
   translation in the file, then for those with the name the text had. The entry
   must have the source and the translation at the revisions of the record.

The previous wording is there when a run or Kapi Desktop read the project between
the translation and the change of the source. A sentence that two files share has
one entry, under the name it had in the first. The other file finds it only while
it still contains the translation.

A `textVersions` serves one run or one request. It reads each document, each
translation's writes and each result of the memory once, so a run with many
changed texts does the work of one pass over the document.

### The contract for producers {#producer-contract}

The producer-facing contract is `core/memory.Provider` (`Lookup(ctx, Request)`
and `PriorVersion(ctx, VersionRequest)`), implemented by
`memory/leverage.Provider` over any `memory.ContentMemory`. A store that does not
implement `VersionReader` returns false from `PriorVersion`, and so does one for
a block without a history key. The request also has the block's key
in its file (`UnitKey`), for a provider that has a project's record. The translate
tool caches one result per file and block for a run, because a run has one point
and one governing fingerprint.

The `.kmb` bundle contains `point`, `unit`, each origin's `contextFp`,
`targetKind`, `itemPath`, `locale`, `projectId`, `point` and `unit`, and each
entry's `decisions`. The fields are additions within schema version 1.0: a
reader without support for one ignores it, and leaves it out of a bundle it
writes. Compiling a bundle into the store also writes each entry's fingerprint
onto the record row for the entry's unit, when that row has no fingerprint and
is about that translation. The absorber that runs after the compile then finds
the fingerprint there.

## Absorbing the committed translations {#absorbing-the-committed-translations}

A run imports source and target pairs from the working tree, using content
digests to skip writes for unchanged inputs. The report lists pairs seen,
documents read, pairs learned, pairs reconciled, pairs contested and pairs
rejected. The digest controls what is applied again: only an artifact whose
bytes changed.

The absorber writes `Unit` and the fingerprint as it adds a committed target.
The fingerprint is read from the target's own stamp where the format keeps one,
and otherwise from the decision record for the unit and locale. That is the
context in which the decider approved the unit, or the producer's stamp that the
loop recorded when it wrote the target. The translations of a JSON catalog or a
`.properties` file get their fingerprint this way.

An entry written under an older identity is added again instead of migrated.
The pass drops the stamps that would let it skip a document and reads the record
again. Afterwards it deletes the entries it had created that the current
identity does not create. Entries imported from other sources are kept. The
deletion comes after the pass. An entry written again with the same identity and
wording therefore stays unchanged, including its three recorded instants: when
this store first stored it, when it last changed, and when each origin was
added. A snapshot and a bundle include those instants. A clean clone that reads
one and then adds the same pairs again keeps the donor's instants. Two
snapshots of an unchanged project are byte-identical whatever the current time.

A bundle read by `kapi store import` is written to the same tables through the
same importer. A project seeded from bundles and a project built from its own
translations therefore contain entries of the same shape.

## Fuzzy Candidate Retrieval {#fuzzy-candidate-retrieval}

Fuzzy search is for a person's lookup (`kapi memory lookup --min-score`, the
memory panels). Generalized, structural and plain fuzzy matching score
Levenshtein distance on the corresponding keys, with a boost for entries from the
same project. Trigram candidate retrieval reduces 100K entries to about 200
candidates before scoring; scoring every entry in a locale pair would be a full
table scan.

### SQLite: FTS5 Trigram Tokenizer {#sqlite-fts5-trigram-tokenizer}

Two FTS5 virtual tables backed by the `tm_variants` table, kept in sync on write:

- **`tm_variant_trigram`**: `tokenize='trigram'` on `plain`, `struct_key`, `general_key`. Used for fuzzy candidate retrieval.
- **`tm_variant_search`**: word tokenizer via `storage.FTSWordTokenizer` on `text`. Resolves to `icu` under cgo builds and `unicode61` under the default pure-Go (modernc, no-cgo) and wasm builds; the ICU tokenizer is a cgo-only FTS5 extension. Used for ranked UI search (FTS5 BM25).

These are not external-content FTS tables, so no SQL triggers are wired: the
index is kept in sync explicitly on each upsert and delete, with set-based
rebuild functions for bulk imports.

`BuildTrigramQuery()` constructs the FTS5 MATCH expression:

- **Multi-word text** (Latin, etc.): OR of individual words ≥3 chars as quoted substrings.
- **Single word / CJK**: Overlapping 4-character windows sampled at even intervals (max 6 windows).

Falls back to length-based pre-filtering (`LENGTH(plain) BETWEEN min AND max`) if FTS5 trigram is unavailable at runtime.

### A second SQL dialect {#a-second-sql-dialect}

The `memory/schema` package declares the tables once and emits them in two
dialects. Beside the SQLite definitions it contains a second SQL dialect. In
that dialect, the equivalents of the FTS tables are `pg_trgm` GIN indexes on `plain`,
`struct_key` and `general_key` and a generated `search_tsv` column with a GIN
index. The framework ships only the SQLite backend. A wider backend built on
the second dialect runs the same fuzzy scoring in Go over the candidates that
its indexes retrieve.

### Performance {#performance}

| Dataset      | Full scan          | Trigram + Levenshtein         |
| ------------ | ------------------ | ----------------------------- |
| 1K entries   | ~5ms               | ~2ms                          |
| 10K entries  | ~50ms              | ~5ms                          |
| 100K entries | ~500ms+            | ~10-15ms                      |

## Storage Backends {#storage-backends}

1. **In-memory**: fast, ephemeral; for session-scoped leverage during batch processing.
2. **SQLite** (via `modernc.org/sqlite`): persistent; matching keys are pre-computed and indexed. FTS5 trigram indexes for fuzzy candidate retrieval; FTS5 word tokenizer for ranked UI search. Pure Go with no CGo dependencies in the default build.

Exact matching on every key is an indexed lookup, fast even for large memories.

## TMX element mapping {#tmx-element-mapping}

The import/export layer maps between inline-code runs and TMX inline elements:

| Run       | TMX Element |
| --------- | ----------- |
| `Ph`      | `<ph>`      |
| `PcOpen`  | `<bpt>`     |
| `PcClose` | `<ept>`     |

Entity metadata is stored as `<prop>` elements on the TMX `<tu>`. A TMX file that contains only plain text (no inline codes) imports as `Text`-only run sequences with no entity mappings. Those entries take part in plain matching only.

## Code map {#code-map}

This table lists where the parts of [Content memory](/contribute/architecture/context/content-memory)
are in the code. The store is the `memory/` package.

| Concept | Code |
| --- | --- |
| The entry's point, unit and fingerprint | `Point`, `Entry.Unit` and each origin's `ContextFingerprint` |
| How an approved target was made, and its file | each origin's `TargetKind` and `ItemPath`; columns `target_kind` and `item_path` on `tm_entry_origins` |
| The language, project, point and text an origin applies to | each origin's `Locale`, `ProjectID`, `Point` and `Unit`; columns `locale`, `project_id`, `point` and `unit` on `tm_entry_origins` |
| A pair's review history | `Entry.Decisions`, `memory.DecisionHistory`; table `memory_entry_decisions` |
| The cosmetic key | `edit.WordsKey` in the edit classifier, `core/edit` |
| A block's history key | `model.Block.ChainKey` |
| A version chain | `memory.VersionReader.Versions` |
| The gated prior version | `memory/leverage.PriorVersionFor` |
| The versions of a text in a project | `host/textversions.go` |
| The producer interface | `core/memory.Provider`, with `Lookup` and `PriorVersion`; `memory/leverage.Provider` adapts the `memory` package to it; `core/memory.NullProvider` returns nothing |
| Granting a corpus to a tool | the config key `core/memory.ConfigKey` (`memory`) |
| The store interface below the provider | `memory.ContentMemory`, taking a `*model.Block`, with `LookupSegment` and `LookupText` |
| The shared backend's tables | `memory/schema` |

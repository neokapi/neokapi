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
    CreatedAt   time.Time
    UpdatedAt   time.Time
}
```

`HintSrcLang` is used for display and entity direction only. An entity mapping
records a typed entity across every variant with its per-locale value and
position. Each `Origin` carries a `ContextFingerprint`, the governing context
when that answer was produced; it is empty for an import, a seed, or a producer
that ran ungoverned.

**Copies.** The in-memory store takes ownership of an entry when you write it,
and each read returns an independent copy of the entry and its metadata. The
store, the review editor and recycling jobs copy nested inline content with
`model.CloneRuns`, so editing a returned variant changes neither the stored text
nor its lookup keys.

**One translation, one entry.** The record absorber learns a pair from a
committed target file and creates the entry (`record:<hash>`). A merge or a
delivery that writes the same source and target afterwards adds a `merge` origin
to the entry that holds the pair. A merge mints its own entry
(`merge:<batch>:<hash>`) only for a pair the store does not hold. A store
written before this rule may hold both entries for one pair; the lookup returns
them as one result, and resetting the store removes the second.

**Locales.** Every variant key, entity value key and lookup locale is held in
canonical BCP-47 form (`locale.Normalize`), on the same write and the same
statement that normalize the text. The id `kapi apply` mints for a correction,
`apply:<source>:<target>:<hash>`, embeds both locales in that form. A store
written before the locale was normalized may hold rows under another spelling;
`kapi status` and `kapi up` report them and name the rebuild, because no lookup
finds them again.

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
  plural branch) stay text. The stored key carries a version prefix, so a change
  to the word rules recomputes keys from an older version. The server store
  keeps it in `tm_variants.cosmetic_key` with an index, filled on write and
  backfilled in the background after the store opens; a row without its key
  only misses the cosmetic rung until it is filled.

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

After the exact tiers, several full-score matches with *differing* target texts
are settled by where each answer was approved. `LookupOptions.Point` names the
point the caller asks from; each entry carries the point its answer was approved
at (`Entry.Point`, the `point` column on `tm_entries`, SQLite migration v4).
`memory.NewPoint(profile, channel, collection)` renders a point with a unit
separator between rungs. `memory.PointDistance` compares two points as a prefix
walk: 0 apart when they name the same collection, 1 when they share a channel, 2
when they share only a profile, and maximal when they share nothing. The nearest
answer keeps score 1.0 and the rest demote to `ScoreNearExact`. A tie (two
approvals at one point, or two equally far) goes to the smaller target text
(`memory.NearerAnswer`).

A caller that names no point settles nothing: every full-score match demotes to
`ScoreNearExact` with `Match.Ambiguous` set, so exact-only consumers (extract
pre-fill, a full-score recycle) skip them rather than picking by storage order.
Identical targets are not ambiguous. Results order deterministically by (score
desc, match-type priority, entry ID).

## Automatic reuse {#automatic-reuse}

An automatic fill asks one question of the corpus, on every venue: has this
source, in these words, been approved before. `LookupOptions.ExactOrCosmetic`
asks it. `TieredLookup` then keeps every exact-tier answer and takes as its only
other candidates the entries whose source has the query's cosmetic key
(`CandidateSource.Cosmetic`), scored as fuzzy candidates are and kept at any
score. It runs no trigram query. A store without a cosmetic index narrows its
fuzzy pool to the entries with the same key instead.

The SQLite store keeps the key in `tm_variants.cosmetic_key`, indexed with the
locale (migration 7) and filled for older variants by migration 8. The
in-memory store computes it beside its other keys. The server's PostgreSQL
store keeps a versioned column of its own, and its recycle pass and
convergence estimate read every pending block of a run in one query per exact
key column plus one for the cosmetic key.

`memory.FirstReusable` takes the best answer whose target writes the source's
text placeholders (`memory.SameTextPlaceholders`). `memory/leverage.Provider`
uses both for every request, block or text, and reports the edit kind on the
match: `None` for an exact tier, `Cosmetic` otherwise. The `recycle` tool fills
on the kind alone, on its block, flattened-text and segment paths, and fills
nothing its provider did not classify. Extract's pre-fill and the `kapi up`
plan ask the same question. A block with no exact or cosmetic match goes to the
drafter, which asks for its prior version.

## Entity Adaptation {#entity-adaptation}

When a generalized match is found, the match result carries adaptation
information to substitute entity values from the current source into the stored
target:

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
the block's entity overlay locates (`memory.ExtractEntityAnnotations`, or
`ExtractSegmentEntityAnnotations` for a segment's lookup), type by type and in
text order: the block's in the order its spans start, a span inside a plural or
select at the run that holds it, and the entry's in the order its source variant
holds each placeholder (else its value), whatever order the store returns them
in. An adaptation is kept only when `memory.LocateEntity` finds the entity in the
stored target: placeholder runs with its id, or else exactly one occurrence of
the stored value with no letter, digit or mark joined to either end.
`memory.AdaptEntities` substitutes there, locating every adaptation in the
target as stored so one substitution never feeds the next; a placeholder takes
the new value as its data.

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
for sentence-level leverage. `LookupText` is the flattened form, for entries a
block form cannot reach; a producer uses it after the block form finds nothing.
A store that keeps version chains also implements `VersionReader`.

## Version chains {#version-chains}

An entry carries `Unit`, the block's history key (`model.Block.ChainKey`: the
block key, else its structural address, else its name; the `unit` column on
`tm_entries`, SQLite migration v5). It is empty for a seed, an import, or an
entry written before the column existed, and never backfilled. On the server,
promoting an approval into the memory files the entry under the stored block's
chain key and the item's collection point.

`memory.VersionReader` is the optional capability of returning a block's prior
answers; both the in-memory and the SQLite backends implement it:

```go
type VersionQuery struct {
    Unit  string // required
    Point string // narrow to one point; empty = every point the block has sat at
    Limit int    // newest first; zero = DefaultVersionLimit (10)
}

type Version struct {
    Entry              Entry
    ContextFingerprint string // from the entry's most recent origin; empty if ungoverned
}

Versions(ctx, q VersionQuery, excludeID string) ([]Version, error)
```

`Version.GovernedBy(fingerprint)` is true only when both fingerprints are
non-empty and equal. `memory/leverage.PriorVersionFor` walks the chain with
`Limit: 1`, applies that gate, and returns the source and target texts of the
prior answer, or nothing.

The producer-facing contract is `core/memory.Provider` (`Lookup(ctx, Request)`
and `PriorVersion(ctx, VersionRequest)`), implemented by
`memory/leverage.Provider` over any `memory.ContentMemory`. A store that does not
implement `VersionReader` answers `PriorVersion` with false. The translate tool
caches one answer per unit for a run, since a run has one point and one
governing fingerprint.

The `.kmb` bundle carries `point`, `unit` and each origin's `contextFp`.
Compiling a bundle into the store also writes each entry's fingerprint onto the
record row for the unit it answers, where the row holds none and is about that
translation, so the absorber that runs after the compile finds it there.

## Absorbing the committed translations {#absorbing-the-committed-translations}

A run imports source and target pairs from the working tree, using content
digests to skip writes for unchanged inputs. The report lists pairs seen,
documents read, pairs learned, pairs reconciled, pairs contested and pairs
refused. The digest determines what is applied again: only an artifact whose
bytes changed.

The absorber writes `Unit` and the fingerprint as it learns a committed target.
The fingerprint is read from the target's own stamp where the format keeps one,
and otherwise from the decision record for the unit and locale: the context the
decider approved the unit under, or the producer's stamp the loop recorded when
it wrote the target. This is where a JSON catalog's or a `.properties` file's
translations have it.

An entry written under an older identity is re-learned rather than migrated: the
pass drops the stamps that would let it skip a document, reads the record again,
and afterwards forgets the entries it had minted that the current identity does
not mint. Entries imported from other sources are kept. The forgetting comes
after the pass, so an entry re-asserted with the same identity and wording is
left as it is, down to its three recorded instants: when this store first held
it, when it last changed, and when each origin was added. Those instants travel
in a snapshot and in a bundle, so a clean clone that reads one and then
re-learns the same pairs keeps the donor's, and two snapshots of an unchanged
project are byte-identical whatever the current time.

A bundle read by `kapi store import` lands in the same tables through the same
importer, so a project seeded from bundles and one grown from its own
translations hold the same shape of entry.

## Fuzzy Candidate Retrieval {#fuzzy-candidate-retrieval}

Fuzzy search serves a person's lookup (`kapi memory lookup --min-score`, the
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
dialects. Beside the SQLite definitions it carries a second SQL dialect whose
equivalents of the FTS tables are `pg_trgm` GIN indexes on `plain`,
`struct_key` and `general_key` and a generated `search_tsv` column with a GIN
index. The framework ships only the SQLite backend; a wider backend built on
the second dialect runs the same fuzzy scoring in Go over the candidates its
indexes retrieve.

### Performance {#performance}

| Dataset      | Before (full scan) | After (trigram + Levenshtein) |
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

Entity metadata is carried as `<prop>` elements on the TMX `<tu>`. A TMX file carrying only plain text (no inline codes) imports as `Text`-only run sequences with no entity mappings; those entries participate in plain matching only.

## Code map {#code-map}

Where the parts of [Content memory](/contribute/architecture/context/content-memory)
are in the code. The store is the `memory/` package.

| Concept | Code |
| --- | --- |
| The entry's point, unit and fingerprint | `Point`, `Entry.Unit` and each origin's `ContextFingerprint` |
| The cosmetic key | `edit.WordsKey` in the edit classifier, `core/edit` |
| A block's history key | `model.Block.ChainKey` |
| A version chain | `memory.VersionReader.Versions` |
| The gated prior version | `memory/leverage.PriorVersionFor` |
| The producer interface | `core/memory.Provider`, with `Lookup` and `PriorVersion`; `memory/leverage.Provider` adapts the `memory` package to it; `core/memory.NullProvider` answers nothing |
| Granting a corpus to a tool | the config key `core/memory.ConfigKey` (`memory`) |
| The store interface below the provider | `memory.ContentMemory`, taking a `*model.Block`, with `LookupSegment` and `LookupText` |
| The shared backend's tables | `memory/schema` |

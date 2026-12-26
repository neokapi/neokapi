---
sidebar_position: 10
title: Content memory
description: "Content memory is neokapi's store of already settled content. It holds multilingual entries as Run sequences with inline markup, matches them in three tiers (plain, structural, and source-entity) so high-quality matches are returned first, and hands a block's previously approved translation to the translate step as governed reference."
keywords: [content memory, reuse, leverage, fuzzy matching, runs, inline markup, SQLite]
---

# Content memory

neokapi's **content memory** is implemented in the `memory/` package. It works with the
full content model: each entry holds multilingual variants as `Run` sequences
(text plus inline markup) and is matched in three tiers with entity-aware
adaptation. The same engine backs the `kapi memory` commands, the `recycle`
pipeline tool, the translate step's prior-version reuse, and the Go library.

In the CLI, content memory is the engine under `kapi exec recycle` (the
single-tool leverage pass) and under the first step of `kapi up`'s default flow,
which recycles from memory before any AI translation runs. See
[Understanding the CLI layers](/kapi/direct-execution-layer) for how the
single-tool, flow, and project-loop surfaces relate.

## Content-aware matching {#content-aware-matching}

Each entry is indexed under three keys, tried in order, so the highest-quality
match is returned first:

| Tier | Match type      | Normalizes                          | Example                                    |
| ---- | --------------- | ----------------------------------- | ------------------------------------------ |
| 1    | **Generalized** | Named entities → typed placeholders | "Welcome, John" → "Welcome, \{PERSON\}"    |
| 2    | **Structural**  | Inline markup → normalized codes    | "Click **here**" → "Click \{1\}here\{/1\}" |
| 3    | **Plain**       | Nothing (raw text)                  | Levenshtein fuzzy matching                 |

Each tier yields exact (100%) or fuzzy matches. When a generalized exact match
is found, entity values from the current source are adapted into the stored
target, so "Welcome, Bob" → "Bienvenue, Bob" adapts to "Welcome, Alice" →
"Bienvenue, Alice" at 100%. This ordering mirrors how a translator evaluates
matches: entity differences matter less than structural ones, which matter less
than textual changes.

The typed placeholders the generalized tier keys on (`{PERSON}`, `{PRODUCT}`, …)
come from entity detection, a fast local model or an LLM that recognizes the
named things in a block. Detection runs as part of preparing content, and the
same detection feeds [redaction](/framework/redaction), so one annotation pass
serves both.

## Storage backends {#storage-backends}

Two backends ship in the `memory/` package, both implementing the
`ContentMemory` interface with full tier support:

1. **In-memory** (`memory.NewInMemoryStore`): fast and ephemeral, used for
   session-scoped batch processing.
2. **SQLite** (`memory.NewSQLiteStore`): persistent file-based storage for CLI
   workflows.

The interface also accommodates server-side backends for multi-user
deployments with project scoping, streams, and workspace isolation. Fuzzy
matching uses Levenshtein edit distance with a configurable threshold (default
0.70); results are sorted by score and then by tier.

## CLI usage {#cli-usage}

### Resource location {#resource-location}

All `kapi memory` commands (except `list`) accept these mutually exclusive flags:

| Flag            | Resolves to                   | Example                    |
| --------------- | ----------------------------- | -------------------------- |
| `--name <n>`    | `~/.config/kapi/memory/<n>.db`    | `--name project-memory`    |
| `--local`       | `./memory.db` (current directory) | `--local`                  |
| `--file <path>` | Explicit file path            | `--file /shared/memory.db` |
| _(no flag)_     | Same as `--local`             |                            |

Databases are created on demand if they don't exist. `memory/` and `memory.db`
are the on-disk names for a named or loose content memory. `~/.config/kapi` is
the user config directory on Linux, and resolves to
`~/Library/Application Support/kapi` on macOS. `kapi config path` prints the
resolved location.

With no flag inside a project, the content memory is instead a set of tables in
the project's own store; see
[Memory & terms storage](/kapi/recipes/memory-and-terms-storage).

```bash
kapi memory import translations.memory.json --name project-memory
kapi memory export --name project-memory -o project.memory.json
kapi memory lookup "Welcome to our platform" --name project-memory -s en -t fr
kapi memory search "welcome" --name project-memory -s en
kapi memory stats --name project-memory
kapi memory list
```

## Pipeline integration {#pipeline-integration}

The `recycle` tool queries content memory for each Block's source segments and
fills the target from an approved answer for the same source, or for a
cosmetic edit of it: the same words, differing only in punctuation, case or
spacing. A cosmetic edit fills whatever it scores. An answer for different
words never fills, however high it scores; the translate step receives the
block's prior version as reference instead (below). An answer whose
placeholders differ from the source's is passed over.

The words are reused, and links and images are not. A filled translation leads
where the text it was filled into leads, whatever address the approved text had.
If a translation leads to another address on purpose, such as a page in its own
language, that address is reused only for a text with the same link as the
approved source.

A fill whose links or images differ from the approved text's is a draft that
waits for review. A sentence that your content repeats with other links is
therefore reviewed once for each of them.

The same holds when a stored translation is written into a file. If you correct
a link in the source after a translation was drafted or approved, `kapi merge`
writes the corrected link beside the approved words.

Every match recycle finds is recorded as an `AltTranslation` annotation
(matched source/target runs, score, match type), and a filled target is
committed with provenance (`Origin{Kind: "memory", Tool: "recycle"}`), its
score, and `draft` status, so you can audit every fill. A filled block skips AI
translation, reducing cost and latency.

**Segment-aware leverage.** When a block carries a multi-segment
[segmentation](/framework/segmentation) overlay (a prose paragraph split into
sentences), `recycle` looks up content memory **per sentence**. This recovers
leverage for multi-sentence blocks that would never match the sentence-keyed
memory as a single unit. A single-segment block (most UI strings) takes the
whole-block path unchanged.

`recycle` records the result for **audit**:

- Each matching sentence is attached as an `AltTranslation` annotation (matched
  source and target runs, score, match type), kept
  whether or not the block target is filled, so **partial** leverage (some
  sentences matched, some new) stays available to a reviewer or a later
  translation stage.
- The block records `tm-segment-matches` (e.g. `3/5`) for quick gating.
- The block target is filled only when **every** sentence matched and the
  segments are contiguous; when it is, the committed target carries
  provenance (`Origin{Kind: "memory", Tool: "recycle"}`), the roll-up `Score`,
  and `draft` status: a pre-fill waiting for review.

Run [segmentation](/framework/segmentation) before `recycle` to enable this.

```bash
kapi exec recycle input.html -o output.html --source-lang en --target-lang fr --memory project-memory
```

```yaml
steps:
  - tool: recycle
    config:
      fill_target: true # copy an exact match or a cosmetic edit into the target
      fill_if_target_is_empty: false # true leaves an existing translation alone
```

There is no score threshold to set. `kapi memory lookup` and `kapi memory
search` still rank by similarity, for a person reading the corpus.

## Governed prior-version reuse {#governed-prior-version-reuse}

Recycle matches by *source text*: the same sentence, or a cosmetic edit of it,
gets the same translation. The translate step also looks up by *block*: what
was the last approved translation of this block, before its source was
edited? That translation goes into the prompt as reference, so the model redrafts
from wording a person already accepted. In a project, kapi reads this from its
record of the file.

The read is gated on governance. A `VersionRequest` contains the block (the block's
identity across edits), the point the content sits at, the source and target
locales, and `GovernedBy`, the fingerprint of the voice guidance and term rules
about to reach the model. An answer approved under any other context is
withheld, because a translation accepted under a different voice or vocabulary
would mislead the model. The translate tool's `reuse`
setting (`prior`, the default, or `none`) turns the read on or off; the
`context:` setting is separate, because a prior version costs a corpus read
where a block's neighbours come free from the document in hand.

```go
v, ok := corpus.PriorVersion(ctx, memory.VersionRequest{
    Unit:       block.ChainKey(), // the durable key, empty when it has none
    UnitKey:    block.UnitKey(),  // the key in its file
    Point:      "kapimart/web",
    Source:     "en",
    Target:     "nb",
    GovernedBy: contextFingerprint,
})
```

## Go library {#go-library}

### Interface {#interface}

```go
type ContentMemory interface {
    Add(entry Entry) error
    Lookup(source *model.Block, sourceLocale, targetLocale model.LocaleID,
        opts LookupOptions) ([]Match, error)
    LookupText(source string, sourceLocale, targetLocale model.LocaleID,
        opts LookupOptions) ([]Match, error)
    Delete(id string) error
    Count() int
    Close() error
}
```

(Methods, and the TMX helpers below, take a `context.Context` as their first
argument in the real API; it is elided here for readability.)

`Lookup` takes a full `*model.Block` and uses its Run content (and entity
annotations) for tiered matching; `LookupText` takes a plain string and
performs plain-tier matching only. `LookupSegment` matches a single segment of
a block for sentence-level leverage. Both SQLite and in-memory backends also
implement `EntryProvider` (`Entries()`), which is how TMX export enumerates a
store, and offer paginated `SearchEntries(...)` for browsing.

### Key types {#key-types}

```go
type Entry struct {
    ID          string
    ProjectID   string
    Variants    map[model.LocaleID][]model.Run // peer language variants
    HintSrcLang model.LocaleID                 // locale the author treated as canonical
    Entities    []EntityMapping                // entity placeholders
    Properties  map[string]string
    Origins     []Origin
    Note        string
    CreatedAt   time.Time
    UpdatedAt   time.Time
}

type Match struct {
    Entry             Entry
    Score             float64 // 0.0-1.0
    MatchType         MatchType
    ProjectID         string             // provenance of the matched entry
    EntityAdaptations []EntityAdaptation // entity value substitutions
}

type LookupOptions struct {
    MinScore     float64      // minimum match score (default 0.7)
    MaxResults   int          // max results to return (default 10)
    MatchModes   []MatchMode  // which tiers to use (default: all)
    ProjectID    string       // project context for scoring boost
    ProjectScope ProjectScope // project filtering mode (default: all)
}
```

An entry is multilingual. Each language is a peer `Variants[locale]` Run
sequence, with no authoritative source at the persistence layer, and the caller
supplies the lookup direction. `MatchType` ranges from
`generalized-exact` (highest reuse) through `structural-exact`, `exact`, the
corresponding fuzzy variants, down to `fuzzy`. `Entry` helpers:
`Variant(locale)`, `VariantText(locale)`, `VariantStructural(locale)`,
`VariantGeneralized(locale)`. The `EntityAdaptations` field on a match lists
each substitution the stored target can take, and `memory.AdaptEntities`
applies them where the target holds each entity: its placeholder run, or the
one whole-word occurrence of its value.

### Example {#example}

```go
package main

import (
    "fmt"

    "github.com/neokapi/neokapi/core/model"
    "github.com/neokapi/neokapi/memory"
)

func main() {
    tm := memory.NewInMemoryStore()
    defer tm.Close()

    tm.Add(memory.Entry{
        ID: "e1",
        Variants: map[model.LocaleID][]model.Run{
            "en": {{Text: &model.TextRun{Text: "Welcome to our platform"}}},
            "fr": {{Text: &model.TextRun{Text: "Bienvenue sur notre plateforme"}}},
        },
        HintSrcLang: "en",
    })

    block := model.NewBlock("b1", "Welcome to our platform")
    matches, err := tm.Lookup(block, "en", "fr", memory.DefaultLookupOptions())
    if err != nil {
        panic(err)
    }
    for _, m := range matches {
        fmt.Printf("Score: %.0f%% Type: %s Target: %s\n",
            m.Score*100, m.MatchType, m.Entry.VariantText("fr"))
    }
}
```

### TMX import / export {#tmx-import--export}

```go
// A bilingual import chooses each unit's source language: the explicit one
// when given, else the store's when the unit holds it, else the language the
// unit or the file declares. Units it cannot use are counted by reason.
// ImportTMXLocalePairs keeps an arbitrary set of locales, and an empty set
// keeps every <tuv> present.
counts, err := memory.ImportTMXWithRule(ctx, tm, reader,
    memory.SourceRule{Store: "en", Target: "fr"},
    memory.ImportTMXOptions{OriginKey: "corpus.tmx"})

// ExportTMX emits one <tu> per entry with a <tuv> per selected locale; an
// empty locale list keeps every variant present.
err = memory.ExportTMX(tm, writer, []model.LocaleID{"en", "fr"})
```

Import requires a backend that supports import sessions, that is, one
implementing the persistent `Store` interface. Region tags are never folded: a
unit read in `en-US` is stored as `en-US`, and a lookup in `en-GB` does not
match it.

## Content memory and terminology {#content-memory-and-terminology}

Content memory and [terminology](/framework/terminology) are separate systems
with different data shapes: memory stores segment pairs, terminology stores
multi-locale concepts. Both write to the `Block` annotation system, so any
downstream tool or editor can read both kinds of match.

## Related {#related}

- [Segmentation](/framework/segmentation): the sentence boundaries memory keys on.
- [Terminology](/framework/terminology): the terms store beside content memory.
- [Content preparation](/framework/content-preparation): where `recycle` sits in the pass.

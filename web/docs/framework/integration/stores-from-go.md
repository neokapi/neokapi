---
sidebar_position: 2
slug: /framework/stores-from-go
title: Content memory, terms and voice from Go
description: Look up an approved translation, a term or a voice profile in a Go program, with a runnable example for each.
keywords: [neokapi, go library, content memory, terms store, voice profile, SQLite, TMX]
---

# Content memory, terms and voice from Go

Three packages give a Go program what kapi uses in a project:
[`memory`](https://github.com/neokapi/neokapi/tree/main/memory) for approved translations,
[`terms`](https://github.com/neokapi/neokapi/tree/main/terms) for concepts and their names,
and [`core/profile`](https://github.com/neokapi/neokapi/tree/main/core/profile) for voice
profiles. For the concepts, start with [Content memory](/framework/content-memory),
[Terminology](/framework/terminology) and [Voice profiles](/framework/checks/voice).

Save an example as `main.go` in a module of your own, as in
[Use neokapi from Go](/framework/go-quickstart#install). From a checkout of neokapi, run it
at the root with `CGO_ENABLED=0 go run /path/to/main.go`.

## Choose a store {#choose-a-store}

| | For one process | Kept in a file |
| --- | --- | --- |
| Content memory | `memory.NewInMemoryStore()` | `memory.NewSQLiteStore(path)` |
| Terms | `terms.NewInMemoryStore()` | `terms.NewSQLiteStore(path)` |

Both kinds of store implement the same interface, `memory.ContentMemory` or
`terms.Terminology`. If you build with cgo, add `-tags fts5`, or opening a file store fails
with `no such function: fts5`. With `CGO_ENABLED=0`, no tag is needed.

## Content memory {#content-memory}

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/memory"
)

func main() {
	ctx := context.Background()
	store := memory.NewInMemoryStore()
	defer store.Close()

	err := store.Add(ctx, memory.Entry{
		ID: "welcome",
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: "Welcome to our platform"}}},
			"fr": {{Text: &model.TextRun{Text: "Bienvenue sur notre plateforme"}}},
		},
		HintSrcLang: "en",
	})
	if err != nil {
		log.Fatal(err)
	}

	block := model.NewBlock("b1", "Welcome to our platform!")
	opts := memory.DefaultLookupOptions() // similar texts too, from 70%
	opts.ExactOrCosmetic = true           // only what an automatic run may use
	matches, err := store.Lookup(ctx, block, "en", "fr", opts)
	if err != nil {
		log.Fatal(err)
	}
	for _, m := range matches {
		fmt.Printf("%.0f%% %s: %s\n", m.Score*100, m.MatchType, m.Entry.VariantText("fr"))
	}
}
```

It prints `96% generalized-fuzzy: Bienvenue sur notre plateforme`.

- **An entry has no source language.** Each language is one of its `Variants`, and the
  caller gives the direction of a lookup.
- **`ExactOrCosmetic`** limits the result to the same text and to the same words with other
  punctuation, case or spacing. Without it, a lookup also returns similar texts from
  `MinScore` up. Those are for a person to choose from.
- **`Lookup` takes a block**, so links and names count. `LookupText` takes a string and
  compares the plain text.
- **`Match.EntityAdaptations`** lists the names to replace, as from Bob to Alice.
  `memory.AdaptEntities` applies them.
- **Languages are matched exactly.** An entry stored as `en-US` is not found for `en-GB`.

To give a memory to the `recycle` and `translate` tools, wrap it with `leverage.NewProvider`
(package `memory/leverage`) and put it in the config of the tool under `ConfigKey` (package
`core/memory`). The provider also returns the earlier version of a changed block, if the voice
and the terms are still the ones it was approved under.

`memory.ImportTMXWithRule` and `memory.ExportTMX` read and write TMX. An import returns the
number of units it skipped for each reason.

## Terms {#terms}

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

func main() {
	ctx := context.Background()
	store := terms.NewInMemoryStore()
	defer store.Close()

	err := store.AddConcept(ctx, termtypes.Concept{
		ID:         "ui-dashboard",
		Domain:     "ui",
		Definition: "Page showing account activity",
		Terms: []termtypes.Term{
			{Locale: "en", Text: "dashboard", Status: model.TermApproved},
			{Locale: "fr", Text: "tableau de bord", Status: model.TermApproved},
		},
	})
	if err != nil {
		log.Fatal(err)
	}

	opts := terms.LookupOptions{SourceLocale: "en", TargetLocale: "fr"}
	matches, err := store.LookupAll(ctx, "Open the dashboard", opts)
	if err != nil {
		log.Fatal(err)
	}
	for _, m := range matches {
		for _, t := range m.Concept.TargetTerms(opts.TargetLocale) {
			if t.Status == model.TermApproved {
				fmt.Printf("%s → %s\n", m.Term.Text, t.Text)
			}
		}
	}
}
```

It prints `dashboard → tableau de bord`.

- **`Lookup`** finds one term, **`LookupAll`** the terms in a sentence, and **`Search`**
  searches names and definitions.
- **A match has the whole concept.** Select the statuses you need, as the example does.
- **`AddConcept` replaces the concept.** To add a language, read the concept with
  `GetConcept`, add the term to it, and write it back.
- **Nothing is reviewed on the way in.** `AddConcept` and the imports write the status you
  give. `terms.IsGovernedTransition` reports the changes that usually need a review: to
  `preferred` or `forbidden`, and away from `forbidden`.

## Voice {#voice}

```go
package main

import (
	"fmt"
	"log"

	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/profile/packs"
)

func main() {
	pack, err := packs.Load("technical-docs")
	if err != nil {
		log.Fatal(err)
	}
	// The settings for a language, a channel and a persona, in that order.
	voice := profile.ResolveProfile(pack, "fr", "", "")
	fmt.Println(voice.Name)

	score := profile.CalculateScore([]profile.VoiceFinding{
		{Category: string(profile.DimensionVocabulary), Fails: true, Message: "Forbidden term: leverage"},
		{Category: string(profile.DimensionTone), Message: "Too formal"},
	})
	fmt.Println(score.Overall) // 100 - 25 - 1
}
```

It prints the name of the pack and `74`. To read a file of your own, use
`profile.LoadProfileYAML`.

| To check text | Use |
| --- | --- |
| With rules, without a model | `tools.NewVoiceVocabCheckTool(profile, terms)` in `core/tools` |
| With a model | `tools.NewVoiceCheckTool(provider, profile)` in `core/ai/tools` |

Both are [tools](/framework/tools), so they run in a flow. They write their findings and the
score to each block, as an annotation with the name `voice`.

`profile.Store` is the interface for stored profiles, with their versions, tags and
corrections. The SQLite implementation is in the
[`voice`](https://github.com/neokapi/neokapi/tree/main/voice) package.

## Related {#related}

- [Pipeline](/framework/pipeline): run tools over documents from Go.
- [Core interfaces](/contribute/interfaces): the interfaces of the engine.

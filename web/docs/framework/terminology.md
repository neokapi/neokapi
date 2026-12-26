---
sidebar_position: 11
title: Terminology
description: "Define a concept, choose terms for each locale, and check that translations use them. Look up the same terms in Go."
keywords: [terminology, terms, TBX, concepts, term enforcement, quality checks]
---

import { PipelineDiagram, StreamDiagram } from "@neokapi/docs-shared";

# Terminology

A customer opens the **dashboard** to see account activity. The navigation
menu, help page and welcome message should all name that page consistently.
A French reader should see **tableau de bord** in all three places, even
when the surrounding sentences differ.

Start with the page and what it does. Record its names in each language.
Then [check a translation](/kapi/recipes/terminology-checks) against that
decision.

## Concept-oriented model {#concept-oriented-model}

A **concept** identifies one meaning. Give it a stable ID, a domain and a
definition that helps a writer distinguish it from similar concepts.
A **term** is the name of that concept in one locale. Each term has its own
status.

<StreamDiagram
  title="Concept ui-dashboard"
  ariaLabel="The account dashboard has one definition and approved names in English and French"
  items={[
    { kind: "Domain", detail: "ui", role: "meta" },
    { kind: "Definition", detail: "Page showing account activity", role: "meta" },
    { kind: "Term · en", detail: "dashboard", role: "block", note: "approved" },
    { kind: "Term · fr", detail: "tableau de bord", role: "block", note: "approved" },
  ]}
/>

Keep the same concept ID when you add another language or change a name.
Give the dashboard of a car a separate concept. A text match on “dashboard”
alone cannot separate these meanings. Use the surrounding text to choose
the meaning and restrict lookups to the relevant domain.

### Term lifecycle statuses {#term-lifecycle-statuses}

| Status | Editorial decision |
| --- | --- |
| `proposed` | A reviewer still needs to assess this term. |
| `approved` | Writers can use this term. |
| `preferred` | Choose this term first when several are acceptable. |
| `admitted` | Accept this alternative. |
| `deprecated` | Retire this term from use. |
| `forbidden` | Do not use this term. |

Give a synonym its own term so you can review it independently. Record a
grammatical variation as a **form** of the same term. For example,
`tableaux de bord` is the plural of `tableau de bord`. Forms let a check
recognize spellings that differ from the one the reviewer approved.

For a product name that stays the same in every language, mark the concept
`do_not_translate`. You can then check that the source name survives in a
new locale without adding a term for each language.

### Status transitions {#status-transitions}

A change to the preferred name can affect every page that mentions the
concept. Inspect its [occurrences](/reference/commands/terms-occurrences)
before deciding. Review translations in each affected locale separately.

The framework [classifies changes](https://github.com/neokapi/neokapi/blob/main/terms/transitions.go).
`ValidateTransition` accepts changes between known statuses.
`IsGovernedTransition` flags changes to `preferred` or `forbidden` and
changes away from `forbidden`. Keeping the same status requires no transition.
The application controls who can review and apply a change. Imports and
`AddConcept` write state directly, so an application that requires review
must arrange it before the write.

## Concept relations {#concept-relations}

Use a relation when two concepts are connected. For example, the dashboard
is part of the account area. Each has its own definition and terms.
The arrow connects their concept IDs.

<PipelineDiagram
  channelLabel="PART_OF"
  stages={[
    { label: "Dashboard", sub: "ui-dashboard" },
    { label: "Account area", sub: "ui-account" },
  ]}
/>

The store checks that both concepts exist and that the relation type is
known. Other [relation labels](https://github.com/neokapi/neokapi/blob/main/core/graph/labels.go)
include `BROADER` for a more general concept and `REPLACED_BY` for a
successor. To mark one name as preferred within a concept, set its term status.

### Relation and term validity {#relation-and-term-validity}

A term or relation can apply to a time interval or a set of tags. Use a scope to
find which names applied to a market on a given date. An interval
includes its start and excludes its end. A record without validity
restrictions applies to every scope. A query without a scope skips this
filter. The application defines what tags such as `market` mean.

## Pipeline integration {#pipeline-integration}

- **Discover candidates.** [`term-extract`](/reference/tools/term-extract)
  suggests terms from source text. Check each candidate in context before
  adding it to a concept.
- **Check the source.** A forbidden word can fail a source check even when
  you work in one language. An advisory word rule reports the use without
  failing the check.
- **Check a translation.** [`term-check`](/reference/tools/term-check)
  finds terms in the source and looks for their expected equivalents in the
  corresponding target. “Ouvrez le panneau” lacks the approved French name
  for “Open the dashboard”. A finding identifies the missing term. A
  reviewer still needs to assess the sentence as a whole.

A flow can also supply [word rules](/reference/serialization/voice-profile#term-rules)
through `term_rules`. You can link a rule to a stored concept with
`concept_id`. Use the terms store to share a definition across languages
or to record several accepted names for a concept.

## Terminology and content memory {#terminology-and-content-memory}

[Content memory](/framework/content-memory) can suggest how someone
translated “Open the dashboard” before. The terms store contains the name to use
for the dashboard today. Check reused translations against current terms,
especially after a name changes.

## Storage backends {#storage-backends}

A **terms store** holds the concepts, their terms and their relations.
Use `terms.NewInMemoryStore` for the lifetime of a Go process or
`terms.NewSQLiteStore` to persist records between runs.

## Working with terms in kapi {#cli-usage}

### Choosing a store {#resource-location}

Inside a project, `kapi terms` uses the project's store by default.
Outside a project it uses a local `terms.db`. A named store persists under
your configuration directory and can serve several working directories.
The [storage guide](/kapi/recipes/memory-and-terms-storage) explains how to
select one. The [worked example](/kapi/recipes/terminology-checks) uses a
separate named store so you can try a change without editing a project.

### Import and export {#import--export}

Use a [terms bundle](/reference/serialization/terms) to exchange concepts
and relations together. Import the bundle into a store before running a
check. A CSV file is useful for bringing in reviewed pairs from a spreadsheet.
The [import reference](/reference/commands/terms-import) covers the available
formats. A plain JSON export omits relations.

## Go library {#go-library}

### Choosing an interface {#interface}

The [`terms.Terminology` interface](https://github.com/neokapi/neokapi/blob/main/terms/terms.go)
covers concept and relation storage, lookup and search. Use `Lookup` for a
term, `LookupAll` for terms within a sentence and `Search` to browse terms
and definitions. The [`terms.Store` interface](https://github.com/neokapi/neokapi/blob/main/terms/store.go)
adds operations for persistence backends that distinguish streams.

### Concepts and matches {#key-types}

The [`termtypes` package](https://github.com/neokapi/neokapi/tree/main/terms/termtypes)
defines `Concept`, `Term` and `ConceptRelation`. A `terms.TermMatch` connects
a matched source term to its concept and position in the source. Read the
target terms from that concept and select the statuses your application needs.

### Look up an approved translation {#example}

Save this program as `/tmp/dashboard.go`. Run `go run /tmp/dashboard.go`
from the root of the neokapi checkout. It prints `dashboard → tableau de bord`.
The example selects only terms with the exact status `approved`.

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

func main() {
	store := terms.NewInMemoryStore()
	err := lookup(context.Background(), store)
	if err := errors.Join(err, store.Close()); err != nil {
		log.Fatal(err)
	}
}

func lookup(ctx context.Context, store terms.Terminology) error {
	concept := termtypes.Concept{
		ID:         "ui-dashboard",
		Domain:     "ui",
		Definition: "Page showing account activity",
		Terms: []termtypes.Term{
			{Locale: "en", Text: "dashboard", Status: model.TermApproved},
			{Locale: "fr", Text: "tableau de bord", Status: model.TermApproved},
		},
	}
	if err := store.AddConcept(ctx, concept); err != nil {
		return err
	}

	opts := terms.LookupOptions{SourceLocale: "en", TargetLocale: "fr"}
	matches, err := store.LookupAll(ctx, "Open the dashboard", opts)
	if err != nil {
		return err
	}
	for _, match := range matches {
		for _, target := range match.Concept.TargetTerms(opts.TargetLocale) {
			if target.Status == model.TermApproved {
				fmt.Printf("%s → %s\n", match.Term.Text, target.Text)
			}
		}
	}
	return nil
}
```

`AddConcept` writes the complete concept. When you add another locale to
an existing concept, read it with `GetConcept` first, check the error and
whether the concept exists, then preserve the existing terms in your update.

## Related {#related}

- [Check a translation against an approved term](/kapi/recipes/terminology-checks)
- [Prepare content for translation](/framework/content-preparation)
- [Configure rule-based checks](/framework/checks/rule-checks)

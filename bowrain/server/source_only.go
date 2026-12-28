package server

import (
	"context"
	"fmt"
	"slices"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// sourceOnlyCollections and sourceOnlyItems are thin aliases for the shared
// readers, so a run, the estimate of one and the review deck leave out the same
// content.

func sourceOnlyCollections(ctx context.Context, cs platstore.ContentStore, projectID, stream string) ([]string, error) {
	return platstore.SourceOnlyCollections(ctx, cs, projectID, stream)
}

func sourceOnlyItems(ctx context.Context, cs platstore.ContentStore, projectID, stream string) (map[string]bool, error) {
	return platstore.SourceOnlyItems(ctx, cs, projectID, stream)
}

// deckScope is how a project's collections shape its review deck: the
// source-only ones left out, and the high and low priority ones dealt first
// and last. Read in Go for the same reason as the source-only flag.
type deckScope struct {
	Exclude, High, Low []string
}

// apply narrows a deck query to the scope.
func (d deckScope) apply(q *platstore.ReviewDeckQuery) {
	q.ExcludeCollections, q.HighCollections, q.LowCollections = d.Exclude, d.High, d.Low
}

// deckScopeOf reads a project's deck scope from its collections.
func deckScopeOf(ctx context.Context, cs platstore.ContentStore, projectID, stream string) (deckScope, error) {
	colls, err := cs.ListCollections(ctx, projectID, stream)
	if err != nil {
		return deckScope{}, fmt.Errorf("list collections: %w", err)
	}
	return deckScopeFrom(colls), nil
}

// deckScopeFrom reads a deck scope from a project's collections.
func deckScopeFrom(colls []*platstore.Collection) deckScope {
	var d deckScope
	for _, c := range colls {
		switch {
		case c.SourceOnly():
			d.Exclude = append(d.Exclude, c.ID)
		case c.Priority() == "high":
			d.High = append(d.High, c.ID)
		case c.Priority() == "low":
			d.Low = append(d.Low, c.ID)
		}
	}
	return d
}

// itemsInCollections returns the names of the items in the named collections
// ("" for the items in none). Nil when no collection is named, without
// listing the items.
func itemsInCollections(ctx context.Context, cs platstore.ContentStore, projectID, stream string, collectionIDs []string) (map[string]bool, error) {
	if len(collectionIDs) == 0 {
		return nil, nil
	}
	items, err := cs.ListItems(ctx, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("list items: %w", err)
	}
	out := map[string]bool{}
	for _, it := range items {
		if slices.Contains(collectionIDs, it.CollectionID) {
			out[it.Name] = true
		}
	}
	return out, nil
}

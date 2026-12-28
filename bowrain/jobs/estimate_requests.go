package jobs

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// estimateRequests reads what the requests of a run depend on: the collection
// of each item, and the voice of the collection, which the instructions of a
// request contain. It reads the collections when the first text needs them. It
// does not read the terms: tools.RequestTokens leaves out what a request says
// about the terms its texts use.
type estimateRequests struct {
	store       store.ContentStore
	binding     TranslateBinding
	collections map[string]*store.Collection // by the name of the item
}

func newEstimateRequests(b PointCheckBinding, cs store.ContentStore, proj *store.Project, stream string) *estimateRequests {
	return &estimateRequests{store: cs, binding: TranslateBinding{
		Store: cs, Voice: b.Voice, WorkspaceDefault: b.WorkspaceDefault,
		Project: proj, WorkspaceID: proj.WorkspaceID, ProjectID: proj.ID, Stream: stream,
	}}
}

// requestCounts counts the tokens of the requests a run makes for one target
// language, by the id of the collection.
type requestCounts map[string]*tools.RequestTokens

// add counts the blocks, which the run drafts with AI into the target language.
func (c requestCounts) add(ctx context.Context, e *estimateRequests, target model.LocaleID, blocks []*venue.StoredBlock) error {
	if len(blocks) == 0 {
		return nil
	}
	if e.collections == nil {
		if err := e.readCollections(ctx); err != nil {
			return err
		}
	}
	for _, sb := range blocks {
		col, id := e.collections[sb.ItemName], ""
		if col != nil {
			id = col.ID
		}
		if c[id] == nil {
			var err error
			if c[id], err = e.binding.CountRequests(ctx, col, target); err != nil {
				return fmt.Errorf("estimate: %w", err)
			}
		}
		c[id].Add(sb.ItemName, sb.Block)
	}
	return nil
}

func (c requestCounts) tokens() (total int) {
	for _, count := range c {
		total += count.Total()
	}
	return total
}

// CountRequests returns a counter for the tokens of the requests that translate
// texts of a collection, with the configuration a job of a run translates them
// with (jobTranslateConfig).
func (b TranslateBinding) CountRequests(ctx context.Context, col *store.Collection, target model.LocaleID) (*tools.RequestTokens, error) {
	b.TargetLocale = target
	voice, _, err := b.voice(ctx, col)
	if err != nil {
		return nil, err
	}
	g := GoverningContext{Source: b.Project.DefaultSourceLanguage, Target: target, Profile: voice}
	cfg := jobTranslateConfig(ctx, &TranslationJob{}, b, g, nil)
	return tools.NewAITranslateTool(nil, cfg).CountRequests(translationProgressChunk), nil
}

func (e *estimateRequests) readCollections(ctx context.Context) error {
	collections, err := e.store.ListCollections(ctx, e.binding.ProjectID, e.binding.Stream)
	if err != nil {
		return fmt.Errorf("estimate: list collections: %w", err)
	}
	items, err := e.store.ListItems(ctx, e.binding.ProjectID, e.binding.Stream)
	if err != nil {
		return fmt.Errorf("estimate: list items: %w", err)
	}
	byID := make(map[string]*store.Collection, len(collections))
	for _, col := range collections {
		byID[col.ID] = col
	}
	e.collections = make(map[string]*store.Collection, len(items))
	for _, it := range items {
		e.collections[it.Name] = byID[it.CollectionID]
	}
	return nil
}

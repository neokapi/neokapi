package jobs

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"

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
	files       readyFiles
}

// readyFiles is the blocks of each file whose original is ready to be translated.
// A request shows some of them beside the blocks it translates. The estimate has
// read each block once, and keeps its place in the file and its tokens.
type readyFiles map[string][]readyText

type readyText struct {
	id       string
	position int
	tokens   int  // tools.TokensBeside
	open     bool // a run can have a translation of it to make
}

// open puts the blocks of each file in the order of the file, and returns the ids
// of the open ones in the order a run drafts them. It removes a file that has
// none.
func (f readyFiles) open() (ids []string) {
	for _, name := range slices.Sorted(maps.Keys(f)) {
		texts := f[name]
		if !slices.ContainsFunc(texts, func(t readyText) bool { return t.open }) {
			delete(f, name)
			continue
		}
		slices.SortFunc(texts, func(a, b readyText) int {
			return cmp.Or(cmp.Compare(a.position, b.position), cmp.Compare(a.id, b.id))
		})
		for _, t := range texts {
			if t.open {
				ids = append(ids, t.id)
			}
		}
	}
	return ids
}

func newEstimateRequests(b PointCheckBinding, cs store.ContentStore, proj *store.Project, stream string, files readyFiles) *estimateRequests {
	return &estimateRequests{store: cs, files: files, binding: TranslateBinding{
		Store: cs, Voice: b.Voice, WorkspaceDefault: b.WorkspaceDefault,
		Project: proj, WorkspaceID: proj.WorkspaceID, ProjectID: proj.ID, Stream: stream,
	}}
}

// requestCounts counts the tokens of the requests a run makes for one target
// language.
type requestCounts struct {
	collections map[string]*tools.RequestTokens // by id
	// The file whose blocks are being counted, and how many of them are.
	file    string
	texts   []readyText
	counted int
	counter *tools.RequestTokens
}

// add counts the blocks, which the run drafts with AI into the target language.
// They come in the order of readyFiles.open.
func (c *requestCounts) add(ctx context.Context, e *estimateRequests, target model.LocaleID, blocks []*venue.StoredBlock) error {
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
		if c.collections[id] == nil {
			count, err := e.binding.CountRequests(ctx, col, target)
			if err != nil {
				return fmt.Errorf("estimate: %w", err)
			}
			if c.collections == nil {
				c.collections = map[string]*tools.RequestTokens{}
			}
			c.collections[id] = count
		}
		if c.file != sb.ItemName {
			c.passTo(len(c.texts))
			c.file, c.texts, c.counted, c.counter = sb.ItemName, e.files[sb.ItemName], 0, c.collections[id]
		}
		if n := slices.IndexFunc(c.texts[c.counted:], func(t readyText) bool { return t.id == sb.Block.ID }); n >= 0 {
			c.passTo(c.counted + n)
			c.counted++
		}
		c.counter.Add(sb.ItemName, sb.Block)
	}
	return nil
}

// passTo counts the blocks of the file up to the one at end, which the run drafts
// none of. Each has a translation: the one it had, or one from the content
// memory. A request shows no block further away than its window, so the blocks in
// the middle of a long gap are left out.
func (c *requestCounts) passTo(end int) {
	const window = tools.DefaultContextWindow
	for i := c.counted; i < end; i++ {
		if i == c.counted+window && i < end-window {
			i = end - window
		}
		c.counter.PassTokens(c.file, c.texts[i].tokens, true)
	}
	c.counted = end
}

// tokens returns the tokens of all requests, in a run that drafts into this many
// languages.
func (c *requestCounts) tokens(languages int) (total int) {
	c.passTo(len(c.texts))
	for _, count := range c.collections {
		count.Together = filesTogether(languages)
		total += count.Total()
	}
	return total
}

// CountRequests returns a counter for the tokens of the requests that translate
// texts of a collection, with the configuration a job of a run translates them
// with (jobTranslateConfig). Small files share requests in it as in the worker
// (shareRequests), within the collection.
func (b TranslateBinding) CountRequests(ctx context.Context, col *store.Collection, target model.LocaleID) (*tools.RequestTokens, error) {
	b.TargetLocale = target
	voice, _, err := b.voice(ctx, col)
	if err != nil {
		return nil, err
	}
	g := GoverningContext{Source: b.Project.DefaultSourceLanguage, Target: target, Profile: voice}
	cfg := jobTranslateConfig(ctx, &TranslationJob{}, b, g, nil)
	count := tools.NewAITranslateTool(nil, cfg).CountRequests(translationProgressChunk)
	count.Together = filesTogether(len(b.Project.TargetLanguages))
	return count, nil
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

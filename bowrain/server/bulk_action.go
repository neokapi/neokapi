package server

import (
	"context"
	"slices"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// errNoDocument refuses a bulk action whose request holds no document.
var errNoDocument = refusal.New("Choose a document. This action fills one document at a time.")

// actionItem is the document a bulk action's request is for: the item of its
// body, or the ?item= of its address when the body has none.
func actionItem(c *echo.Context, inBody string) string {
	if inBody != "" {
		return inBody
	}
	return fileParam(c)
}

// bulkAction is one run of a tool over a document, to fill the texts that have
// no translation in one language. Pseudo-translate, recycle and AI translate
// share it. A text that has a translation is never given to the tool, so its
// wording, status and revision stay as they are.
type bulkAction struct {
	proj   *store.Project
	locale model.LocaleID
	// blocks are the document's blocks, in document order.
	blocks []*venue.StoredBlock
	// open are the blocks the tool runs over: translatable, with no
	// translation in locale.
	open  []*venue.StoredBlock
	pass  *toolPass
	stats TranslationStatsResponse
}

// beginBulkAction reads the document a bulk action fills. It refuses an empty
// itemName, because a block query with no item reads every document of the
// project.
func beginBulkAction(ctx context.Context, cs store.ContentStore, projectID, stream, itemName, targetLocale string) (*bulkAction, error) {
	if itemName == "" {
		return nil, errNoDocument
	}
	proj, err := cs.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	blocks, err := cs.GetBlocks(ctx, store.BlockQuery{
		ProjectID: projectID,
		Stream:    stream,
		ItemName:  itemName,
		Order:     store.BlockOrderDocument,
	})
	if err != nil {
		return nil, err
	}

	a := &bulkAction{proj: proj, locale: model.LocaleID(targetLocale), blocks: blocks}
	for _, sb := range blocks {
		if sb == nil || sb.Block == nil || !sb.Block.Translatable {
			continue
		}
		a.stats.TotalBlocks++
		a.stats.WordCount += model.CountWords(sb.Block.SourceText())
		if hasWording(sb.Block, a.locale) {
			a.stats.KeptBlocks++
			continue
		}
		a.open = append(a.open, sb)
	}
	// The state each block was read in, before the tool changes it in place.
	a.pass = beginToolPass(a.open, proj.DefaultSourceLanguage)
	return a, nil
}

// parts are what the tool runs over.
func (a *bulkAction) parts() []*model.Part { return storedBlocksToParts(a.open) }

// translated returns the parts that have a translation, for a tool that stopped
// before it was finished. The tool changes the blocks in place.
func (a *bulkAction) translated(parts []*model.Part) []*model.Part {
	return slices.DeleteFunc(slices.Clone(parts), func(p *model.Part) bool {
		b, ok := p.Resource.(*model.Block)
		return !ok || !hasWording(b, a.locale)
	})
}

// commit writes what the tool made of the open blocks and returns what the
// action did.
func (a *bulkAction) commit(ctx context.Context, commit commitDrafts, tool string, out []*model.Part) (*TranslationStatsResponse, error) {
	after := partsToBlocks(out)
	landed, err := a.pass.commit(ctx, commit, tool, after)
	if err != nil {
		return nil, err
	}
	written := make(map[string]bool, len(landed))
	for _, id := range landed {
		written[id] = true
	}
	for _, b := range after {
		if b != nil && written[b.ID] && hasWording(b, a.locale) {
			a.stats.FilledBlocks++
		}
	}
	a.stats.TranslatedBlocks = a.stats.KeptBlocks + a.stats.FilledBlocks
	return &a.stats, nil
}

// hasWording reports whether b has a translation in locale: text, or a run
// that is not text, such as a placeholder.
func hasWording(b *model.Block, locale model.LocaleID) bool {
	for _, r := range b.TargetRuns(locale) {
		if r.Text == nil || r.Text.Text != "" {
			return true
		}
	}
	return false
}

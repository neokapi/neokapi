package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// DocumentOf returns the blocks of a file that a caller has read, for a tool that
// translates the blocks in open (tools.AITranslateConfig.Document).
func DocumentOf(ctx context.Context, cs store.ContentStore, projectID, stream string, file, open []*venue.StoredBlock, locale model.LocaleID) []tools.DocumentBlock {
	return documentOf(file, open, nil, loadItemLedger(ctx, cs, projectID, stream, file, locale), locale)
}

// DocumentAround returns one block of a file and those beside it, for a tool that
// translates the one. It leaves out a block whose source waits for review, as a
// job does.
func DocumentAround(ctx context.Context, b PointCheckBinding, proj *store.Project, stream string, sb *venue.StoredBlock, locale model.LocaleID) ([]tools.DocumentBlock, error) {
	drafted := []*venue.StoredBlock{sb}
	file, err := aroundRedraft(ctx, b.Store, store.BlockQuery{ProjectID: proj.ID, Stream: stream}, drafted)
	if err != nil {
		return nil, err
	}
	if file, err = readyToDraft(ctx, b, proj, stream, file); err != nil {
		return nil, err
	}
	return DocumentOf(ctx, b.Store, proj.ID, stream, file, drafted, locale), nil
}

// aroundRedraft returns the block of a re-draft with the blocks beside it, in the
// order of the file. It reads as many blocks as a request shows, wherever the
// block is in a file of any size.
func aroundRedraft(ctx context.Context, cs store.ContentStore, query store.BlockQuery, drafted []*venue.StoredBlock) ([]*venue.StoredBlock, error) {
	if len(drafted) != 1 || drafted[0].ItemName == "" {
		return drafted, nil
	}
	translatable := true
	read := func(before, after string) ([]*venue.StoredBlock, error) {
		blocks, err := cs.GetBlocks(ctx, store.BlockQuery{
			ProjectID: query.ProjectID, Stream: query.Stream, ItemName: drafted[0].ItemName, Translatable: &translatable,
			DocumentBefore: before, DocumentAfter: after, Limit: tools.DefaultContextWindow,
		})
		if err != nil {
			return nil, fmt.Errorf("read the blocks beside the one to draft again: %w", err)
		}
		return blocks, nil
	}
	before, err := read(drafted[0].Block.ID, "")
	if err != nil {
		return nil, err
	}
	after, err := read("", drafted[0].Block.ID)
	if err != nil {
		return nil, err
	}
	return slices.Concat(before, drafted, after), nil
}

// shownRevisions returns the source revision, by id, of the drafted blocks and of
// those that their requests show beside them. The tool drops the other blocks of
// the file, so that a job with a few blocks of a long file keeps little of it in
// memory while it runs.
func shownRevisions(tool *tools.AITranslateTool, file, drafted []*venue.StoredBlock, source model.LocaleID) map[string]string {
	blocks := make([]*model.Block, len(drafted))
	for i, sb := range drafted {
		blocks[i] = sb.Block
	}
	beside := map[string]bool{}
	for _, id := range tool.KeepAround(blocks) {
		beside[id] = true
	}
	out := make(map[string]string, len(drafted)+len(beside))
	for _, sb := range drafted {
		out[sb.Block.ID] = sourceRevisionOf(sb, source)
	}
	for _, sb := range file {
		if sb != nil && sb.Block != nil && beside[sb.Block.ID] {
			out[sb.Block.ID] = sourceRevisionOf(sb, source)
		}
	}
	return out
}

// currentChunk re-reads the blocks of a chunk and those its requests show beside
// them, and returns the blocks of the chunk whose source is still the one the job
// read (shownRevisions). The tool leaves out each neighbour whose source has
// changed since, so a sentence that a push removed is not sent. One bounded read
// per chunk.
func currentChunk(ctx context.Context, cs store.ContentStore, query store.BlockQuery, tool *tools.AITranslateTool, chunk []*venue.StoredBlock, read map[string]string, source model.LocaleID) ([]*venue.StoredBlock, error) {
	blocks := make([]*model.Block, len(chunk))
	ids := make([]string, len(chunk))
	for i, sb := range chunk {
		blocks[i], ids[i] = sb.Block, sb.Block.ID
	}
	beside, _ := tool.BlocksAround(blocks)
	query.IDs = slices.Concat(ids, beside)
	query.Limit = len(query.IDs)
	now, err := cs.GetBlocks(ctx, query)
	if err != nil {
		return nil, err
	}
	current := make(map[string]bool, len(now))
	for _, sb := range now {
		if sb != nil && sb.Block != nil {
			current[sb.Block.ID] = sourceRevisionOf(sb, source) == read[sb.Block.ID]
		}
	}
	tool.LeaveOut(slices.DeleteFunc(query.IDs, func(id string) bool { return current[id] }))
	kept := slices.DeleteFunc(slices.Clone(chunk), func(sb *venue.StoredBlock) bool { return !current[sb.Block.ID] })
	if moved := len(chunk) - len(kept); moved > 0 {
		slog.InfoContext(ctx, "translation: blocks whose source moved since the job read them were not sent",
			"project", query.ProjectID, "item", query.ItemName, "blocks", moved)
	}
	return kept, nil
}

// documentOf returns the blocks of a file as the requests of a job show them
// beside those they translate (tools.AITranslateConfig.Document). owed are the
// blocks the job drafts, and a request shows none of their translations until the
// job has drafted them. recycled are those of them that got a translation from
// content memory since.
func documentOf(file, owed []*venue.StoredBlock, recycled []*model.Block, ledger decisionLedger, locale model.LocaleID) []tools.DocumentBlock {
	drafted := make(map[string]bool, len(owed))
	for _, sb := range owed {
		drafted[sb.Block.ID] = true
	}
	filled := make(map[string]*model.Block, len(recycled))
	for _, b := range recycled {
		filled[b.ID] = b
	}
	document := make([]tools.DocumentBlock, 0, len(file))
	for _, sb := range file {
		if sb == nil || sb.Block == nil {
			continue
		}
		text := tools.DocumentBlock{Block: sb.Block}
		if b := filled[sb.Block.ID]; b != nil {
			text = tools.DocumentBlock{Block: b, Translated: true}
		} else if !drafted[sb.Block.ID] {
			text.Translated = ledger.stands(sb, locale)
		}
		document = append(document, text)
	}
	return document
}

// stands reports whether the block's translation in the locale is one of its
// present source that no reviewer has rejected.
func (l decisionLedger) stands(sb *venue.StoredBlock, locale model.LocaleID) bool {
	if !hasLocaleTarget(sb.Block, locale) || l.needsDraft(sb, locale) || l.outdated(sb, locale) {
		return false
	}
	for key := range sb.Block.EachEdition {
		if key.Locale != locale {
			continue
		}
		// The loop drafts such a unit no more, so needsDraft leaves it out.
		if d, ok := l.record(sb, key); ok && d.rejections.Holds(sb.SourceRevision) {
			return false
		}
	}
	return true
}

package jobs

import (
	"context"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms"
)

// MemoryCoverage counts the blocks content memory would fill in target: the
// recycle pass a run makes (recycleBlocks), so exact and cosmetic matches
// only, held to the project's term rules. It calls no AI provider and writes
// nothing: the pass fills copies of the blocks, which are then dropped.
//
// The blocks need not be stored. A pull request's head blocks, read from its
// files, are counted as they would be once pushed: none of them carries a
// target, so every one is a candidate. tm may be nil, which covers nothing.
func MemoryCoverage(ctx context.Context, tm memory.Store, tb terms.Terminology, proj *store.Project, blocks []*model.Block, target model.LocaleID) (int, error) {
	if tm == nil || proj == nil || len(blocks) == 0 {
		return 0, nil
	}
	source := proj.DefaultSourceLanguage
	if !memoryHoldsPair(ctx, tm, source, target) {
		return 0, nil
	}
	stored := make([]*venue.StoredBlock, 0, len(blocks))
	for _, b := range blocks {
		if b == nil {
			continue
		}
		stored = append(stored, &venue.StoredBlock{Block: b.CopyEditionSet(), ProjectID: proj.ID})
	}
	rules, err := RecycleTermRules(ctx, tb, proj, source, target)
	if err != nil {
		return 0, err
	}
	res, err := recycleBlocks(ctx, tm, stored, source, target, nil, rules)
	if err != nil {
		return 0, err
	}
	return res.memoryCount, nil
}

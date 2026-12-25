package jobs

import (
	"context"
	"strconv"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms"
)

// MemoryCoverage reports, for each of blocks, whether content memory would fill
// it in target: the recycle pass a run makes (recycleBlocks), so exact and
// cosmetic matches only, held to the project's term rules. It calls no AI
// provider and writes nothing: the pass fills copies of the blocks, which are
// then dropped.
//
// The blocks need not be stored. A pull request's head blocks, read from its
// files, are judged as they would be once pushed: none of them carries a
// target, so every one is a candidate. Blocks of two files can share an id, so
// each copy is known by its place in blocks. tm may be nil, which covers nothing.
func MemoryCoverage(ctx context.Context, tm memory.Store, tb terms.Terminology, proj *store.Project, blocks []*model.Block, target model.LocaleID) ([]bool, error) {
	covered := make([]bool, len(blocks))
	if tm == nil || proj == nil || len(blocks) == 0 {
		return covered, nil
	}
	source := proj.DefaultSourceLanguage
	if !memoryHoldsPair(ctx, tm, source, target) {
		return covered, nil
	}
	stored := make([]*venue.StoredBlock, 0, len(blocks))
	for i, b := range blocks {
		if b == nil {
			continue
		}
		one := b.CopyEditionSet()
		one.ID = strconv.Itoa(i)
		stored = append(stored, &venue.StoredBlock{Block: one, ProjectID: proj.ID})
	}
	rules, err := RecycleTermRules(ctx, tb, proj, source, target)
	if err != nil {
		return nil, err
	}
	res, err := recycleBlocks(ctx, tm, stored, source, target, nil, rules)
	if err != nil {
		return nil, err
	}
	for _, b := range res.filled {
		if i, err := strconv.Atoi(b.ID); err == nil {
			covered[i] = true
		}
	}
	return covered, nil
}

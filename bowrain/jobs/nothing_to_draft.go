package jobs

import (
	"context"
	"fmt"
	"strconv"

	"github.com/neokapi/neokapi/bowrain/changes"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/venue"
)

// copySourceToolName is the producer of a target written as its source.
const copySourceToolName = "copy-source"

// splitNothingToDraft separates the owed blocks whose source gives a
// translator nothing to draft (tools.NothingToDraft: inline codes alone) from
// the rest. The translator skips them, so a job that sent them would leave
// them owed on every pass.
func splitNothingToDraft(owed []*venue.StoredBlock) (draftable, nothing []*venue.StoredBlock) {
	for _, sb := range owed {
		if model.RunsHaveContent(sb.Block.SourceRuns()) && tools.NothingToDraft(sb.Block.SourceRuns()) {
			nothing = append(nothing, sb)
			continue
		}
		draftable = append(draftable, sb)
	}
	return draftable, nothing
}

// writeSourceAsTarget stores each block's source as its translation into
// locale, as kapi does for a block with nothing to draft: the target file
// holds the source, and the block holds it as its target. The block is then
// owed nothing, and no provider is called for it.
func writeSourceAsTarget(ctx context.Context, deps *WorkerDeps, job *TranslationJob, proj *store.Project, stream string, blocks []*venue.StoredBlock, locale model.LocaleID) error {
	if len(blocks) == 0 {
		return nil
	}
	producer := changes.NewProducer(deps.ContentStore, proj, stream, nil, deps.publishChange)
	producer.Read(blocks)
	holdRedraftAccess(producer, job)
	written := make([]*model.Block, 0, len(blocks))
	for _, sb := range blocks {
		b := sb.Block
		if err := tool.WriteAs(ctx, b, copySourceToolName, func(v tool.VariantView) error {
			v.SetTargetRuns(locale, model.CloneRuns(b.SourceRuns()))
			return nil
		}); err != nil {
			return err
		}
		written = append(written, b)
	}
	landed, err := producer.Commit(ctx, copySourceToolName, written)
	if err != nil {
		return fmt.Errorf("store the source as the target of blocks with nothing to translate: %w", err)
	}
	if producer.AccessMoved() {
		return errRedraftAccess
	}
	emitLog(deps, job.StepID, "info",
		fmt.Sprintf("%d block(s) hold no text to translate, so their source is kept as their translation.", len(landed)),
		map[string]string{"item": job.ItemName, "locale": job.TargetLocale, "kept_as_source": strconv.Itoa(len(landed))})
	return nil
}

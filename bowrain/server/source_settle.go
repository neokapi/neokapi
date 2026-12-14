package server

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/changes"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// This file is the server venue of source-first convergence (strategy
// 2026-07-dogfood doc 07 / roadmap epic 019): settle the SOURCE before
// translating it into N languages. It runs as an explicit server-side settle
// step (approach (a) in the epic). The server bypasses flows, so a leading
// source-transform stage has no home, and a settle pass over the
// source-locale blocks is the smaller change.

// Settlement calls no provider. The automated gate (`written`) is satisfied
// by deterministic source checks, so holding an unsettled corpus spends no AI
// credits. A model-backed source check would sit on top of the gate.

// propSettledRevision records the revision of the source a block's source
// status was stamped against (StoredBlock.SourceRevision). When the source
// changes, its wording or an inline code, the recorded status no longer
// describes the current source. Settlement then resets the block to the
// authored baseline and checks it again, and no other block (epic 019
// acceptance #6). The key is the store's, which keeps it off pushed blocks.
const propSettledRevision = platstore.PropSettledRevision

// settleResult reports one source-settlement pass over a project.
type settleResult struct {
	// Settled is how many source blocks the pass re-stamped this run.
	Settled int
	// BlockedOnSource is how many translatable source blocks remain below the
	// translate_after level after settlement, the count surfaced as "settle your source
	// first" and the trigger for a source-review task + a source_not_ready hold.
	BlockedOnSource int
	// Total is how many translatable source blocks were considered.
	Total int
	// Level is the resolved translate_after level applied (for
	// logging/observability).
	Level model.TranslateAfterLevel
}

// translateAfterFor resolves the project's translate_after level from its
// settings (defaults.translate_after, carried to the server in project
// Properties). It is a thin alias for the shared store reader so the server and
// the worker resolve the level identically.
func translateAfterFor(proj *platstore.Project) model.TranslateAfterLevel {
	return platstore.TranslateAfterFor(proj)
}

// settleSource runs the source-settlement phase over the source-locale blocks
// of one stream of a project: the stream the run converges. For each translatable block it derives the source-authoring status:
// it resets a block whose source changed since it was last settled, runs the
// source checks, and stamps the status through the framework's
// SourceReadinessTool. It persists the blocks whose status moved, and returns
// how many blocks settled and how many remain below the level.
//
// It is a no-op (no store writes, BlockedOnSource=0) at
// `translate_after: none`: the opt-out must never pay the settlement cost or hold
// the fan-out.
func (o *convergenceOrchestrator) settleSource(ctx context.Context, projectID, stream string) (settleResult, error) {
	stream = runStream(stream)
	s := o.server
	// No content store (the in-memory driveWith tests): report the level as
	// `none` so the caller emits no settle event and never holds: settlement
	// has nothing to read.
	res := settleResult{Level: model.TranslateAfterNone}
	if s.ContentStore == nil {
		return res, nil
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return res, fmt.Errorf("load project: %w", err)
	}
	res.Level = translateAfterFor(proj)
	if res.Level == model.TranslateAfterNone {
		return res, nil // opt-out: no hold, no settle
	}

	// Walked a batch at a time, and persisted a batch at a time. Reading the
	// project in one query is what OOM-killed the production server: it idles
	// at ~16 MiB and this read drove it past 934 MiB of a 1 GiB task on a
	// thousand-item project. Peak is now the batch, whatever the corpus.
	err = platstore.EachBlockBatch(ctx, s.ContentStore,
		platstore.BlockQuery{ProjectID: projectID, Stream: stream}, 0,
		func(blocks []*venue.StoredBlock) error {
			return o.settleBatch(ctx, projectID, stream, blocks, &res)
		})
	if err != nil {
		return res, err
	}
	return res, nil
}

// settleItems is settleSource over the named items of the stream alone: the
// items a view derives (convergence_scope.go).
func (o *convergenceOrchestrator) settleItems(ctx context.Context, projectID, stream string, items []string) (settleResult, error) {
	stream = runStream(stream)
	s := o.server
	res := settleResult{Level: model.TranslateAfterNone}
	if s.ContentStore == nil || len(items) == 0 {
		return res, nil
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return res, fmt.Errorf("load project: %w", err)
	}
	res.Level = translateAfterFor(proj)
	if res.Level == model.TranslateAfterNone {
		return res, nil
	}
	for _, item := range items {
		err := platstore.EachBlockBatch(ctx, s.ContentStore,
			platstore.BlockQuery{ProjectID: projectID, Stream: stream, ItemName: item}, 0,
			func(blocks []*venue.StoredBlock) error {
				return o.settleBatch(ctx, projectID, stream, blocks, &res)
			})
		if err != nil {
			return res, err
		}
	}
	return res, nil
}

// settleBatch settles one batch of blocks and persists the ones that moved,
// so the batch becomes garbage before the next one is read.
func (o *convergenceOrchestrator) settleBatch(
	ctx context.Context,
	projectID, stream string,
	blocks []*venue.StoredBlock,
	res *settleResult,
) error {
	var (
		changed []*venue.StoredBlock
		states  = map[string]changes.BlockState{}
	)
	for _, sb := range blocks {
		if sb == nil || sb.Block == nil || !sb.Block.Translatable {
			continue
		}
		b := sb.Block
		states[b.ID] = changes.Snapshot(b, "")
		res.Total++

		// The status ladder belongs to the authoritative edition.
		auth := b.Authoritative(model.AuthorityPolicy{})
		src, _ := b.Edition(auth)
		before := src.Status
		beforeFailing := b.SourceFailing()
		beforeRevision := settledRevision(b)
		// Re-gate on source change: if the block's source no longer matches the
		// content it was settled against, its committed status (and any human
		// approval) is stale. Reset to the authored baseline so this pass
		// re-checks it from scratch. Only the changed block resets; untouched
		// blocks keep their status and are skipped by the store write below.
		if sourceChangedSinceSettle(b, sb.SourceRevision) {
			b.SetEditionStatus(auth, model.Status(model.SourceStatusNew))
		}

		settleBlockStatus(ctx, b)
		stampSettledRevision(b, sb.SourceRevision)

		settled, _ := b.Edition(auth)
		if settled.Status != before {
			res.Settled++
		}
		if !res.Level.AdmitsBlock(b) {
			res.BlockedOnSource++
		}
		// Persist only blocks that actually moved: a status change OR a newly
		// recorded/updated settled revision. An already-settled, unchanged
		// block is skipped, so a steady-state run rewrites nothing (re-gate
		// ONLY the changed block, epic 019 acceptance #6).
		if settled.Status != before || b.SourceFailing() != beforeFailing || settledRevision(b) != beforeRevision {
			changed = append(changed, sb)
		}
	}

	if len(changed) == 0 {
		return nil
	}
	// What settlement moved (the source status, its stamps, the findings the
	// source checks left) lands on the rows held, and only on a row that still
	// holds the content this batch read. A block a person or a push changed
	// since the read keeps what it holds, translations included, and the next
	// settle reads it as it now is. A store that keeps no held writes (the
	// SQLite store) writes the blocks back to the rows that still hold the
	// source revision they were read with.
	if _, held := o.server.ContentStore.(platstore.BlockWriteStore); !held {
		if _, err := o.server.ContentStore.WriteBackBlocks(ctx, projectID, stream, changed); err != nil {
			return fmt.Errorf("persist settled source: %w", err)
		}
		return nil
	}
	drafts := make([]changes.Draft, 0, len(changed))
	for _, sb := range changed {
		drafts = append(drafts, changes.Draft{Doc: sb.ItemName, Before: states[sb.Block.ID], After: sb.Block})
	}
	home := &changes.Home{Store: o.server.ContentStore, ProjectID: projectID, Stream: stream}
	if _, err := home.WriteMeta(ctx, drafts); err != nil {
		return fmt.Errorf("persist settled source: %w", err)
	}
	return nil
}

// gateItemsBySource partitions the items of one stream of a project by the
// translate_after level: an
// item is producible when at least one of its translatable source blocks clears
// the gate; an item whose blocks are ALL below the gate is held on source. It
// returns the producible item names (order preserved) and how many named items
// were fully held. At `translate_after: none` every item is
// producible and none is held, so the caller behaves exactly as before
// source-first.
func (o *convergenceOrchestrator) gateItemsBySource(ctx context.Context, projectID, stream string, itemNames []string) (producible []string, blockedItems int, err error) {
	s := o.server
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return nil, 0, fmt.Errorf("load project: %w", err)
	}
	gate := translateAfterFor(proj)
	if gate == model.TranslateAfterNone {
		return itemNames, 0, nil // opt-out: translate everything
	}

	// Per-item readiness: does the item have any translatable source block whose
	// source clears the gate? An item with no translatable blocks is treated as
	// producible (nothing to hold: it falls through to the normal no-op path).
	//
	// Walked in batches: what this needs from the corpus is two booleans per
	// ITEM, so holding the blocks themselves is the whole cost and none of the
	// answer.
	readyItem := map[string]bool{}
	seenItem := map[string]bool{}
	visit := func(blocks []*venue.StoredBlock) error {
		for _, sb := range blocks {
			if sb == nil || sb.Block == nil || !sb.Block.Translatable {
				continue
			}
			seenItem[sb.ItemName] = true
			if gate.AdmitsBlock(sb.Block) {
				readyItem[sb.ItemName] = true
			}
		}
		return nil
	}
	// A view that derives some items reads those items' blocks alone.
	queries := []platstore.BlockQuery{{ProjectID: projectID, Stream: runStream(stream)}}
	if !wholeOrNil(viewWorkFrom(ctx)) {
		queries = queries[:0]
		for _, name := range itemNames {
			queries = append(queries, platstore.BlockQuery{ProjectID: projectID, Stream: runStream(stream), ItemName: name})
		}
	}
	for _, q := range queries {
		if err := platstore.EachBlockBatch(ctx, s.ContentStore, q, 0, visit); err != nil {
			return nil, 0, fmt.Errorf("load blocks for gate: %w", err)
		}
	}
	for _, name := range itemNames {
		switch {
		case !seenItem[name]:
			producible = append(producible, name) // no translatable source, so nothing is held
		case readyItem[name]:
			producible = append(producible, name)
		default:
			blockedItems++
		}
	}
	return producible, blockedItems, nil
}

// settleBlockStatus runs the provider-free source checks over one block through
// the shared core helper the local converge's translate-after stage uses, so the
// server and CLI gate a block on the same findings.
func settleBlockStatus(ctx context.Context, b *model.Block) {
	check.SettleSourceStatus(ctx, b)
}

// sourceChangedSinceSettle reports whether the revision of a block's current
// source differs from the revision its source status was last stamped
// against. A block with no committed status (New) has nothing stale to reset.
// A block with a committed status but no recorded revision is a status that
// has not yet been through a settle pass, e.g. an approval pushed from the
// wire (core/venue carries __source_status but not the settled revision). The
// first settle records the current revision for it (stampSettledRevision,
// always called), so any SUBSEQUENT change to the source is caught and
// re-gated. Because every push starts a convergence run that settles, a
// push-approved block is always stamped before it can be edited, so the
// "committed status, no revision" case reads as unchanged here and is verified
// on this pass rather than demoted (which would defeat a legitimate pushed
// approval).
func sourceChangedSinceSettle(b *model.Block, currentRevision string) bool {
	if src, _ := b.Edition(b.Authoritative(model.AuthorityPolicy{})); src.Status == model.Status(model.SourceStatusNew) {
		return false
	}
	prev := settledRevision(b)
	if prev == "" || currentRevision == "" {
		return false
	}
	return prev != currentRevision
}

// settledRevision reads the source revision a block's source status was last
// stamped against (empty when never settled).
func settledRevision(b *model.Block) string {
	if b.Properties == nil {
		return ""
	}
	return b.Properties[propSettledRevision]
}

// stampSettledRevision records the source revision this settle pass judged,
// so the next pass can detect a source change and re-gate the block.
func stampSettledRevision(b *model.Block, currentRevision string) {
	if currentRevision == "" {
		return
	}
	if b.Properties == nil {
		b.Properties = map[string]string{}
	}
	b.Properties[propSettledRevision] = currentRevision
}

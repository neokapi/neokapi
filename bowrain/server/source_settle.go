package server

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/neokapi/neokapi/bowrain/changes"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms"
)

// This file is the server venue of source-first convergence (strategy
// 2026-07-dogfood doc 07 / roadmap epic 019): settle the SOURCE before
// translating it into N languages. It runs as an explicit server-side settle
// step (approach (a) in the epic). The server bypasses flows, so a leading
// source-transform stage has no home, and a settle pass over the
// source-locale blocks is the smaller change.

// Settlement calls no provider. The automated gate (`written`) is satisfied
// by deterministic source checks, so holding an unsettled corpus spends no AI
// credits. A model-backed source check would sit on top of the gate. What one
// block earns is jobs.StreamChecks.SettleSource, which the estimate of a run
// (jobs.EstimateConvergence) shares.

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

// sourceRules is where the rules a project's source texts are held to are read
// from. The terms are found by the workspace's id, and terms that cannot be read
// are an error, so no text is released because its rules were out of reach.
func (s *Server) sourceRules(proj *platstore.Project) jobs.PointCheckBinding {
	b := s.checkBinding("")
	if s.wsStores != nil && proj.WorkspaceID != "" {
		b.Terms = func(ctx context.Context) (terms.Terminology, error) {
			return s.workspaceTermsByID(ctx, proj.WorkspaceID)
		}
	}
	return b
}

// settleSource runs the source-settlement phase over every original of one
// stream of a project, the stream the run converges. For each translatable
// block it derives the source-authoring status: it resets a block whose source
// changed since it was last settled, runs the source checks and the wording
// rules at the item's place, and stamps the status
// (jobs.StreamChecks.SettleSource). It persists the blocks whose status moved,
// and returns how many blocks settled and how many remain below the level. The
// rules are read when the pass starts, so a changed rule holds or releases a
// text in the next run that settles its item.
//
// The texts of a source-only collection are settled and counted nowhere: they
// have no translation to hold. An approval of one still ends when its wording
// changes, which is what settling does.
//
// One query reads the originals without their translations, a block at a time.
// The blocks that moved are then read in full, settled again as they are by
// then, and written: a write compares every edition of a block with the row it
// lands on (changes.Home.WriteMeta). A block is counted as it was last read.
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

	rules, err := jobs.NewStreamChecks(ctx, s.sourceRules(proj), proj, stream)
	if err != nil {
		return res, err
	}
	if err := rules.ReadSources(ctx); err != nil {
		return res, err
	}

	sourceOnly, err := sourceOnlyItems(ctx, s.ContentStore, projectID, stream)
	if err != nil {
		return res, err
	}

	// Only the names of the blocks that moved are held, never the blocks. A
	// project of a thousand items read whole takes more memory than the server
	// has.
	type movedBlock struct{ item, id string }
	var moved []movedBlock
	err = s.ContentStore.EachOriginal(ctx, platstore.OriginalsQuery{ProjectID: projectID, Stream: stream},
		func(sb *venue.StoredBlock, _ platstore.OriginalState) error {
			counted := res
			if counted.settle(ctx, rules, sb, sourceOnly[sb.ItemName]) {
				moved = append(moved, movedBlock{sb.ItemName, sb.Block.ID})
				return nil
			}
			res = counted
			return nil
		})
	if err != nil {
		return res, err
	}
	if len(moved) == 0 {
		return res, nil
	}

	// No query is open from here on, so the rules at the place of an item that
	// arrived since the pass started can be read.
	rules, err = jobs.NewStreamChecks(ctx, s.sourceRules(proj), proj, stream)
	if err != nil {
		return res, err
	}
	if err := rules.ReadItems(ctx); err != nil {
		return res, err
	}
	// The write holds the rows of one item after another, so the blocks of an
	// item go together.
	slices.SortFunc(moved, func(a, b movedBlock) int {
		return cmp.Or(cmp.Compare(a.item, b.item), cmp.Compare(a.id, b.id))
	})
	for batch := range slices.Chunk(moved, platstore.DefaultBlockBatch) {
		ids := make([]string, len(batch))
		for i, m := range batch {
			ids[i] = m.id
		}
		blocks, err := s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: projectID, Stream: stream, IDs: ids})
		if err != nil {
			return res, fmt.Errorf("read the texts to settle: %w", err)
		}
		if err := o.settleBatch(ctx, projectID, stream, rules, sourceOnly, blocks, &res); err != nil {
			return res, err
		}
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
	rules, err := jobs.NewStreamChecks(ctx, s.sourceRules(proj), proj, stream)
	if err != nil {
		return res, err
	}
	sourceOnly, err := sourceOnlyItems(ctx, s.ContentStore, projectID, stream)
	if err != nil {
		return res, err
	}
	for _, item := range items {
		err := platstore.EachBlockBatch(ctx, s.ContentStore,
			platstore.BlockQuery{ProjectID: projectID, Stream: stream, ItemName: item}, 0,
			func(blocks []*venue.StoredBlock) error {
				return o.settleBatch(ctx, projectID, stream, rules, sourceOnly, blocks, &res)
			})
		if err != nil {
			return res, err
		}
	}
	return res, nil
}

// settle settles one block under rules, counts it unless it is sourceOnly, and
// reports whether the block moved: its status changed, or the revision it is
// settled at did. An unchanged block that was settled before has not moved, so
// a steady-state run rewrites nothing.
func (res *settleResult) settle(ctx context.Context, rules *jobs.StreamChecks, sb *venue.StoredBlock, sourceOnly bool) (moved bool) {
	b := sb.Block
	// The status ladder belongs to the authoritative edition.
	auth := b.Authoritative(model.AuthorityPolicy{})
	src, _ := b.Edition(auth)
	before := src.Status
	beforeFailing := b.SourceFailing()
	beforeRevision := platstore.SettledRevision(b)
	rules.SettleSource(ctx, sb)

	settled, _ := b.Edition(auth)
	if !sourceOnly {
		res.Total++
		if settled.Status != before {
			res.Settled++
		}
		if !platstore.SourceReady(res.Level, sb) {
			res.BlockedOnSource++
		}
	}
	return settled.Status != before || b.SourceFailing() != beforeFailing || platstore.SettledRevision(b) != beforeRevision
}

// settleBatch settles one batch of blocks under rules and persists the ones
// that moved, so the batch becomes garbage before the next one is read.
func (o *convergenceOrchestrator) settleBatch(
	ctx context.Context,
	projectID, stream string,
	rules *jobs.StreamChecks,
	sourceOnly map[string]bool,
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
		states[sb.Block.ID] = changes.Snapshot(sb.Block, "")
		if res.settle(ctx, rules, sb, sourceOnly[sb.ItemName]) {
			changed = append(changed, sb)
		}
	}

	if len(changed) == 0 {
		return nil
	}
	// What settlement moved (the source status, its stamps, the findings the
	// source checks left) lands on the rows held, and only while it stands on
	// them (changes.Home.WriteMeta). A block whose source a person or a push
	// changed since the read keeps what it holds, and the next settle reads it
	// as it now is. A store that keeps no held writes (the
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
// translate_after level. An item is producible when at least one of its
// translatable source blocks clears the gate; an item whose blocks are all
// below the gate is held on source. It returns the producible and the held
// item names, in the order given. At `translate_after: none` every item is
// producible and none is held. One query reads the originals of these items.
func (o *convergenceOrchestrator) gateItemsBySource(ctx context.Context, projectID, stream string, itemNames []string) (producible, blocked []string, err error) {
	s := o.server
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return nil, nil, fmt.Errorf("load project: %w", err)
	}
	gate := translateAfterFor(proj)
	if gate == model.TranslateAfterNone {
		return itemNames, nil, nil // opt-out: translate everything
	}

	// Per-item readiness: does the item have any translatable source block whose
	// source clears the gate? An item with no translatable blocks is treated as
	// producible (nothing to hold: it falls through to the normal no-op path).
	readyItem := map[string]bool{}
	seenItem := map[string]bool{}
	query := platstore.OriginalsQuery{ProjectID: projectID, Stream: runStream(stream), Items: itemNames}
	err = s.ContentStore.EachOriginal(ctx, query, func(sb *venue.StoredBlock, _ platstore.OriginalState) error {
		seenItem[sb.ItemName] = true
		if platstore.SourceReady(gate, sb) {
			readyItem[sb.ItemName] = true
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("read the originals for the gate: %w", err)
	}
	for _, name := range itemNames {
		switch {
		case !seenItem[name]:
			producible = append(producible, name) // no translatable source, so nothing is held
		case readyItem[name]:
			producible = append(producible, name)
		default:
			blocked = append(blocked, name)
		}
	}
	return producible, blocked, nil
}

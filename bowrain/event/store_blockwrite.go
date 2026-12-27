package event

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/auditoutbox"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/venue"
)

var _ store.BlockWriteStore = (*EventEmittingStore)(nil)

// ItemBlocks forwards the optional BlockWriteStore capability.
func (s *EventEmittingStore) ItemBlocks(ctx context.Context, projectID, stream, itemName string, keys []string) ([]*venue.StoredBlock, error) {
	ws, ok := s.inner.(store.BlockWriteStore)
	if !ok {
		return nil, fmt.Errorf("content store %T does not support locked block writes", s.inner)
	}
	return ws.ItemBlocks(ctx, projectID, stream, itemName, keys)
}

// BeginBlockWrite forwards the optional BlockWriteStore capability. The write
// it returns announces the blocks it stored once it commits, in batches
// (blockUpdatedEvents).
func (s *EventEmittingStore) BeginBlockWrite(ctx context.Context, projectID, stream string) (store.BlockWrite, error) {
	ws, ok := s.inner.(store.BlockWriteStore)
	if !ok {
		return nil, fmt.Errorf("content store %T does not support locked block writes", s.inner)
	}
	// The write's own batch: the write stages its block.updated events there
	// as it commits, and the write's transaction records them.
	ctx, batch := auditoutbox.Ensure(ctx)
	w, err := ws.BeginBlockWrite(ctx, projectID, stream)
	if err != nil {
		return nil, err
	}
	return &eventBlockWrite{inner: w, store: s, ctx: ctx, batch: batch, projectID: projectID, stream: stream}, nil
}

// eventBlockWrite collects the ids of the blocks a write stores, and on commit
// stages their block.updated events on the write's batch (auditoutbox), so
// the events commit with the blocks, and publishes them once it has.
type eventBlockWrite struct {
	inner     store.BlockWrite
	store     *EventEmittingStore
	ctx       context.Context
	batch     *auditoutbox.Batch
	projectID string
	stream    string
	ids       []string
}

func (w *eventBlockWrite) Hold(ctx context.Context, itemName string, keys []string) ([]*venue.StoredBlock, error) {
	return w.inner.Hold(ctx, itemName, keys)
}

func (w *eventBlockWrite) BlockAccess(ctx context.Context, blockID string) (string, error) {
	return w.inner.BlockAccess(ctx, blockID)
}

func (w *eventBlockWrite) Store(ctx context.Context, blocks []*venue.StoredBlock) error {
	if err := w.inner.Store(ctx, blocks); err != nil {
		return err
	}
	for _, sb := range blocks {
		if sb != nil && sb.Block != nil {
			w.ids = append(w.ids, sb.Block.ID)
		}
	}
	return nil
}

// Commit stages the write's events before the transaction commits: the
// store's commit writes every intent pending on the batch, these among them.
func (w *eventBlockWrite) Commit() error {
	evs := blockUpdatedEvents(w.projectID, w.stream, "", w.ids)
	stored := make(staged, len(evs))
	for i, ev := range evs {
		stored[i] = w.batch.Stage(w.store.enrich(w.ctx, ev))
	}
	w.ids = nil
	err := w.inner.Commit()
	w.store.settle(stored, err)
	return err
}

func (w *eventBlockWrite) Rollback() error {
	w.ids = nil
	return w.inner.Rollback()
}

var _ store.EditionHistoryStore = (*EventEmittingStore)(nil)

// EditionHistory forwards the optional EditionHistoryStore capability.
func (s *EventEmittingStore) EditionHistory(ctx context.Context, projectID, stream, blockID, variant string, limit int) ([]store.BlockHistoryEntry, error) {
	hs, ok := s.inner.(store.EditionHistoryStore)
	if !ok {
		return nil, fmt.Errorf("content store %T keeps no edition history", s.inner)
	}
	return hs.EditionHistory(ctx, projectID, stream, blockID, variant, limit)
}

var _ store.BlockRecordsReader = (*EventEmittingStore)(nil)

// DecisionsOn forwards the optional BlockRecordsReader capability.
func (s *EventEmittingStore) DecisionsOn(ctx context.Context, projectID, stream, itemName string, units, variants []string) ([]venue.UnitDecision, error) {
	rr, ok := s.inner.(store.BlockRecordsReader)
	if !ok {
		return nil, fmt.Errorf("content store %T reads no records of blocks", s.inner)
	}
	return rr.DecisionsOn(ctx, projectID, stream, itemName, units, variants)
}

// LatestContentChanges forwards the optional BlockRecordsReader capability.
func (s *EventEmittingStore) LatestContentChanges(ctx context.Context, projectID, stream string, blockIDs []string, variant string) (map[string]store.BlockHistoryEntry, error) {
	rr, ok := s.inner.(store.BlockRecordsReader)
	if !ok {
		return nil, fmt.Errorf("content store %T reads no records of blocks", s.inner)
	}
	return rr.LatestContentChanges(ctx, projectID, stream, blockIDs, variant)
}

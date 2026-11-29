package event

import (
	"context"
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/auditoutbox"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/venue"
)

var _ store.BlockWriteStore = (*EventEmittingStore)(nil)

// ItemBlocks forwards the optional BlockWriteStore capability.
func (s *EventEmittingStore) ItemBlocks(ctx context.Context, projectID, stream, itemName string, keys []string) ([]*venue.StoredBlock, error) {
	ws, ok := s.inner.(store.BlockWriteStore)
	if !ok {
		return nil, fmt.Errorf("content store %T keeps no held block writes", s.inner)
	}
	return ws.ItemBlocks(ctx, projectID, stream, itemName, keys)
}

// BeginBlockWrite forwards the optional BlockWriteStore capability. The write
// it returns announces each block it stored once it commits, as UpdateBlock
// does.
func (s *EventEmittingStore) BeginBlockWrite(ctx context.Context, projectID, stream string) (store.BlockWrite, error) {
	ws, ok := s.inner.(store.BlockWriteStore)
	if !ok {
		return nil, fmt.Errorf("content store %T keeps no held block writes", s.inner)
	}
	// The write's own batch: each block it stores stages its block.updated
	// there, and the write's transaction records them when it commits.
	ctx, batch := auditoutbox.Ensure(ctx)
	w, err := ws.BeginBlockWrite(ctx, projectID, stream)
	if err != nil {
		return nil, err
	}
	return &eventBlockWrite{inner: w, store: s, batch: batch, projectID: projectID}, nil
}

// eventBlockWrite publishes block.updated for each block a committed write
// stored, after staging each on the write's batch (auditoutbox) so the events
// commit with the blocks.
type eventBlockWrite struct {
	inner     store.BlockWrite
	store     *EventEmittingStore
	batch     *auditoutbox.Batch
	projectID string
	stored    staged
}

func (w *eventBlockWrite) Hold(ctx context.Context, itemName string, keys []string) ([]*venue.StoredBlock, error) {
	return w.inner.Hold(ctx, itemName, keys)
}

func (w *eventBlockWrite) Store(ctx context.Context, blocks []*venue.StoredBlock) error {
	if err := w.inner.Store(ctx, blocks); err != nil {
		return err
	}
	for _, sb := range blocks {
		if sb != nil && sb.Block != nil {
			w.stored = append(w.stored, w.batch.Stage(w.store.enrich(ctx, platev.Event{
				Type:      platev.EventBlockUpdated,
				Source:    "store",
				ProjectID: w.projectID,
				Data:      map[string]string{"block_id": sb.Block.ID},
			})))
		}
	}
	return nil
}

func (w *eventBlockWrite) Commit() error {
	err := w.inner.Commit()
	w.store.settle(w.stored, err)
	w.stored = nil
	return err
}

func (w *eventBlockWrite) Rollback() error {
	w.store.settle(w.stored, errBlockWriteRolledBack)
	w.stored = nil
	return w.inner.Rollback()
}

// errBlockWriteRolledBack settles a rolled-back write's events unpublished.
var errBlockWriteRolledBack = errors.New("block write rolled back")

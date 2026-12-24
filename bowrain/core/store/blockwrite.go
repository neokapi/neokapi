package store

import (
	"context"

	"github.com/neokapi/neokapi/core/venue"
)

// BlockWriteStore is the optional capability the change service's stream home
// writes through: a read of one item's blocks by key, and a write that holds
// the rows it read from that read until it commits, so a change decided on the
// rows is the change stored on them.
//
// Assert for it rather than for a concrete store type: the event-emitting
// decorator forwards it.
type BlockWriteStore interface {
	// ItemBlocks reads the blocks of one item in document order. keys names
	// the blocks wanted by their durable key (source id), their name or their
	// row id; empty reads every block of the item. It holds nothing.
	ItemBlocks(ctx context.Context, projectID, stream, itemName string, keys []string) ([]*venue.StoredBlock, error)
	// BeginBlockWrite starts a write to one stream. It takes the stream's
	// shared write lock, so a push applying to the stream commits first or
	// waits for the write to.
	BeginBlockWrite(ctx context.Context, projectID, stream string) (BlockWrite, error)
}

// BlockWrite is a write to some blocks of one stream, open until Commit or
// Rollback.
type BlockWrite interface {
	// Hold reads the blocks of one item that keys name, as ItemBlocks does,
	// and holds each row until the write ends: another write to them waits.
	Hold(ctx context.Context, itemName string, keys []string) ([]*venue.StoredBlock, error)
	// BlockAccess reads the access state (BlockAccessStore) of a row Hold
	// holds, as the write finds it.
	BlockAccess(ctx context.Context, blockID string) (string, error)
	// Store writes blocks Hold read back to their rows, with the history and
	// change-log rows of what changed, on the write's transaction. A
	// translation or a block annotation a held row carried and its block no
	// longer does is removed. Each block carries the source revision Hold read
	// as SourceRevision. It creates no row.
	Store(ctx context.Context, blocks []*venue.StoredBlock) error
	// Commit makes the write visible and releases the rows.
	Commit() error
	// Rollback discards the write and releases the rows. It is safe after
	// Commit and more than once.
	Rollback() error
}

// EditionHistoryStore is the optional capability the change service's stream
// home reads an edition's history through: the recorded changes to the content
// of one translation of a block, which block_history keeps.
//
// Assert for it rather than for a concrete store type: the event-emitting
// decorator forwards it.
type EditionHistoryStore interface {
	// EditionHistory returns the rows that changed the content of the
	// translation variant names (its edition key in text form) of a block:
	// added, rewritten or removed, most recent first and at most limit of
	// them. A decision and any other row that records no content are left
	// out. The store bounds limit whatever the caller asks.
	EditionHistory(ctx context.Context, projectID, stream, blockID, variant string, limit int) ([]BlockHistoryEntry, error)
}

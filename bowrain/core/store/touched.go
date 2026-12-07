package store

import (
	"context"

	"github.com/neokapi/neokapi/core/model"
)

// TouchedBlock is one block a feed entry affected, as navigation names it:
// its content key, its structural key, the file it sits in and the
// collection that file belongs to.
type TouchedBlock struct {
	BlockID     string
	ContentHash string
	SourceID    string
	ItemName    string
	Collection  string
}

// TouchedBlockReader is the optional capability of a content store that
// answers which blocks a feed entry affected, one bounded query at a time.
type TouchedBlockReader interface {
	// BlocksWrittenUnder returns a page of the blocks the writes recorded
	// under one correlation id (a push) changed, in reading order, and how
	// many there are in all.
	BlocksWrittenUnder(ctx context.Context, projectID, stream, correlationID string, limit, offset int) ([]TouchedBlock, int, error)
	// TouchedBlocksByID describes the named blocks, in reading order. A block
	// the stream no longer holds is left out.
	TouchedBlocksByID(ctx context.Context, projectID, stream string, ids []string) ([]TouchedBlock, error)
	// TouchedBlockTexts reads the source runs of the named blocks and the
	// runs of each non-empty translation, in one query. A block the stream
	// no longer holds is left out.
	TouchedBlockTexts(ctx context.Context, projectID, stream string, refs []TouchedBlockRef) (map[TouchedBlockRef]TouchedBlockText, error)
}

// TouchedBlockRef names a block as navigation's lists place it: the file it
// sits in and its unit, which is its source id, or its stored id when it has
// no source id.
type TouchedBlockRef struct {
	ItemName string
	Unit     string
}

// Ref is the block's TouchedBlockRef.
func (t TouchedBlock) Ref() TouchedBlockRef {
	unit := t.SourceID
	if unit == "" {
		unit = t.BlockID
	}
	return TouchedBlockRef{ItemName: t.ItemName, Unit: unit}
}

// TouchedBlockText is a block's source and its translations by language.
type TouchedBlockText struct {
	Source  []model.Run
	Targets map[string][]model.Run
}

// TouchedBlocks finds the TouchedBlockReader a content store offers, looking
// through the stores that wrap another (Unwrap), as Governance does.
func TouchedBlocks(s any) (TouchedBlockReader, bool) {
	for s != nil {
		if r, ok := s.(TouchedBlockReader); ok {
			return r, true
		}
		inner, ok := s.(interface{ Unwrap() ContentStore })
		if !ok {
			return nil, false
		}
		s = inner.Unwrap()
	}
	return nil, false
}

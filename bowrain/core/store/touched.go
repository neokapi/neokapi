package store

import "context"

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

package store

import "context"

// TextPlace says where a block or a document stands in a project.
type TextPlace struct {
	Stream   string
	ItemName string
	// BlockID is the store's id of the block, and Unit the key its document
	// marks it with. The place of a document has neither.
	BlockID string
	Unit    string
}

// TextPlaceReader is the optional capability of a content store that finds
// where blocks and documents stand, by the names a record of an earlier change
// holds. One that is gone, or that a retired document held, has no place.
type TextPlaceReader interface {
	// BlockPlaces returns a place for each stream that holds one of the blocks.
	// A stream made from another can hold the same block id.
	BlockPlaces(ctx context.Context, projectID string, blockIDs []string) ([]TextPlace, error)
	// ItemPlaces returns a place for each stream that holds one of the documents.
	ItemPlaces(ctx context.Context, projectID string, names []string) ([]TextPlace, error)
}

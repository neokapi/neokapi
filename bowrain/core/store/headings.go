package store

import (
	"context"

	"github.com/neokapi/neokapi/core/model"
)

// HeadingReader is the optional capability that finds what a text stands under
// in its document, for a surface that shows the text on its own
// (passage.PlaceOf).
type HeadingReader interface {
	// HeadingsAbove answers for the blocks among blockIDs that the stream has.
	HeadingsAbove(ctx context.Context, projectID, stream string, blockIDs []string) (map[string]HeadingAbove, error)
}

// HeadingAbove is the nearest heading above a block in its document.
type HeadingAbove struct {
	// Format is the format of the block's document.
	Format string
	// Runs are the heading's text, empty where none stands within
	// passage.Reach blocks of the block, or of the table a cell stands in.
	Runs []model.Run
}

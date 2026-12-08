package store

import (
	"context"

	"github.com/neokapi/neokapi/core/contextnav"
)

// ItemCoordinateStore holds the point every item of a stream sits at, one row
// per axis, so the project map groups and filters items by an axis with
// indexed queries (contextnav.CoordinateIndex). The rows are derived from the
// stream's governance document and its blocks: a push replaces them whole
// (graph.RefreshItemCoordinates), and the digest they were resolved under
// names the document.
type ItemCoordinateStore interface {
	// ReplaceItemCoordinates replaces a stream's rows with one entry per
	// item, resolved under the governance document of digest.
	ReplaceItemCoordinates(ctx context.Context, projectID, stream, digest string, files []contextnav.FileCoordinates) error
	// ItemCoordinateIndex reads a stream's rows.
	ItemCoordinateIndex(projectID, stream string) contextnav.CoordinateIndex
}

// ItemCoordinates finds the coordinate store behind a content store, looking
// through any decorator that names what it wraps.
func ItemCoordinates(cs ContentStore) (ItemCoordinateStore, bool) {
	for cs != nil {
		if s, ok := cs.(ItemCoordinateStore); ok {
			return s, true
		}
		inner, ok := cs.(interface{ Unwrap() ContentStore })
		if !ok {
			return nil, false
		}
		cs = inner.Unwrap()
	}
	return nil, false
}

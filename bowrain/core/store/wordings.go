package store

import (
	"context"

	"github.com/neokapi/neokapi/core/venue"
)

// WordingReader says which translations a server never had. It is an optional
// capability of a server's store.
type WordingReader interface {
	// NeverHadWordings reports, for each of asked, whether no text of the project
	// ever had that wording as its translation into language, on any stream. It is
	// false for a wording the text it belongs to has or had as its source, and
	// for one of a text whose translations the store has no history of.
	NeverHadWordings(ctx context.Context, projectID, language string, asked []venue.AskedWording) ([]bool, error)
}

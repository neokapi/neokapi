package store

import (
	"context"

	"github.com/neokapi/neokapi/core/venue"
)

// WordingReader says which translations a project has had. It is an optional
// capability of a server's store.
type WordingReader interface {
	// HadWordings reports, for each of asked, whether the text it belongs to has
	// or had that wording, as its translation into language or as its source. It
	// covers the translations of stream and of those it took its content over from,
	// or of every stream where stream is empty. It is true as well for a text whose
	// translation the store has no history of. A text
	// that the project doesn't have had none.
	HadWordings(ctx context.Context, projectID, stream, language string, asked []venue.AskedWording) ([]bool, error)
	// EachWording calls fn with every wording that a text of the project has or
	// had as its translation into language, on any stream, and some of them twice.
	// It stops with the error that fn returns. The call reads the history of the
	// whole project.
	EachWording(ctx context.Context, projectID, language string, fn func(text string) error) error
}

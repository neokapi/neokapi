package store

import "context"

// StreamTreeReads are the reads the tree of a stream is made from, which a push
// compares its files with.
type StreamTreeReads interface {
	UntranslatedReader
	VerdictReader

	GetStream(ctx context.Context, projectID, name string) (*Stream, error)
	ListItems(ctx context.Context, projectID, stream string) ([]*Item, error)
	ListBlockHashes(ctx context.Context, projectID, stream string) ([]BlockHashRow, error)

	// StreamTreeState names the state of everything the reads above return of
	// stream: its row, its files, its texts, what the files last pushed, its
	// decisions, and its translations when translations is set. As long as the
	// name is the same, they return the same. It reads no text.
	StreamTreeState(ctx context.Context, projectID, stream string, translations bool) (string, error)
}

// StreamTreeStore reads a tree. The PostgreSQL store implements it.
type StreamTreeStore interface {
	// ReadStreamTree calls read with the reads of one state of the database, so
	// a tree and the name of its state belong together, whatever is written
	// while the tree is read.
	ReadStreamTree(ctx context.Context, read func(StreamTreeReads) error) error
}

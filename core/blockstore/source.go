package blockstore

import "context"

// SourceFinder is the optional capability of finding the blocks that say the
// same without reading every block. The SQLite block cache implements it.
type SourceFinder interface {
	// BlocksWithSource calls fn for each block the store holds whose source text,
	// without its inline codes, has one of the hashes (model.ComputeContentHash of
	// Block.SourceText). It goes by document and by place in the document, and
	// stops at the first error fn returns, returning it. A block written without
	// its place in a document (BlockIndex) is not among them.
	BlocksWithSource(ctx context.Context, hashes []string, fn func(Listed) error) error
}

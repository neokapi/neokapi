package blockstore

import "context"

// Catalog is the optional capability of answering bounded questions about which
// blocks a store holds without reading them all: how many sit in each
// collection, file or kind, and a page of the blocks in one file or of one kind.
//
// Navigation (core/contextnav) asks these questions one at a time, while a
// person walks the context graph, so each one is a single query on what the
// store indexes. The SQLite block cache answers from its collection index; the
// server's store answers from its item tables. A store that cannot answer
// leaves the interface unimplemented, and navigation says so in its answer
// rather than scanning.
type Catalog interface {
	// CountBlocks counts blocks, grouped as the query says, within the
	// collections it names (every collection when it names none).
	CountBlocks(ctx context.Context, q CountQuery) ([]BlockCount, error)
	// ListBlocks returns one page of the blocks the query selects, in reading
	// order within a file, and the number it selects in all.
	ListBlocks(ctx context.Context, q ListQuery) ([]Listed, int, error)
}

// Listed is one block of a catalog page and the collection it is stored under.
type Listed struct {
	Collection string
	Block      *Block
	// Unit is the key a decision names the block by within its document
	// (BlockIndex.Unit). Empty when the store indexes none, and the block's
	// id then stands for it (UnitOf).
	Unit string
}

// UnitOf is the key a decision ledger names a listed block by: the unit the
// store indexed, else the block's id.
func (l Listed) UnitOf() string {
	if l.Unit != "" {
		return l.Unit
	}
	if l.Block == nil {
		return ""
	}
	return l.Block.ID
}

// UnitBlock is one stored block as a decision ledger addresses it: the file it
// was read from and its unit key, beside its content key and reader id.
type UnitBlock struct {
	Document string
	Unit     string
	Hash     string
	ID       string
}

// UnitLister is the optional capability of listing every block by the address
// a decision names it with, from the store's index and without decoding a
// payload. The context graph's rebuild joins the ledger to the blocks through
// it.
type UnitLister interface {
	BlockUnits(ctx context.Context, fn func(UnitBlock) error) error
}

// CountBy names the grouping of a block count.
type CountBy string

const (
	// CountByCollection groups by the collection a block is stored under.
	CountByCollection CountBy = "collection"
	// CountByDocument groups by the file a block was read from.
	CountByDocument CountBy = "document"
	// CountByKind groups by the block's type, as its reader set it.
	CountByKind CountBy = "kind"
)

// CountQuery scopes a block count.
type CountQuery struct {
	By CountBy
	// Collections restricts the count. Nil counts every collection.
	Collections []string
}

// BlockCount is one group's tally. Only the field the grouping names is set,
// beside Collection, which is always set for a document grouping because a
// file sits in exactly one collection.
type BlockCount struct {
	Collection   string `json:"collection,omitempty"`
	Document     string `json:"document,omitempty"`
	Kind         string `json:"kind,omitempty"`
	Blocks       int    `json:"blocks"`
	Translatable int    `json:"translatable"`
}

// ListQuery selects a page of blocks.
type ListQuery struct {
	// Collections restricts the selection. Nil selects every collection.
	Collections []string
	// Hashes keeps the blocks with these content keys.
	Hashes []string
	// Document keeps the blocks read from one file.
	Document string
	// Kind keeps the blocks of one type when ByKind is set. The empty string
	// then keeps the blocks whose reader set no type.
	Kind   string
	ByKind bool
	// Limit caps the page. It must be positive: a catalog never returns an
	// unbounded list.
	Limit int
	// Offset skips that many blocks of the selection.
	Offset int
}

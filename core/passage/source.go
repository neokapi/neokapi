package passage

import (
	"context"

	"github.com/neokapi/neokapi/core/model"
)

// Source reads the blocks of documents. A checkout and a server each provide
// one, and everything a passage says about containers, roles and cursors is
// worked out over it, so the two cannot disagree.
type Source interface {
	// Stretch reads the blocks of one document around a block, in reading
	// order, and no more of the document than q asks for. A document that
	// does not exist, or that the caller may not see, is a *change.Error with
	// CodeNotFound and Field doc; a block that has gone, Field block; and an
	// edition the project does not write, Field edition.
	Stretch(ctx context.Context, q Query) (*Stretch, error)
}

// Query names the blocks to read.
type Query struct {
	Doc string
	// Block is any key the block answers to. Empty reads from the start of
	// the document.
	Block string
	// Before and After are the most blocks to read on either side of Block.
	Before, After int
	// Edition is the edition the answer shows beside the document's own. A
	// source that keeps it in another file joins it in.
	Edition model.EditionKey
	// Only keeps the blocks it names, and Block whatever it is. Before and
	// After count the blocks kept.
	Only *Only
	// Count asks how many blocks of the whole document stand how.
	Count bool
}

// Stretch is part of a document.
type Stretch struct {
	// Document describes the document, by its canonical name.
	Document Document
	// Edition is set when the name sent was that of one edition's own file:
	// the edition the caller means when they name no other.
	Edition model.EditionKey
	// Blocks are in reading order.
	Blocks []Block
	// At is the index in Blocks of the block asked for, and -1 when the query
	// named none.
	At int
	// MoreBefore and MoreAfter report that the document holds blocks on
	// either side of these.
	MoreBefore, MoreAfter bool
	// Only is what the source narrowed the document to. A source that knows
	// nothing of Query.Only leaves it nil.
	Only *Only
	// Counts answer Query.Count, over the blocks that say the words of Only.
	// A source that counts nothing leaves them nil.
	Counts *Counts
}

// Block is a block as a source reads it.
type Block struct {
	*model.Block
	// ID is the handle the source's other routes take for the block, where it
	// is not the block's key.
	ID string
	// SourceRev is the revision of the document's own edition, where the
	// source keeps one. Empty, it is worked out from the content.
	SourceRev string
	// Status is where the edition asked for stands, where the source records
	// that beside the content. Empty, the edition's own status is used.
	Status string
	// Stale reports that the edition was made from a source that has changed.
	Stale bool
	// Rejected reports that a reviewer rejected the wording of the edition,
	// and AwaitsDraft that a new draft of it is due, so that no reviewer has
	// anything to decide.
	Rejected, AwaitsDraft bool
	// Access and SourceAccess limit who may change the edition asked for and
	// the document's own, where the source holds a text back.
	Access, SourceAccess *Access
	// Shows is the text of the same document the block shows again
	// (model.CellPosition.Repeats). Nil is a block with words of its own, and one
	// that names a text the document does not hold.
	Shows *model.Block
}

// Repeated is the name of the text b shows again, and empty for a block with
// words of its own. The name comes from the file, so a source looks it up in the
// document the block is from and nowhere else, and shows the block's own words
// where that document has no such text.
func Repeated(b *model.Block) string {
	if b == nil || b.Translatable {
		return ""
	}
	if s, ok := b.Structure(); ok && s != nil && s.Cell != nil {
		return s.Cell.Repeats
	}
	return ""
}

// asShown is b with the words a reader of the document sees in it: the text it
// repeats, in every edition that has one, or what a worksheet shows for the value
// it stores.
func (b Block) asShown() Block {
	if b.Translatable {
		return b
	}
	if b.Shows != nil {
		b.Block = b.Showing(b.Shows)
		return b
	}
	display, valued := b.Properties[model.PropCellDisplay]
	if !valued {
		return b
	}
	stored := model.RunsText(b.SourceRuns())
	shown := *b.Block
	shown.Editions = make(map[model.EditionKey]*model.Edition, len(b.Editions))
	for k, e := range b.Editions {
		own := *e
		// A translated file can hold another value than the document.
		if model.RunsText(e.Runs) == stored {
			own.Runs = []model.Run{{Text: &model.TextRun{Text: display}}}
		}
		shown.Editions[k] = &own
	}
	b.Block = &shown
	return b
}

// Marker gathers marks. It is asked about the blocks of one answer at a time,
// so it reads what is recorded about those and nothing else.
type Marker interface {
	// Kinds are the kinds of mark it gathers.
	Kinds() []MarkKind
	// Marks returns the marks of its kinds on q's blocks. A mark names its
	// block and edition, and its span where it sits on words: the reader adds
	// the document, the words and their occurrence.
	Marks(ctx context.Context, q MarkQuery) ([]Mark, error)
}

// MarkQuery is what a Marker is asked about.
type MarkQuery struct {
	Document Document
	// Edition is the edition the answer shows, and the zero key when it shows
	// the document's own.
	Edition model.EditionKey
	Blocks  []Block
}

package store

import (
	"context"
	"time"

	"github.com/neokapi/neokapi/core/model"
)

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
	// TouchedBlockTexts reads the source runs of the named blocks and the
	// runs of each non-empty translation, in one query. A block the stream
	// no longer holds is left out.
	TouchedBlockTexts(ctx context.Context, projectID, stream string, refs []TouchedBlockRef) (map[TouchedBlockRef]TouchedBlockText, error)
	// WorkedTexts reads the texts somebody worked on, in the order of refs and
	// in one query. A text the stream no longer holds is left out, so each
	// answer names the ref it is for.
	WorkedTexts(ctx context.Context, refs []WorkedTextRef) ([]WorkedText, error)
}

// WorkedTextRef names a text somebody worked on: the block, the variant of its
// translation (empty for the source text), who worked on it and when. Their work
// runs from Since to Until, both included.
type WorkedTextRef struct {
	ProjectID, Stream, BlockID, Locale, Author string
	// Agent is set for the work of an agent under the author's login, which the
	// history keeps apart from what they wrote by hand.
	Agent        bool
	Since, Until time.Time
}

// WorkedText is a text as somebody's work left it.
type WorkedText struct {
	// Ref is the index of the ref this text answers.
	Ref int
	// ItemName is the document, and Unit the text's place in it
	// (TouchedBlockRef.Unit).
	ItemName, Unit string
	Source         []model.Run
	// Text is the translation as it was when the work ended, and Was what it was
	// before the author changed it. Was is nil when they left the words alone,
	// and for a translation that had none. For the source text, whose earlier
	// wordings nothing keeps, both are nil.
	Text, Was []model.Run
}

// TouchedBlockRef names a block as navigation's lists place it: the file it
// sits in and its unit, which is its source id, or its stored id when it has
// no source id.
type TouchedBlockRef struct {
	ItemName string
	Unit     string
}

// Ref is the block's TouchedBlockRef.
func (t TouchedBlock) Ref() TouchedBlockRef {
	unit := t.SourceID
	if unit == "" {
		unit = t.BlockID
	}
	return TouchedBlockRef{ItemName: t.ItemName, Unit: unit}
}

// TouchedBlockText is a block's source and its translations by language.
type TouchedBlockText struct {
	Source  []model.Run
	Targets map[string][]model.Run
}

// TouchedBlocks finds the TouchedBlockReader a content store offers, looking
// through the stores that wrap another (Unwrap), as Governance does.
func TouchedBlocks(s any) (TouchedBlockReader, bool) {
	return Capability[TouchedBlockReader](s)
}

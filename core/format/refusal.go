package format

import (
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/core/model"
)

// BlockRefusedError reports one block a writer cannot write as it was given:
// content the format has no way to hold, such as a line break in a value
// that is one line. The writer returns it from Write. What it had written by
// then is no document, and the caller discards it.
//
// It names the block and the edition, so a caller that changed several
// blocks of a document can tell which change the writer refused. The change
// service's file home refuses the operation that changed that edition of the
// block and leaves the others to be applied without it (BlockRefusal).
type BlockRefusedError struct {
	// Format is the writer's format id.
	Format string
	// BlockID and BlockName identify the block.
	BlockID   string
	BlockName string
	// Locale is the edition being written, empty when writing the source.
	Locale model.LocaleID
	// Err is the reason, in the format's terms.
	Err error
}

// RefuseBlock returns a *BlockRefusedError for block as the format's writer
// writes it in locale, with err as the reason.
//
// err must be the writer's own finding about the block's content: what the
// format cannot hold. An error from the output, the skeleton or anything
// else the writer did not decide is returned as it is, never through
// RefuseBlock, or a failed write would be reported as a refused operation
// and the other operations sent again.
func RefuseBlock(formatName string, locale model.LocaleID, block *model.Block, err error) *BlockRefusedError {
	e := &BlockRefusedError{Format: formatName, Locale: locale, Err: err}
	if block != nil {
		e.BlockID = block.ID
		e.BlockName = block.Name
	}
	return e
}

func (e *BlockRefusedError) Error() string {
	return fmt.Sprintf("%s writer: block %s: %v", e.Format, blockLabel(e.BlockID, e.BlockName, e.Locale), e.Err)
}

func (e *BlockRefusedError) Unwrap() error { return e.Err }

// blockLabel names a block in a writer's error: its id, its name when it has
// one, and the edition when it is not the source.
func blockLabel(id, name string, locale model.LocaleID) string {
	where := id
	if name != "" && name != id {
		where = fmt.Sprintf("%s (%s)", id, name)
	}
	if !locale.IsEmpty() {
		where = fmt.Sprintf("%s [%s]", where, locale)
	}
	return where
}

// BlockRefusal is the block and edition a writer's error refuses, and the
// reason without the block's name.
type BlockRefusal struct {
	BlockID string
	Locale  model.LocaleID
	Reason  error
}

// AsBlockRefusal reports whether err is a writer's refusal of one block: a
// *BlockRefusedError, or an *UnrepresentableValueError, which refuses a block
// for a character its format cannot represent. Any other error is a document
// the writer could not write.
func AsBlockRefusal(err error) (BlockRefusal, bool) {
	var refused *BlockRefusedError
	if errors.As(err, &refused) && refused.BlockID != "" {
		return BlockRefusal{BlockID: refused.BlockID, Locale: refused.Locale, Reason: refused.Err}, true
	}
	var value *UnrepresentableValueError
	if errors.As(err, &value) && value.BlockID != "" {
		return BlockRefusal{BlockID: value.BlockID, Locale: value.Locale, Reason: value.Err}, true
	}
	return BlockRefusal{}, false
}

// EditChecker is implemented by a writer that loses something of the original
// document when it writes it back, whatever the edit is.
type EditChecker interface {
	// CheckEdit returns an *EditRefusedError when the original document holds
	// something an edit in place would lose. It reads the original the writer
	// was given (SourcePathSetter, OriginalContentSetter). A run that writes a
	// new file, such as a translation, does not ask.
	CheckEdit() error
}

// EditRefusedError reports a document that cannot be edited in place.
type EditRefusedError struct {
	// Capability is what the writer lacks, as a machine reads it.
	Capability string
	// Reason says what the document holds, what an edit would do to it, and
	// what a person can do first. A caller puts the file's name before it.
	Reason string
}

func (e *EditRefusedError) Error() string { return e.Reason }

// CheckEdit returns the reason writer gives not to edit its original document
// in place, or nil when it gives none.
func CheckEdit(writer DataFormatWriter) error {
	if c, ok := writer.(EditChecker); ok {
		return c.CheckEdit()
	}
	return nil
}

package format

import (
	"fmt"

	"github.com/neokapi/neokapi/core/model"
)

// SourceLanguage is the language a file built from blocks states for their
// source texts: declared, which the document's layer names, or else the one the
// blocks were read in (model.Block.SourceLocale). A format whose files have to
// state it refuses blocks that name none, because a reader would otherwise take
// them for texts in a language of its own choosing. A document with no blocks
// has nothing to state a language for.
func SourceLanguage(formatName string, declared model.LocaleID, blocks []*model.Block) (model.LocaleID, error) {
	if !declared.IsEmpty() {
		return declared, nil
	}
	for _, b := range blocks {
		if b != nil && !b.SourceLocale.IsEmpty() {
			return b.SourceLocale, nil
		}
	}
	if len(blocks) == 0 {
		return "", nil
	}
	return "", fmt.Errorf("%s writer: the file has to state its source language, and the content names none", formatName)
}

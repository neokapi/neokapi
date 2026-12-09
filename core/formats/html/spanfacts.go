package html

import (
	"strings"

	"github.com/neokapi/neokapi/core/formats/internal/spanmarkup"
	"github.com/neokapi/neokapi/core/model"
)

// markSpanFacts records the span facts a block's inline markup declares: the
// language of an element that carries lang= or xml:lang=, and the role of a
// <q>, <cite>, <code>, <kbd> or <samp>. It runs once, as the block is sent, so
// it sees the runs the block is read with.
func markSpanFacts(b *model.Block) {
	if spanmarkup.Recorded(b) {
		return
	}
	spanmarkup.MarkWrapping(b, func(open *model.PcOpenRun) bool {
		return strings.HasPrefix(open.SubType, "html:")
	})
}

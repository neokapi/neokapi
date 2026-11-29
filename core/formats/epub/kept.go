package epub

import (
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/html"
	"github.com/neokapi/neokapi/core/model"
)

var _ format.ContentKeeper = (*Writer)(nil)

// subfilterLayer is the prefix of the layer id a content document read by
// the HTML reader is qualified with (emitSubfiltered).
const subfilterLayer = "sf"

// xmlSpace is the white space the reader trims from the text it extracts
// from a content document itself.
const xmlSpace = " \t\r\n"

// KeptRuns implements format.ContentKeeper. A content document the HTML
// reader read keeps what HTML keeps (html.KeptRuns). Text the reader extracts
// from a content document itself is trimmed of white space at its ends, so
// it keeps none there.
func (w *Writer) KeptRuns(b *model.Block, runs []model.Run) []model.Run {
	switch {
	case b == nil:
		return runs
	case readByHTML(b):
		return html.KeptRuns(b, runs)
	}
	return format.TrimRunEdges(runs, xmlSpace)
}

// readByHTML reports whether the HTML reader read b, from the layer its id is
// qualified with.
func readByHTML(b *model.Block) bool {
	layer, _, ok := strings.Cut(b.ID, model.MemberIDSeparator)
	return ok && strings.HasPrefix(layer, subfilterLayer)
}

package jsx

import (
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/formats/internal/spanmarkup"
	"github.com/neokapi/neokapi/core/model"
)

// markSpanFacts records what the inline HTML elements of a component declare,
// as the HTML reader does: the language of an element with lang="fr", and the
// role of a <q>, <cite>, <code>, <kbd> or <samp>. JSX writes an HTML element
// in lower case and a component with a capital, so <Code> records nothing.
func markSpanFacts(b *model.Block) {
	spanmarkup.MarkWrapping(b, func(open *model.PcOpenRun) bool {
		first, _ := utf8.DecodeRuneInString(open.SubType)
		return open.Type == "jsx:element" && first >= 'a' && first <= 'z'
	})
}

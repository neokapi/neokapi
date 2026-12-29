package openxml

import (
	"github.com/neokapi/neokapi/core/formats/internal/spanmarkup"
	"github.com/neokapi/neokapi/core/model"
)

// markSpanLanguages records a language span fact over each stretch of a
// paragraph whose runs declare (<w:lang w:val>) a language other than the
// one the document is read as (spanmarkup.MarkStretches).
func markSpanLanguages(b *model.Block, langs []langStretch, source model.LocaleID) {
	if len(langs) == 0 {
		return
	}
	stretches := make([]spanmarkup.Stretch, len(langs))
	for i, st := range langs {
		stretches[i] = spanmarkup.Stretch{Start: st.start, End: st.end, Language: st.lang}
	}
	spanmarkup.MarkStretches(b, stretches, source)
}

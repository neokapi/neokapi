package openxml

import (
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// markSpanLanguages records a language span fact over each stretch of a
// paragraph whose runs declare (<w:lang w:val>) a language other than the
// one the document is read as. Adjacent stretches in one language join into
// one span. Word writes w:lang on nearly every run, usually naming the
// document's own language or a regional form of it, so only a different
// primary language is a fact worth recording.
func markSpanLanguages(b *model.Block, langs []langStretch, source model.LocaleID) {
	sourceLang := primaryLanguage(string(source))
	var open *langStretch
	at := model.NewRunCursor(b.SourceRuns())
	flush := func() {
		if open != nil && open.end > open.start {
			start := at.Position(open.start)
			b.MarkSpanLanguage(model.SpanAnchor(start, at.Position(open.end)), open.lang)
		}
		open = nil
	}
	for _, st := range langs {
		if st.lang == "" || primaryLanguage(st.lang) == sourceLang {
			flush()
			continue
		}
		if open != nil && open.lang == st.lang && open.end == st.start {
			open.end = st.end
			continue
		}
		flush()
		open = &st
	}
	flush()
}

// primaryLanguage is a tag's language subtag, lower case: "fr" for "fr-CA".
func primaryLanguage(tag string) string {
	lang, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(tag)), "-")
	return lang
}

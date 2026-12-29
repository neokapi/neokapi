package vtt

import (
	"strings"

	"github.com/neokapi/neokapi/core/formats/internal/spanmarkup"
	"github.com/neokapi/neokapi/core/model"
)

// markSpanFacts records a language span fact over the words of each
// `<lang de>…</lang>` pair in a cue.
func markSpanFacts(b *model.Block) {
	model.PairedCodeSpans(b.SourceRuns(), func(open *model.PcOpenRun, inner model.Anchor) {
		if open.SubType == "vtt:lang" {
			b.MarkSpanLanguage(inner, langTagLanguage(open.Data))
		}
	})
}

// langTagLanguage is the language of a WebVTT language tag, `de` for
// `<lang.loud de>`: what follows the first white space, after the tag's name
// and classes.
func langTagLanguage(tag string) string {
	inner := strings.TrimSuffix(strings.TrimPrefix(tag, "<"), ">")
	i := strings.IndexAny(inner, " \t\n\r\f")
	if i < 0 {
		return ""
	}
	return spanmarkup.Language(inner[i:])
}

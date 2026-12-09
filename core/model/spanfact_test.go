package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLanguageTagOfMarkup(t *testing.T) {
	for _, tt := range []struct{ tag, want string }{
		{`<span lang="fr">`, "fr"},
		{`<i lang='la' class="x">`, "la"},
		{`<span xml:lang="de-CH">`, "de-CH"},
		{`<span LANG=nb>`, "nb"},
		{`<a hreflang="fr" href="/x">`, ""},
		{`<span data-lang="fr">`, ""},
		{`<span>`, ""},
	} {
		assert.Equal(t, tt.want, LanguageTagOfMarkup(tt.tag), tt.tag)
	}
}

func TestSpanFacts(t *testing.T) {
	runs := []Run{
		{Text: &TextRun{Text: "He said "}},
		{PcOpen: &PcOpenRun{ID: "1", Data: `<span lang="fr">`}},
		{Text: &TextRun{Text: "je ne sais quoi"}},
		{PcClose: &PcCloseRun{ID: "1", Data: `</span>`}},
		{Text: &TextRun{Text: "."}},
	}
	b := NewRunsBlock("b1", runs)
	var inners []Anchor
	PairedCodeSpans(runs, func(open *PcOpenRun, inner Anchor) {
		inners = append(inners, inner)
		b.MarkSpanLanguage(inner, LanguageTagOfMarkup(open.Data))
		b.MarkSpanRole(inner, SpanRoleQuotation)
	})
	assert.Len(t, inners, 1)
	b.MarkSpanLanguage(SpanAnchor(RunPos{Run: 0}, RunPos{Run: 0}), "de") // empty: recorded as nothing

	facts := b.SpanFacts()
	if assert.Len(t, facts, 2) {
		assert.Equal(t, "fr", facts[0].Language)
		assert.Equal(t, SpanRoleQuotation, facts[1].Role)
		assert.Equal(t, "je ne sais quoi", facts[0].Text(b.SourceRuns()))
	}
	assert.True(t, ValidSpanRole(SpanRoleProductName))
	assert.False(t, ValidSpanRole("slogan"))
}

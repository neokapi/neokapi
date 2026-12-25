package model

import (
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
		b.MarkSpanLanguage(inner, "fr")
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

func TestPairedCodeSpans(t *testing.T) {
	open := func(id string) Run { return Run{PcOpen: &PcOpenRun{ID: id}} }
	end := func(id string) Run { return Run{PcClose: &PcCloseRun{ID: id}} }
	many := make([]Run, 0, 200_001)
	for range 200_000 {
		many = append(many, open("1"))
	}
	many = append(many, open("2"))

	for name, tc := range map[string]struct {
		runs []Run
		want []string
	}{
		"none":                      {[]Run{{Text: &TextRun{Text: "x"}}}, nil},
		"one in the other":          {[]Run{open("1"), open("2"), end("2"), end("1")}, []string{"1 1-3", "2 2-2"}},
		"one after the other":       {[]Run{open("1"), end("1"), open("1"), end("1")}, []string{"1 1-1", "1 3-3"}},
		"across each other":         {[]Run{open("1"), open("2"), end("1"), end("2")}, []string{"1 1-2", "2 2-3"}},
		"an end for two of them":    {[]Run{open("1"), open("1"), end("1"), end("1")}, []string{"1 1-2", "1 2-2"}},
		"an end before its start":   {[]Run{end("1"), open("1")}, nil},
		"one that is left open":     {[]Run{open("1"), open("2"), end("2")}, []string{"2 2-2"}},
		"many that are left open":   {many, nil},
		"many, and the last closes": {append(slices.Clone(many), end("2")), []string{"2 200001-200001"}},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			PairedCodeSpans(tc.runs, func(open *PcOpenRun, inner Anchor) {
				got = append(got, fmt.Sprintf("%s %d-%d", open.ID, inner.Start.Run, inner.End.Run))
			})
			assert.Equal(t, tc.want, got)
		})
	}
}

func codedLatin(target []Run) *Block {
	b := NewRunsBlock("b1", []Run{
		{Text: &TextRun{Text: "Say "}},
		{PcOpen: &PcOpenRun{ID: "1", Data: `<span lang="la">`}},
		{Text: &TextRun{Text: "festina lente"}},
		{PcClose: &PcCloseRun{ID: "1", Data: `</span>`}},
		{Text: &TextRun{Text: " and Harbor Pro often."}},
	})
	b.MarkSpanLanguage(SpanAnchor(RunPos{Run: 2}, RunPos{Run: 3}), "la")
	b.MarkSpanRole(RangeAnchor(b.SourceRuns(), 22, 32), SpanRoleProductName) // "Harbor Pro"
	if target != nil {
		b.SetTargetRuns("nb", target)
	}
	return b
}

// A span inside a paired code is found inside the translation's code of the
// same id, wherever the translation moved it; any other span where its words
// appear once.
func TestAlignAndCarrySpanFacts(t *testing.T) {
	b := codedLatin([]Run{
		{Text: &TextRun{Text: "Harbor Pro: si ofte "}},
		{PcOpen: &PcOpenRun{ID: "1", Data: `<span lang="la">`}},
		{Text: &TextRun{Text: "skynd deg"}},
		{PcClose: &PcCloseRun{ID: "1", Data: `</span>`}},
		{Text: &TextRun{Text: "."}},
	})
	assert.Equal(t, "Harbor Pro", SpanFact{Range: RangeAnchor(b.SourceRuns(), 22, 32)}.Text(b.SourceRuns()))

	aligned := b.AlignSpanFacts("nb")
	if assert.Len(t, aligned, 2) {
		target := b.TargetRuns("nb")
		assert.Equal(t, "skynd deg", RunsText(aligned[0].Target.ExtractRuns(target)), "found in the code of the same id")
		assert.Equal(t, "Harbor Pro", RunsText(aligned[1].Target.ExtractRuns(target)), "found by its words")
	}

	assert.Equal(t, 2, b.CarrySpanFacts("nb"))
	facts := b.TargetSpanFacts("nb")
	if assert.Len(t, facts, 2) {
		assert.Equal(t, "la", facts[0].Language)
		assert.Equal(t, SpanRoleProductName, facts[1].Role)
	}
	assert.Equal(t, "2:0-3:0", b.editionOverlay(OverlayLanguage, Variant("nb")).Spans[0].Props[SpanPropSource])
	assert.Len(t, b.SpanFacts(), 2, "the source keeps its own")

	// A new translation that loses the product name replaces what was carried.
	b.SetTargetRuns("nb", []Run{{Text: &TextRun{Text: "Si noe annet."}}})
	assert.Equal(t, 0, b.CarrySpanFacts("nb"))
	assert.Empty(t, b.TargetSpanFacts("nb"))
}

// Words that appear twice in the translation give no single position.
func TestAlignSpanFactsSkipsAmbiguousWords(t *testing.T) {
	b := codedLatin([]Run{{Text: &TextRun{Text: "Harbor Pro og Harbor Pro."}}})
	assert.Empty(t, b.AlignSpanFacts("nb"))
	assert.Empty(t, codedLatin(nil).AlignSpanFacts("nb"), "no translation, nothing to align")
}

// Words found inside a longer word are not the span's words.
func TestAlignSpanFactsMatchesWholeWords(t *testing.T) {
	b := codedLatin([]Run{{Text: &TextRun{Text: "Harbor Products og Harbor Pro."}}})
	aligned := b.AlignSpanFacts("nb")
	require.Len(t, aligned, 1)
	target := b.TargetRuns("nb")
	assert.Equal(t, "Harbor Pro", RunsText(aligned[0].Target.ExtractRuns(target)))
	start, _ := aligned[0].Target.TextSpan(target)
	assert.Equal(t, 19, start, "the second, whole-word occurrence")

	assert.Empty(t, codedLatin([]Run{{Text: &TextRun{Text: "Harbor Products."}}}).AlignSpanFacts("nb"))
}

package tools

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// Only the words at the span's position are masked: the same word elsewhere
// in the block stays for the model to translate.
func TestMaskKeptSpansMasksByPosition(t *testing.T) {
	runs := []model.Run{{Text: &model.TextRun{Text: "Pass a as a flag."}}}
	masked, spans := maskKeptSpans(runs, []model.Anchor{model.RangeAnchor(runs, 5, 6)})
	require.Equal(t, map[int]string{0: "a"}, spans)
	assert.Equal(t, "Pass [[KEEP_0]] as a flag.", model.RunsText(masked))
	assert.Equal(t, "Pass a as a flag.", model.RunsText(runs), "the source runs are not changed")
	assert.Equal(t, "Pass a as a flag.", blockMask{spans: spans}.original(model.RunsText(masked)))
}

// Two spans in one run, a span across two text runs, and a span inside a
// paired code are each masked; a span that crosses a code or overlaps
// another is not.
func TestMaskKeptSpansAcrossRuns(t *testing.T) {
	runs := []model.Run{
		{Text: &model.TextRun{Text: "Say "}},            // 0
		{Text: &model.TextRun{Text: "festina "}},        // 1
		{Text: &model.TextRun{Text: "lente and carpe"}}, // 2
		{PcOpen: &model.PcOpenRun{ID: "1"}},             // 3
		{Text: &model.TextRun{Text: "diem"}},            // 4
		{PcClose: &model.PcCloseRun{ID: "1"}},           // 5
		{Text: &model.TextRun{Text: " now."}},           // 6
	}
	kept := []model.Anchor{
		model.SpanAnchor(model.RunPos{Run: 1}, model.RunPos{Run: 2, Offset: 5}),             // festina lente
		model.SpanAnchor(model.RunPos{Run: 4}, model.RunPos{Run: 5}),                        // diem
		model.SpanAnchor(model.RunPos{Run: 2, Offset: 10}, model.RunPos{Run: 4, Offset: 4}), // carpe diem: crosses a code
		model.SpanAnchor(model.RunPos{Run: 2}, model.RunPos{Run: 2, Offset: 3}),             // overlaps the first
	}
	masked, spans := maskKeptSpans(runs, kept)
	assert.ElementsMatch(t, []string{"festina lente", "diem"}, []string{spans[0], spans[1]})
	assert.Len(t, spans, 2)
	assert.NotContains(t, model.RunsText(masked), "festina")
	assert.NotContains(t, model.RunsText(masked), "diem")
	assert.Contains(t, model.RunsText(masked), "carpe")
	assert.True(t, model.RunsHaveInlineCodes(masked), "the codes stay")
	assert.Equal(t, model.RunsText(runs), blockMask{spans: spans}.original(model.RunsText(masked)))
}

// A term that a sentinel contains does not rewrite the sentinel, whichever was
// masked first.
func TestDNTMaskPassesOverSentinels(t *testing.T) {
	masked, restore := dntMask("Use [[KEEP_0]] with DNT and KEEP_1 here.", sanitizeDNT([]string{"DNT", "KEEP", "1", "_"}))
	assert.Contains(t, masked, "[[KEEP_0]]")
	assert.NotContains(t, masked, " DNT ")
	full := blockMask{spans: map[int]string{0: "festina lente"}}.original(dntRestore(masked, restore))
	assert.Equal(t, "Use festina lente with DNT and KEEP_1 here.", full)
}

// A kept span whose end comes before its start, as a crafted document can
// carry, is skipped rather than sliced: masking never panics on it.
func TestMaskKeptSpansSkipsAReversedSpan(t *testing.T) {
	runs := []model.Run{{Text: &model.TextRun{Text: "Pass a as a flag."}}}
	reversed := model.SpanAnchor(model.RunPos{Run: 0, Offset: 6}, model.RunPos{Run: 0, Offset: 2})
	var masked []model.Run
	var spans map[int]string
	require.NotPanics(t, func() { masked, spans = maskKeptSpans(runs, []model.Anchor{reversed}) })
	assert.Empty(t, spans)
	assert.Equal(t, "Pass a as a flag.", model.RunsText(masked))
}

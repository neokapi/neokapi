package primpact

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// An overlay's check never fails: it is neutral while a language has blocks
// left for main or blocks that fail a check, and green once content memory
// covered every block and the checks pass.
func TestOverlayReport(t *testing.T) {
	done := OverlayReport{Languages: []OverlayLanguage{{Locale: "fr", Translated: 4, Total: 4}}}
	assert.Equal(t, "success", done.Conclusion())
	assert.Equal(t, "Translated from content memory, checks pass", done.Title())

	open := OverlayReport{
		ProjectName: "Demo", OverlayURL: "https://example.test/w/p/x/s/pr/7",
		Languages: []OverlayLanguage{
			{Locale: "fr", Translated: 3, Total: 4},
			{Locale: "de", Translated: 4, Total: 4, FailingChecks: 1},
		},
	}
	assert.Equal(t, "neutral", open.Conclusion())
	assert.Equal(t, "1 block left for main, 1 block fails a check", open.Title())
	out := open.CheckOutput()
	assert.Contains(t, out.Summary, "| fr | 3 of 4 | 1 | 0 |")
	assert.Contains(t, out.Summary, "| de | 4 of 4 | 0 | 1 |")
	assert.Contains(t, out.Summary, "(https://example.test/w/p/x/s/pr/7)")
	assert.NotContains(t, out.Summary, "fail the pull request")

	assert.Equal(t, "success", OverlayReport{}.Conclusion())
	assert.Equal(t, "No target languages", OverlayReport{}.Title())
}

// A suspended opt-in says why and how to draft again.
func TestOverlayReport_Suspended(t *testing.T) {
	r := OverlayReport{
		DraftingSuspended: "the fork pushed abc1234 after drafting was turned on",
		Languages:         []OverlayLanguage{{Locale: "fr", Translated: 1, Total: 2}},
	}
	out := r.CheckOutput()
	assert.Contains(t, out.Summary, "Drafting is suspended: the fork pushed abc1234 after drafting was turned on.")
	assert.Contains(t, out.Summary, "`bowrain:draft` label again")
	assert.Equal(t, "1 block left for main", out.Title)
}

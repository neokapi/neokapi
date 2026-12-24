package contextnav

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/kbf"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

func TestParseRef(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Ref
	}{
		{"block:k1_abc", Ref{Kind: KindBlock, ID: "k1_abc"}},
		{"term:c-memory", Ref{Kind: KindConcept, ID: "c-memory"}},
		{"concept:c-memory", Ref{Kind: KindConcept, ID: "c-memory"}},
		{"point:support/docs", Ref{Kind: KindPoint, ID: "support/docs"}},
		{"point:", Ref{Kind: KindPoint}},
		{"decision:docs/a.md|p1|nb", Ref{Kind: KindDecision, ID: "docs/a.md|p1|nb"}},
		{"person:", Ref{Kind: KindPerson}},
		{" Voice:Fjordline ", Ref{Kind: KindVoice, ID: "Fjordline"}},
	} {
		got, err := ParseRef(tc.in)
		require.NoError(t, err, tc.in)
		assert.Equal(t, tc.want, got, tc.in)
	}
	for _, bad := range []string{"k1_abc", "block:", "planet:mars", "collection:"} {
		_, err := ParseRef(bad)
		assert.Error(t, err, bad)
	}
}

func TestDecisionRefIDRoundTrips(t *testing.T) {
	for _, parts := range [][3]string{
		{"docs/a.md", "p1", "nb"},
		{"a|b", "c~d", "nb;tone=formal"},
		{"a", "b|c", "nb"},
	} {
		id := DecisionRefID(parts[0], parts[1], parts[2])
		d, u, v, err := ParseDecisionRefID(id)
		require.NoError(t, err, id)
		got := [3]string{d, u, v}
		assert.Equal(t, parts, got, id)
	}
	assert.Equal(t, "docs/a.md|p1|nb", DecisionRefID("docs/a.md", "p1", "nb"), "an ordinary id reads plainly")
	assert.NotEqual(t, DecisionRefID("a|b", "c", "nb"), DecisionRefID("a", "b|c", "nb"))
}

func TestPointKey(t *testing.T) {
	assert.Empty(t, PointKey("", ""))
	assert.Equal(t, "support", PointKey("support", ""))
	assert.Equal(t, "docs", PointKey("", "docs"))
	assert.Equal(t, "support/docs", PointKey("support", "docs"))
}

func TestDistinctiveWordsTakesTheLongestOnce(t *testing.T) {
	got := distinctiveWords("Reuse comes from the content memory, the content memory!", 3)
	assert.Equal(t, []string{"content", "memory", "comes"}, got)
	assert.Empty(t, distinctiveWords("a an the", 3), "short words identify nothing")
}

func TestSnippetCapsLongText(t *testing.T) {
	s := snippet(strings.Repeat("word ", 50))
	assert.LessOrEqual(t, len([]rune(s)), snippetRunes)
	assert.Equal(t, "a b", snippet("  a \n b "))
}

func TestContentOfCarriesEveryLanguageCapped(t *testing.T) {
	b := &kbf.Block{ID: "p1", Hash: "k1"}
	b.SetSourceRuns([]model.Run{model.TextR(strings.Repeat("é", ContentRunes+5))})
	b.SetEdition("nb", kbf.Edition{Runs: []model.Run{model.TextR("Hei")}, Status: "translated"})
	b.SetEdition("fr", kbf.Edition{Runs: []model.Run{model.TextR("Salut")}})
	c := contentOf(b, "en")
	assert.Equal(t, ContentRunes, c.Cap)
	assert.Equal(t, "en", c.Source.Locale)
	assert.True(t, c.Source.Truncated)
	assert.Len(t, []rune(c.Source.Text), ContentRunes, "cut at the cap, in characters")
	assert.Nil(t, c.Source.Runs, "a cut text carries no runs")
	assert.Equal(t, []ContentText{
		{Locale: "fr", Text: "Salut", Runs: []model.Run{model.TextR("Salut")}},
		{Locale: "nb", Text: "Hei", Status: "translated", Runs: []model.Run{model.TextR("Hei")}},
	}, c.Targets)
	assert.Empty(t, c.Markup, "a block with no Markdown document is plain text")
}

func TestContentOfCarriesRunsAndMarkup(t *testing.T) {
	b := &kbf.Block{ID: "p1", Hash: "k1"}
	b.Properties.File = "checks/comment-style.yaml"
	runs := []model.Run{
		model.TextR("Hold to the limits under `style.comments`, for "),
		model.PhR(model.PlaceholderRun{ID: "1", Equiv: "{n}"}),
	}
	b.SetSourceRuns(runs)
	c := contentOf(b, "en")
	assert.Equal(t, runs, c.Source.Runs)
	assert.Equal(t, passage.MarkupMarkdown, c.Markup)
	assert.Equal(t, "p1", c.Unit, "the structural key a document preview marks the block with")
}

func TestABlockReadsACharacterReferenceAsItsCharacter(t *testing.T) {
	b := &kbf.Block{ID: "p1", Hash: "k1"}
	b.SetSourceRuns([]model.Run{
		model.TextR("Fast "),
		model.PhR(model.PlaceholderRun{ID: "1", Type: "code:entity", SubType: "html:entity", Data: "&mdash;"}),
		model.TextR(" and safe"),
	})
	assert.Equal(t, "Fast \u2014 and safe", contentOf(b, "en").Source.Text)
	assert.Equal(t, "Fast \u2014 and safe", Sources{}.blockItem(b, "").Text)
}

func TestSortDecisionsNewestPagesAlike(t *testing.T) {
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	ds := []Decision{
		{Document: "a", Unit: "u2", Variant: "fr", At: at},
		{Document: "a", Unit: "u1", Variant: "fr", At: at},
		{Document: "a", Unit: "u3", Variant: "fr", At: at.Add(time.Hour)},
	}
	sortDecisionsNewest(ds)
	assert.Equal(t, []string{"u3", "u1", "u2"}, []string{ds[0].Unit, ds[1].Unit, ds[2].Unit})
}

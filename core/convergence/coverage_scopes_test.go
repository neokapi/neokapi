package convergence

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/gate"
)

func TestCoverageTally_ScopesAndStale(t *testing.T) {
	tally := NewCoverageTally()
	tally.Add(Scope{Collection: "docs", Locale: "fr"}, "translated")
	tally.AddStale(Scope{Collection: "docs", Locale: "fr"}, false)
	tally.Add(Scope{Collection: "app", Locale: "nb"}, "")
	tally.Add(Scope{Collection: "docs", Locale: "de"}, "draft")

	assert.Equal(t, []Scope{
		{Collection: "app", Locale: "nb"},
		{Collection: "docs", Locale: "de"},
		{Collection: "docs", Locale: "fr"},
	}, tally.Scopes())
	assert.Equal(t, 1, tally.Stale(Scope{Collection: "docs", Locale: "fr"}))
	assert.Equal(t, 0, tally.Stale(Scope{Collection: "docs", Locale: "de"}))
	assert.Equal(t, 0, tally.Stale(Scope{Collection: "none", Locale: "xx"}))
	cov, _ := tally.Coverage(Scope{Collection: "docs", Locale: "fr"})
	assert.Equal(t, 1, cov.Counts["draft"], "a stale unit is counted at draft too")
}

func TestCoverageTally_StaleDecisionsByFile(t *testing.T) {
	fr, nb := Scope{Collection: "docs", Locale: "fr"}, Scope{Collection: "docs", Locale: "nb"}
	tally := NewCoverageTally()
	for _, d := range []struct {
		scope    Scope
		file     string
		approved bool
	}{{fr, "a.docx", true}, {fr, "a.docx", false}, {fr, "a.docx", true}, {nb, "a.docx", false}, {fr, "b.docx", true}} {
		tally.AddStale(d.scope, false)
		tally.NoteStaleDecision(d.scope, d.file, d.approved)
	}
	tally.AddStale(nb, false)

	rows := tally.Rollup(gate.RuleSet{})
	assert.Equal(t, []StaleDecisions{{File: "a.docx", Approved: 2, Rejected: 1}, {File: "b.docx", Approved: 1}}, rows[0].StaleDecisions)
	assert.Equal(t, 4, rows[0].Stale)
	assert.Equal(t, []StaleDecisions{{File: "a.docx", Rejected: 1}}, rows[1].StaleDecisions)
	assert.Equal(t, 2, rows[1].Stale, "one of them has no decision")
}

// TestCoverageTally_ARedraftedUnitIsTranslatedAndWithheld: a unit with a new
// translation of the current source is translated, and the decision it waits for
// withholds the scope whatever the gate requires.
func TestCoverageTally_ARedraftedUnitIsTranslatedAndWithheld(t *testing.T) {
	tally := NewCoverageTally()
	nl := Scope{Locale: "nl"}
	tally.Add(nl, "established")
	tally.AddRedrafted(nl)

	rows := tally.Rollup(gate.RuleSet{Rules: []gate.Rule{{Gate: gate.Gate{"translated": {Pct: 100}}}}})
	require.Len(t, rows, 1)
	row := rows[0]
	assert.Equal(t, 100, row.Pct["translated"])
	assert.Equal(t, 50, row.Pct["established"])
	assert.Empty(t, row.Pending, "every threshold is met")
	assert.Equal(t, []int{1, 0, 1, 1}, []int{row.Stale, row.StaleAwaitingDraft, row.StaleAwaitingReview, row.StaleRedrafted})
	assert.False(t, row.Shippable)
	assert.Equal(t, ShipStateWithheld, row.ShipState)
}

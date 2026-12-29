package store_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// A decision counts the translations a run checked for it, the failing ones that
// were drafted again and the failing ones that wait for the reader. Each number
// lists its texts. A translation that fails for a later decision belongs to that
// one, so nothing is counted for two.
func TestWhatDecisionsLedTo(t *testing.T) {
	s, project := documentsFixture(t)
	rs, ctx := bstore.NewConvergenceRunStore(s.SQLDB()), t.Context()
	rows, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: project, Stream: "main"})
	require.NoError(t, err)
	id := map[string]string{}
	for _, r := range rows {
		id[r.ItemName+" "+r.SourceID] = r.Block.ID
	}
	require.NoError(t, s.SetBlockOrder(ctx, project, "main", "docs/guide/start.md", []string{"xx1", "wx2", "wa3", "ra4", "aa5", "code"}))
	const start, app = "docs/guide/start.md ", "docs/i18n/App.kbf.json "
	ref := func(block, locale string) bstore.TranslationRef {
		t.Helper()
		require.Contains(t, id, block)
		return bstore.TranslationRef{BlockID: id[block], Locale: locale}
	}
	waits, open, approved := ref(start+"wa3", "fr"), ref(app+"ww1", "nb"), ref(start+"aa5", "fr")
	scope := []bstore.LedToScope{{ProjectID: project, Stream: "main", Reviews: []string{"fr", "nb"}}}
	led := func(scope []bstore.LedToScope) map[string]bstore.LedTo {
		t.Helper()
		got, err := rs.WhatDecisionsLedTo(ctx, scope, []string{"first", "second", "none"})
		require.NoError(t, err)
		return got
	}
	texts := func(decision, show string, limit, offset int) ([]bstore.TranslationRef, int) {
		t.Helper()
		got, total, err := rs.TextsOfDecision(ctx, scope, decision, show, limit, offset)
		require.NoError(t, err)
		var refs []bstore.TranslationRef
		for _, x := range got {
			assert.Equal(t, project, x.ProjectID)
			refs = append(refs, x.TranslationRef)
		}
		return refs, total
	}

	// Two halves of one decision ask for one check, about the terms of both.
	at := time.Now()
	require.NoError(t, rs.AskForDecisions(ctx, project, "main", []bstore.Decision{{ID: "first", At: at, Concepts: []string{"a"}}}))
	require.NoError(t, rs.AskForDecisions(ctx, project, "main", []bstore.Decision{{ID: "first", At: at, Concepts: []string{"a", "b"}}}))
	require.NoError(t, rs.MarkWork(ctx, project, "main", []bstore.WorkMark{{Item: "x", Kind: bstore.WorkCheck, Decisions: "first"}}))
	require.NoError(t, rs.MarkWork(ctx, project, "main", []bstore.WorkMark{{Item: "x", Kind: bstore.WorkCheck, Decisions: "second"}}))
	marks, _, err := rs.ReadWork(ctx, project, "main", 10)
	require.NoError(t, err)
	require.Len(t, marks, 1)
	assert.Equal(t, "first,second", marks[0].Decisions)
	ask, err := rs.DecisionsToCheck(ctx, project, "main", []string{"first", "second"})
	require.NoError(t, err)
	require.Len(t, ask, 1, "the second asked for nothing here")
	assert.ElementsMatch(t, []string{"a", "b"}, ask[0].Concepts)
	toCheck := func(stream string) []string {
		t.Helper()
		got, err := rs.ConceptsToCheck(ctx, project, stream)
		require.NoError(t, err)
		return got
	}
	assert.ElementsMatch(t, []string{"a", "b"}, toCheck("main"))
	assert.Empty(t, toCheck("other"))
	assert.Empty(t, led(scope), "nothing is said before the check is done")

	require.NoError(t, rs.RecordFailedFor(ctx, project, "main", "first", []bstore.TranslationRef{waits, open, waits}))
	require.NoError(t, rs.RecordDraftedAgain(ctx, project, "main", "fr", []string{waits.BlockID, approved.BlockID}))
	require.NoError(t, rs.FinishDecisions(ctx, project, "main", []bstore.DecisionRun{{Decision: "first", Checked: 3, Texts: []bstore.TranslationRef{open, approved, waits}}}))
	assert.Equal(t, map[string]bstore.LedTo{"first": {Checked: 3, Drafted: 1, Waiting: 2}}, led(scope))
	marks, _, err = rs.ReadWork(ctx, project, "main", 10)
	require.NoError(t, err)
	assert.Empty(t, marks[0].Decisions, "a mark left behind asks for it no more")
	assert.Empty(t, toCheck("main"), "and its terms are checked for")

	refs, total := texts("first", bstore.LedToChecked, 2, 1)
	assert.Equal(t, 3, total)
	assert.Equal(t, []bstore.TranslationRef{approved, open}, refs, "in document order")
	refs, total = texts("first", bstore.LedToDrafted, 10, 0)
	assert.Equal(t, 1, total)
	assert.Equal(t, []bstore.TranslationRef{waits}, refs)
	refs, total = texts("first", bstore.LedToWaiting, 1, 1)
	assert.Equal(t, 2, total)
	assert.Equal(t, []bstore.TranslationRef{open}, refs)

	// What waits is what this reader reviews.
	french := []bstore.LedToScope{{ProjectID: project, Stream: "main", Reviews: []string{"fr"}}}
	assert.Equal(t, 1, led(french)["first"].Waiting)
	assert.Zero(t, led([]bstore.LedToScope{{ProjectID: project, Stream: "main"}})["first"].Waiting)
	assert.Empty(t, led([]bstore.LedToScope{{ProjectID: "other", Stream: "main"}}))
	assert.Empty(t, led(nil))

	// The same text fails again, for a later decision.
	require.NoError(t, rs.AskForDecisions(ctx, project, "main", []bstore.Decision{{ID: "second", At: at.Add(time.Minute), Everything: true}}))
	require.NoError(t, rs.RecordFailedFor(ctx, project, "main", "second", []bstore.TranslationRef{waits}))
	require.NoError(t, rs.FinishDecisions(ctx, project, "main", []bstore.DecisionRun{{Decision: "second", Checked: 1, Texts: []bstore.TranslationRef{waits}}}))
	assert.Equal(t, map[string]bstore.LedTo{"first": {Checked: 3, Waiting: 1}, "second": {Checked: 1, Waiting: 1}}, led(scope))

	// A decision whose check runs once more keeps the larger count.
	require.NoError(t, rs.AskForDecisions(ctx, project, "main", []bstore.Decision{{ID: "first", At: at, Concepts: []string{"a"}}}))
	require.NoError(t, rs.FinishDecisions(ctx, project, "main", []bstore.DecisionRun{{Decision: "first"}}))
	assert.Equal(t, 3, led(scope)["first"].Checked)
	_, total = texts("first", bstore.LedToChecked, 10, 0)
	assert.Equal(t, 3, total)
}

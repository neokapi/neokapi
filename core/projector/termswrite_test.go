package projector_test

import (
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
)

// recordTermsWrite records a terms.write another writer made in the workspace
// log and lets the projector apply it.
func recordTermsWrite(t *testing.T, p *projector.Projector, ws *workspace.Workspace, change projector.TermsChange) {
	t.Helper()
	op, err := projector.TermsWrite(key, time.Now(), projector.Origin{By: "server"}, change)
	require.NoError(t, err)
	_, err = ws.Record(t.Context(), op)
	require.NoError(t, err)
	require.NoError(t, p.CatchUp(t.Context()))
}

// A terms write recorded outside the checkout lands in its store, removes what
// it names, and survives a rebuild.
func TestTermsWriteAppliesAndSurvivesRebuild(t *testing.T) {
	p, ws, _ := open(t)
	ctx := t.Context()

	berth := concept("c-berth", "berth", model.TermPreferred)
	quay := concept("c-quay", "quay", model.TermPreferred)
	recordTermsWrite(t, p, ws, projector.TermsChange{PutConcepts: []termtypes.Concept{berth, quay}})
	recordTermsWrite(t, p, ws, projector.TermsChange{PutRelations: []termtypes.ConceptRelation{{
		ID: "r-1", SourceID: "c-berth", TargetID: "c-quay", RelationType: graph.LabelRelated,
	}}})
	rels, err := p.Terms().ListRelations(ctx, nil)
	require.NoError(t, err)
	require.Len(t, rels, 1, "the relation was applied")
	recordTermsWrite(t, p, ws, projector.TermsChange{
		PutConcepts:     []termtypes.Concept{concept("c-berth", "mooring", model.TermPreferred)},
		DeleteRelations: []string{"r-1"},
		DeleteConcepts:  []string{"c-quay", "never-held"},
	})

	check := func() {
		t.Helper()
		all, err := p.Terms().Concepts(ctx)
		require.NoError(t, err)
		require.Len(t, all, 1)
		assert.Equal(t, "mooring", all[0].Terms[0].Text)
		rels, err := p.Terms().ListRelations(ctx, nil)
		require.NoError(t, err)
		assert.Empty(t, rels)
	}
	check()
	_, err = p.Rebuild(ctx)
	require.NoError(t, err)
	check()

	folded, err := projector.ConceptsAsOf(ctx, ws, key, time.Time{})
	require.NoError(t, err)
	require.Len(t, folded, 1)
	assert.Equal(t, "mooring", folded[0].Terms[0].Text)
}

// The operation a writer outside the checkout records carries the steps a
// checkout's own write of the same concept records, so the log reads the same
// whoever wrote it.
func TestTermsWriteCarriesWhatACheckoutRecords(t *testing.T) {
	p, ws, _ := open(t)
	ctx := t.Context()
	held := map[string]termtypes.Concept{}
	same := func(change projector.TermsChange) {
		t.Helper()
		ops, err := ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: projector.KindTerms})
		require.NoError(t, err)
		last := ops[len(ops)-1]
		change, err = change.Over(held)
		require.NoError(t, err)
		op, err := projector.TermsWrite(key, last.At, projector.Origin{}, change)
		require.NoError(t, err)
		// The checkout's log records who appended it beside what it writes.
		op, err = projector.Attribute(op, testPerson)
		require.NoError(t, err)
		assert.JSONEq(t, string(last.Payload), string(op.Payload))
		held = map[string]termtypes.Concept{}
		all, err := p.Terms().Concepts(ctx)
		require.NoError(t, err)
		for _, c := range all {
			held[c.ID] = c
		}
	}

	c := terms.NormalizedConcept(concept("c-berth", "berth", model.TermPreferred))
	require.NoError(t, p.Terms().AddConcept(ctx, c))
	same(projector.TermsChange{PutConcepts: []termtypes.Concept{c}})

	c = held["c-berth"]
	c.Definition = "A place for a ship."
	require.NoError(t, p.Terms().AddConcept(ctx, c))
	same(projector.TermsChange{PutConcepts: []termtypes.Concept{c}})

	require.NoError(t, p.Terms().DeleteConcept(ctx, "c-berth"))
	same(projector.TermsChange{DeleteConcepts: []string{"c-berth"}})
}

// A put that changes nothing in the project's log is no write there.
func TestTermsChange_OverLeavesOutWhatTheLogHolds(t *testing.T) {
	berth := concept("c-berth", "berth", model.TermPreferred)
	change := projector.TermsChange{PutConcepts: []termtypes.Concept{berth}}
	over, err := change.Over(map[string]termtypes.Concept{"c-berth": berth})
	require.NoError(t, err)
	assert.True(t, over.Empty())
	over, err = change.Over(nil)
	require.NoError(t, err)
	assert.False(t, over.Empty())
}

// A change names a term by its word. A concept that lists one word twice in a
// language is put whole, so the log holds the concept as it was put.
func TestTermsWrite_AConceptThatListsAWordTwice(t *testing.T) {
	_, ws, _ := open(t)
	held := concept("c-berth", "berth", model.TermPreferred)
	held.Terms = append(held.Terms, termtypes.Term{Text: "quay", Locale: "nb", Status: model.TermPreferred})
	put := held
	put.Terms = []termtypes.Term{held.Terms[0],
		{Text: "berth", Locale: held.Terms[0].Locale, Status: model.TermProposed}}
	over, err := projector.TermsChange{PutConcepts: []termtypes.Concept{put}}.Over(map[string]termtypes.Concept{put.ID: held})
	require.NoError(t, err)
	for _, change := range []projector.TermsChange{{PutConcepts: []termtypes.Concept{held}}, over} {
		op, err := projector.TermsWrite(key, time.Now(), projector.Origin{By: "test"}, change)
		require.NoError(t, err)
		require.NoError(t, projector.CheckWrite(t.Context(), ws, op))
		_, err = ws.Record(t.Context(), op)
		require.NoError(t, err)
	}
	fold, err := projector.FoldTerms(t.Context(), ws, key, time.Time{}, nil)
	require.NoError(t, err)
	require.Len(t, fold.Concepts, 1)
	assert.Len(t, fold.Concepts[0].Terms, 2)
}

func TestTermsWriteRefusesAnEmptyChangeAndAConceptWithoutID(t *testing.T) {
	_, err := projector.TermsWrite(key, time.Now(), projector.Origin{}, projector.TermsChange{})
	require.Error(t, err)
	_, err = projector.TermsWrite(key, time.Now(), projector.Origin{}, projector.TermsChange{
		PutConcepts: []termtypes.Concept{{Domain: "x"}},
	})
	require.Error(t, err)
}

// The concept a terms write leaves is what a fold makes of it: the concept it puts
// where none is in force, and its changes in the one that is.
func TestPutConceptOf(t *testing.T) {
	quay := concept("c-quay", "quay", model.TermPreferred)
	defined := quay
	defined.Definition = "where ships berth"
	write := func(change projector.TermsChange) workspace.Op {
		t.Helper()
		op, err := projector.TermsWrite(key, time.Now(), projector.Origin{By: "server"}, change)
		require.NoError(t, err)
		return op
	}
	change, err := projector.TermsChange{Stream: "summer", PutConcepts: []termtypes.Concept{defined}}.Over(map[string]termtypes.Concept{"c-quay": quay})
	require.NoError(t, err)
	op := write(change)

	left, stream, ok, err := projector.PutConceptOf(op, func(string) *termtypes.Concept { return nil })
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "summer", stream)
	assert.True(t, terms.SameConcept(defined, left))

	since := quay
	since.Domain = "harbour"
	left, _, ok, err = projector.PutConceptOf(op, func(id string) *termtypes.Concept {
		assert.Equal(t, "c-quay", id)
		return &since
	})
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "harbour", left.Domain, "what somebody else changed since stays")
	assert.Equal(t, "where ships berth", left.Definition)

	for name, change := range map[string]projector.TermsChange{
		"two concepts": {PutConcepts: []termtypes.Concept{quay, concept("c-pier", "pier", model.TermPreferred)}},
		"a removal":    {PutConcepts: []termtypes.Concept{quay}, DeleteConcepts: []string{"c-pier"}},
		"a relation":   {PutRelations: []termtypes.ConceptRelation{{ID: "r-1", SourceID: "c-quay", TargetID: "c-pier", RelationType: graph.LabelRelated}}},
	} {
		_, _, ok, err := projector.PutConceptOf(write(change), func(string) *termtypes.Concept { return nil })
		require.NoError(t, err, name)
		assert.False(t, ok, name)
	}
	_, _, ok, err = projector.PutConceptOf(workspace.Op{Kind: projector.KindTerms, Payload: []byte("{")}, nil)
	require.Error(t, err)
	assert.False(t, ok)
}

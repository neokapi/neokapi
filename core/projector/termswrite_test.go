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

// The operation a writer outside the checkout records for a put carries the
// steps a checkout's own write of the same concept records, so the log reads
// the same whoever wrote it.
func TestTermsWriteCarriesWhatACheckoutRecords(t *testing.T) {
	p, ws, _ := open(t)
	ctx := t.Context()
	c := concept("c-berth", "berth", model.TermPreferred)
	require.NoError(t, p.Terms().AddConcept(ctx, c))

	ops, err := ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: projector.KindTerms})
	require.NoError(t, err)
	require.Len(t, ops, 1)

	op, err := projector.TermsWrite(key, ops[0].At, projector.Origin{}, projector.TermsChange{
		PutConcepts: []termtypes.Concept{terms.NormalizedConcept(c)},
	})
	require.NoError(t, err)
	// The checkout's log records who appended it beside what it writes.
	op, err = projector.Attribute(op, testPerson)
	require.NoError(t, err)
	assert.JSONEq(t, string(ops[0].Payload), string(op.Payload))
}

func TestTermsWriteRefusesAnEmptyChangeAndAConceptWithoutID(t *testing.T) {
	_, err := projector.TermsWrite(key, time.Now(), projector.Origin{}, projector.TermsChange{})
	require.Error(t, err)
	_, err = projector.TermsWrite(key, time.Now(), projector.Origin{}, projector.TermsChange{
		PutConcepts: []termtypes.Concept{{Domain: "x"}},
	})
	require.Error(t, err)
}

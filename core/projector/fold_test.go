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
)

// recorder records an operation in the workspace log and returns it as held.
func recorder(t *testing.T, ws *workspace.Workspace) func(workspace.Op, error) workspace.Op {
	return func(op workspace.Op, err error) workspace.Op {
		t.Helper()
		require.NoError(t, err)
		held, err := ws.Record(t.Context(), op)
		require.NoError(t, err)
		return held[0]
	}
}

// A gate refuses a write: it changes nothing and stands as a suggestion until
// a write that takes effect keeps or drops it. Widening and relations fold
// beside the concepts.
func TestFoldTermsThroughAGate(t *testing.T) {
	_, ws, _ := open(t)
	ctx := t.Context()
	at := time.Now()
	record := recorder(t, ws)
	put := func(c termtypes.Concept) (workspace.Op, error) {
		return projector.TermsWrite(key, at, projector.Origin{}, projector.TermsChange{PutConcepts: []termtypes.Concept{c}})
	}

	berth := record(put(concept("c-berth", "berth", model.TermApproved)))
	quay := record(put(concept("c-quay", "quay", model.TermApproved)))
	banned := record(put(concept("c-berth", "berth", model.TermForbidden)))
	rel := record(projector.TermsWrite(key, at, projector.Origin{}, projector.TermsChange{PutRelations: []termtypes.ConceptRelation{{
		ID: "r-1", SourceID: "c-berth", TargetID: "c-quay", RelationType: graph.LabelRelated,
	}}}))
	widen := record(projector.WidenConcept(key, at, projector.Origin{}, "c-quay"))

	refused := map[string]bool{banned.ID: true}
	admit := func(op workspace.Op) bool { return !refused[op.ID] }

	fold, err := projector.FoldTerms(ctx, ws, key, time.Time{}, admit)
	require.NoError(t, err)
	require.Len(t, fold.Concepts, 2)
	assert.Equal(t, model.TermApproved, fold.Concepts[0].Terms[0].Status, "the refused write changed nothing")
	assert.Equal(t, berth.ID, fold.Revisions["c-berth"])
	assert.Equal(t, quay.ID, fold.Revisions["c-quay"])
	require.Len(t, fold.Suggestions, 1)
	assert.Equal(t, banned.ID, fold.Suggestions[0].ID)
	require.Len(t, fold.Relations, 1)
	assert.Equal(t, "r-1", fold.Relations[0].ID)
	assert.NotEmpty(t, rel.ID)
	assert.Equal(t, map[string]bool{"c-quay": true}, fold.Widened)
	assert.NotEmpty(t, widen.ID)

	// A person keeps it: the write takes effect under them.
	kept := record(projector.KeepSuggestion(ctx, ws, banned, at))
	fold, err = projector.FoldTerms(ctx, ws, key, time.Time{}, admit)
	require.NoError(t, err)
	assert.Empty(t, fold.Suggestions)
	assert.Equal(t, model.TermForbidden, fold.Concepts[0].Terms[0].Status)
	assert.Equal(t, kept.ID, fold.Revisions["c-berth"])

	// A refused widening is a suggestion too, and a drop sets it aside.
	narrow := record(projector.NarrowConcept(key, at, projector.Origin{}, "c-quay"))
	refused[narrow.ID] = true
	fold, err = projector.FoldTerms(ctx, ws, key, time.Time{}, admit)
	require.NoError(t, err)
	assert.True(t, fold.Widened["c-quay"], "the refused narrowing changed nothing")
	require.Len(t, fold.Suggestions, 1)
	// A write of another kind that names it is no answer to it.
	ofTerms := narrow
	ofTerms.Kind = projector.KindTerms
	record(projector.DropSuggestion(ofTerms, at))
	fold, err = projector.FoldTerms(ctx, ws, key, time.Time{}, admit)
	require.NoError(t, err)
	require.Len(t, fold.Suggestions, 1)
	record(projector.DropSuggestion(narrow, at))
	fold, err = projector.FoldTerms(ctx, ws, key, time.Time{}, admit)
	require.NoError(t, err)
	assert.Empty(t, fold.Suggestions)
	assert.True(t, fold.Widened["c-quay"])

	// Without a gate the fold is ConceptsAsOf's.
	all, err := projector.FoldTerms(ctx, ws, key, time.Time{}, nil)
	require.NoError(t, err)
	asOf, err := projector.ConceptsAsOf(ctx, ws, key, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, asOf, all.Concepts)
}

func TestFoldTermsDistinguishesRemovalFromMissingEndpoint(t *testing.T) {
	_, ws, _ := open(t)
	record := recorder(t, ws)
	at := time.Now()
	write := func(change projector.TermsChange) workspace.Op {
		t.Helper()
		return record(projector.TermsWrite(key, at, projector.Origin{}, change))
	}
	put := projector.TermsChange{
		PutConcepts:  []termtypes.Concept{concept("a", "berth", model.TermApproved), concept("b", "quay", model.TermApproved)},
		PutRelations: []termtypes.ConceptRelation{{ID: "r", SourceID: "a", TargetID: "b", RelationType: graph.LabelRelated}},
	}
	write(put)
	write(projector.TermsChange{DeleteConcepts: []string{"a"}})
	del := write(projector.TermsChange{DeleteRelations: []string{"r"}})
	fold, err := projector.FoldTerms(t.Context(), ws, key, time.Time{}, func(op workspace.Op) bool { return op.ID != del.ID })
	require.NoError(t, err)
	assert.True(t, fold.RemovedConcepts["a"])
	assert.Empty(t, fold.Relations)
	assert.Empty(t, fold.RemovedRelations)
	fold, err = projector.FoldTerms(t.Context(), ws, key, time.Time{}, nil)
	require.NoError(t, err)
	assert.True(t, fold.RemovedRelations["r"])
	write(put)
	fold, err = projector.FoldTerms(t.Context(), ws, key, time.Time{}, nil)
	require.NoError(t, err)
	assert.Empty(t, fold.RemovedConcepts)
	assert.Empty(t, fold.RemovedRelations)
}

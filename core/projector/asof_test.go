package projector_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// ConceptsAsOf folds the terms writes up to an instant, and at the last write
// it is the store the projector wrote.
func TestConceptsAsOfFoldsTheTermsWritesUpToAnInstant(t *testing.T) {
	p, ws, db := open(t)
	ctx := t.Context()
	tb := p.Terms()

	require.NoError(t, tb.AddConcept(ctx, concept("c-berth", "berth", model.TermPreferred)))
	require.NoError(t, tb.AddConcept(ctx, concept("c-quay", "quay", model.TermPreferred)))
	require.NoError(t, tb.AddConcept(ctx, concept("c-berth", "mooring", model.TermPreferred)))
	require.NoError(t, tb.DeleteConcept(ctx, "c-quay"))

	ops, err := ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: projector.KindTerms})
	require.NoError(t, err)
	require.Len(t, ops, 4, "one operation per write")
	workspace.SortOps(ops)

	texts := func(i int) map[string]string {
		t.Helper()
		got, err := projector.ConceptsAsOf(ctx, ws, key, ops[i].At)
		require.NoError(t, err)
		out := map[string]string{}
		for _, c := range got {
			out[c.ID] = c.Terms[0].Text
		}
		return out
	}
	// Writes inside one clock tick share an instant, so each instant is read
	// as of the last write accepted at it.
	last := func(i int) int {
		for i+1 < len(ops) && ops[i+1].At.Equal(ops[i].At) {
			i++
		}
		return i
	}
	want := []map[string]string{
		{"c-berth": "berth"},
		{"c-berth": "berth", "c-quay": "quay"},
		{"c-berth": "mooring", "c-quay": "quay"},
		{"c-berth": "mooring"},
	}
	for i := range ops {
		assert.Equal(t, want[last(i)], texts(i), "as of write %d", i)
	}

	before, err := projector.ConceptsAsOf(ctx, ws, key, ops[0].At.Add(-1))
	require.NoError(t, err)
	assert.Empty(t, before, "nothing was written before the first write")

	now, err := db.Terms().Concepts(ctx)
	require.NoError(t, err)
	folded, err := projector.ConceptsAsOf(ctx, ws, key, ops[3].At)
	require.NoError(t, err)
	require.Len(t, folded, len(now))
	for i := range now {
		assert.Equal(t, now[i].ID, folded[i].ID)
		assert.Equal(t, now[i].Terms[0].Text, folded[i].Terms[0].Text)
	}
}

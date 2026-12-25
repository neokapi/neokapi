package knowledge

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/terms/termstest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
)

// A status change is reviewed for the transition it names. A draft promotion
// from proposed to approved cannot lift a ban that took effect in the meantime.
func TestMergeChecksTermStatus(t *testing.T) {
	ctx := t.Context()
	const ws = "ws"
	seed := func(t *testing.T, status model.TermStatus) (sqlterms.Store, Store, ChangeSet) {
		t.Helper()
		tb := termstest.Memory()
		_, err := tb.CreateConcept(ctx, concept("c1", term("widget", "en", status)), "")
		require.NoError(t, err)
		store := newMemStore()
		cs := ChangeSet{ID: "cs1", WorkspaceID: ws, Name: "Review widget", CreatedBy: "alice"}
		require.NoError(t, store.CreateChangeSet(ctx, &cs))
		return tb, store, cs
	}
	change := TermStatusPayload{ConceptID: "c1", Locale: "en", Text: "widget", From: model.TermProposed, To: model.TermApproved}
	checkBan := func(t *testing.T, tb sqlterms.Store, store Store, cs ChangeSet) {
		t.Helper()
		res, err := NewEngine(nil, tb, store).MergeChangeSet(ctx, ws, store, cs)
		require.ErrorIs(t, err, ErrMergeConflict)
		require.Len(t, res.Conflicts, 1)
		assert.Equal(t, "c1", res.Conflicts[0].ConceptID)
		assert.Contains(t, res.Conflicts[0].Reason, "forbidden")
		assert.Empty(t, res.AppliedOps)
		c, ok, err := tb.GetConcept(ctx, "c1")
		require.NoError(t, err)
		require.True(t, ok)
		require.Len(t, c.Terms, 1)
		assert.Equal(t, model.TermForbidden, c.Terms[0].Status)
	}
	t.Run("before any writes", func(t *testing.T) {
		tb, store, cs := seed(t, model.TermForbidden)
		appendOp(t, store, ws, cs.ID, 0, OpTermAdd, TermAddPayload{ConceptID: "c1", Term: term("Dings", "de", model.TermProposed)})
		appendOp(t, store, ws, cs.ID, 0, OpTermStatus, change)
		checkBan(t, tb, store, cs)
	})
	ban := func(t *testing.T, tb sqlterms.Store) sqlterms.Store {
		t.Helper()
		return termstest.Interleaved(tb, func(ctx context.Context, st sqlterms.Store, id string) {
			c, rev, ok, err := st.GetConceptAt(ctx, id)
			require.NoError(t, err)
			require.True(t, ok)
			c.Terms[0].Status = model.TermForbidden
			_, err = st.UpdateConcept(ctx, c, "", rev)
			require.NoError(t, err)
		})
	}
	t.Run("on a concurrent retry", func(t *testing.T) {
		tb, store, cs := seed(t, model.TermProposed)
		appendOp(t, store, ws, cs.ID, 0, OpTermStatus, change)
		checkBan(t, ban(t, tb), store, cs)
	})
	for _, op := range []OpType{OpTermUpdate, OpTermRemove} {
		t.Run(string(op)+" rechecks on a concurrent retry", func(t *testing.T) {
			tb, store, cs := seed(t, model.TermProposed)
			if op == OpTermUpdate {
				appendOp(t, store, ws, cs.ID, 0, op, TermUpdatePayload{ConceptID: "c1", Locale: "en", Text: "widget", Term: term("widget", "en", model.TermProposed)})
			} else {
				appendOp(t, store, ws, cs.ID, 0, op, TermRemovePayload{ConceptID: "c1", Locale: "en", Text: "widget", From: model.TermProposed})
			}
			cs = approvedByAnother(t, store, cs)
			checkBan(t, ban(t, tb), store, cs)
		})
	}
	t.Run("a late conflict reports earlier writes", func(t *testing.T) {
		tb, store, cs := seed(t, model.TermProposed)
		appendOp(t, store, ws, cs.ID, 0, OpConceptCreate, ConceptCreatePayload{Concept: concept("c2", term("hello", "en", model.TermApproved))})
		appendOp(t, store, ws, cs.ID, 0, OpTermStatus, change)
		res, err := NewEngine(nil, ban(t, tb), store).MergeChangeSet(ctx, ws, store, cs)
		require.ErrorContains(t, err, "forbidden")
		require.NotErrorIs(t, err, ErrMergeConflict)
		assert.Equal(t, []int64{0}, res.AppliedOps)
		_, found, err := tb.GetConcept(ctx, "c2")
		require.NoError(t, err)
		assert.True(t, found)
	})
	t.Run("after an earlier transition in this draft", func(t *testing.T) {
		tb, store, cs := seed(t, model.TermProposed)
		appendOp(t, store, ws, cs.ID, 0, OpTermStatus, change)
		next := change
		next.From, next.To = model.TermApproved, model.TermAdmitted
		appendOp(t, store, ws, cs.ID, 0, OpTermStatus, next)
		_, err := NewEngine(nil, tb, store).MergeChangeSet(ctx, ws, store, cs)
		require.NoError(t, err)
		c, ok, err := tb.GetConcept(ctx, "c1")
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, model.TermAdmitted, c.Terms[0].Status)
	})
}

func TestTermUpdatePreservesStatusAndGovernedIdentity(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		from, to        model.TermStatus
		text, wantError string
	}{
		{model.TermApproved, model.TermPreferred, "widget", "term.status"},
		{model.TermApproved, model.TermForbidden, "widget", "term.status"},
		{model.TermProposed, model.TermApproved, "widget", "term.status"},
		{model.TermForbidden, model.TermApproved, "widget", "term.status"},
		{model.TermForbidden, "", "widget", "term.status"},
		{model.TermForbidden, model.TermForbidden, "different", "term.remove"},
		{model.TermPreferred, model.TermPreferred, "different", "term.remove"},
		{model.TermForbidden, model.TermForbidden, "widget", ""},
		{model.TermApproved, model.TermApproved, "different", ""},
	} {
		t.Run(string(tc.from)+" to "+string(tc.to)+" "+tc.text, func(t *testing.T) {
			tb := terms.NewInMemoryStore()
			require.NoError(t, tb.AddConcept(ctx, concept("c1", term("widget", "en", tc.from))))
			update := term(tc.text, "en", tc.to)
			update.Note = "edited"
			op := mustOp(t, 1, OpTermUpdate, TermUpdatePayload{ConceptID: "c1", Locale: "en", Text: "widget", Term: update})
			after, err := ApplyOpsToTerms(ctx, tb, []ChangeSetOp{op})
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			c, ok, err := after.GetConcept(ctx, "c1")
			require.NoError(t, err)
			require.True(t, ok)
			require.Len(t, c.Terms, 1)
			assert.Equal(t, update, c.Terms[0])
		})
	}
}

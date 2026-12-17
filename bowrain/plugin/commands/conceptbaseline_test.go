package commands

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// planAfter plans a push, takes outcome as the server's answer, and plans the
// next push against the baseline that answer leaves.
func planAfter(t *testing.T, tb terms.Store, baseline *bproject.ConceptBaseline, outcome *venue.PushTermsOutcome) (first, second *apiclient.TermsEdits) {
	t.Helper()
	plan := func(b *bproject.ConceptBaseline) *apiclient.TermsEdits {
		edits, err := PlanConcepts(context.Background(), nil, tb, b, "")
		require.NoError(t, err)
		return edits
	}
	first = plan(baseline)
	return first, plan(baselineAfterPush(baseline, first, outcome))
}

func addTerms(t *testing.T, tb terms.Store) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{ID: "c-new", Domain: "ui", Definition: "New.",
		Terms: []termtypes.Term{{Text: "Widget", Locale: "en", Status: model.TermApproved, Forms: []string{"Widgets"}}}}))
	require.NoError(t, tb.AddRelation(ctx, termtypes.ConceptRelation{ID: "r-new", SourceID: "c-new", TargetID: "c-cta", RelationType: graph.LabelRelated}))
	editConcept(t, tb, "c-cta", func(c *termtypes.Concept) { c.Definition = "Primary call to action." })
	require.NoError(t, tb.DeleteRelation(ctx, "r-1"))
}

// A push the server applied leaves nothing for the next one to send.
func TestBaselineAfterPush_WhatTheServerAppliedIsNotSentAgain(t *testing.T) {
	srv, _ := conceptSyncServer(t)
	tb, baseline := pullInto(t, srv)
	addTerms(t, tb)
	first, second := planAfter(t, tb, baseline, &venue.PushTermsOutcome{KeepsIDs: true})
	require.Len(t, first.Creates, 1)
	assert.Equal(t, "c-new", first.Creates[0].ID, "the create names the project's id")
	require.Len(t, first.RelationAdds, 1)
	assert.Equal(t, "r-new", first.RelationAdds[0].Relation.ID)
	assert.Len(t, first.Updates, 1)
	assert.Len(t, first.RelationRemoves, 1)
	assert.Nil(t, second)
	assert.NotContains(t, baseline.Concepts, "c-new", "the pulled baseline is not changed in place")
}

// A suggestion is not applied, and neither is anything a server that does not
// report what it holds took.
func TestBaselineAfterPush_WhatIsNotConfirmedIsSentAgain(t *testing.T) {
	srv, _ := conceptSyncServer(t)
	tb, baseline := pullInto(t, srv)
	addTerms(t, tb)
	first, second := planAfter(t, tb, baseline, &venue.PushTermsOutcome{ConceptsApplied: 2, RelationsApplied: 2})
	assert.Equal(t, first, second, "a server that reports no ids confirms nothing")

	_, second = planAfter(t, tb, baseline, &venue.PushTermsOutcome{KeepsIDs: true, Suggested: []string{"c-new", "c-cta", "r-new", "r-1"}})
	assert.Equal(t, first, second, "every edit waits as a suggestion")
}

// A governed edit waits in a change-set. The next push proposes the same
// operations, which the server answers with the change-set in review, and the
// ordinary half of the same concept's edit is not sent twice.
func TestBaselineAfterPush_AGovernedEditStaysProposed(t *testing.T) {
	srv, _ := conceptSyncServer(t)
	tb, baseline := pullInto(t, srv)
	ctx := t.Context()
	editConcept(t, tb, "c-greeting", func(c *termtypes.Concept) {
		c.Definition = "How to greet."
		for i := range c.Terms {
			if c.Terms[i].Text == "Hi" {
				c.Terms[i].Status = model.TermForbidden
			}
		}
	})
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{ID: "c-banned",
		Terms: []termtypes.Term{{Text: "Click here", Locale: "en", Status: model.TermForbidden}}}))

	first, second := planAfter(t, tb, baseline, &venue.PushTermsOutcome{KeepsIDs: true, ConceptsProposed: 2, ChangesetID: "cs-1"})
	require.NotNil(t, first.Proposal)
	require.Len(t, first.Proposal.Ops, 2)
	require.Len(t, first.Updates, 1)
	require.NotNil(t, second)
	require.NotNil(t, second.Proposal)
	assert.Equal(t, first.Proposal.Ops, second.Proposal.Ops)
	assert.Empty(t, second.Updates)
	assert.Empty(t, second.Creates)
}

// A project that never pulled cannot have removed what it lacks. Its push adds
// and edits, and leaves the rest of the workspace as it is.
func TestPlanConcepts_WithNoBaselineRemovesNothing(t *testing.T) {
	srv, _ := conceptSyncServer(t)
	ctx := t.Context()
	client := apiclient.NewWorkspaceClient(srv.URL, "acme", "proj1", "tok")
	plan := func(t *testing.T, concepts ...termtypes.Concept) *apiclient.TermsEdits {
		t.Helper()
		tb := newProjectTerms(t)
		for _, c := range concepts {
			require.NoError(t, tb.AddConcept(ctx, c))
		}
		edits, err := PlanConcepts(ctx, client, tb, nil, "")
		require.NoError(t, err)
		return edits
	}
	term := func(text string, status model.TermStatus) termtypes.Term {
		return termtypes.Term{Text: text, Locale: "en", Status: status}
	}

	t.Run("with no terms of its own", func(t *testing.T) {
		assert.Nil(t, plan(t))
	})
	t.Run("with a new concept", func(t *testing.T) {
		edits := plan(t, termtypes.Concept{ID: "c-new", Terms: []termtypes.Term{term("Widget", model.TermApproved)}})
		require.NotNil(t, edits)
		require.Len(t, edits.Creates, 1)
		assert.Empty(t, edits.Updates)
		assert.Empty(t, edits.RelationRemoves)
		assert.Nil(t, edits.Proposal)
	})
	t.Run("with part of a concept the workspace holds", func(t *testing.T) {
		assert.Nil(t, plan(t, termtypes.Concept{ID: "c-greeting", Terms: []termtypes.Term{term("Hi", model.TermApproved)}}))
	})
	t.Run("with another term on one", func(t *testing.T) {
		edits := plan(t, termtypes.Concept{ID: "c-cta", Terms: []termtypes.Term{term("Begin", model.TermApproved)}})
		require.NotNil(t, edits)
		assert.Nil(t, edits.Proposal)
		assert.Empty(t, edits.RelationRemoves)
		up := updateFor(edits, "c-cta")
		require.NotNil(t, up)
		assert.Equal(t, "Call to action.", up.Concept.Definition)
		require.Len(t, up.Concept.Terms, 2)
		assert.Equal(t, "Begin", up.Concept.Terms[0].Text)
		assert.Equal(t, "Get started", up.Concept.Terms[1].Text)
		assert.True(t, up.Concept.Terms[1].CompetitorTerm)
		assert.NotNil(t, up.Concept.Terms[1].Validity)
	})
	t.Run("with a governed term", func(t *testing.T) {
		edits := plan(t, termtypes.Concept{ID: "c-cta", Terms: []termtypes.Term{term("Click here", model.TermForbidden)}})
		require.NotNil(t, edits)
		require.NotNil(t, edits.Proposal)
		require.Len(t, edits.Proposal.Ops, 1)
		assert.Equal(t, "term.add", edits.Proposal.Ops[0].Op)
	})
}

// What the project says itself stands over what the workspace holds.
func TestFillConcept(t *testing.T) {
	held := termtypes.Concept{Domain: "ui", Definition: "Held.", DoNotTranslate: true, Terms: []termtypes.Term{
		{Text: "Varsel", Locale: "nb", Status: model.TermForbidden, Note: "held", Gender: "neuter", Forms: []string{"varsler"}},
	}}
	local := termtypes.Concept{Definition: "Local.", Terms: []termtypes.Term{{Text: "varsel", Locale: "nb", Status: model.TermApproved, Note: "local"}}}
	got := fillConcept(local, held)
	assert.Equal(t, "ui", got.Domain)
	assert.Equal(t, "Local.", got.Definition)
	assert.True(t, got.DoNotTranslate)
	require.Len(t, got.Terms, 1)
	assert.Equal(t, termtypes.Term{Text: "varsel", Locale: "nb", Status: model.TermApproved, Note: "local", Gender: "neuter", Forms: []string{"varsler"}}, got.Terms[0])
	assert.Empty(t, local.Terms[0].Gender, "the project's own copy is not changed")
}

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

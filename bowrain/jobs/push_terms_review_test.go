package jobs

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termspush"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// termsPusher pushes terms writes as a checkout does, one segment a push,
// with ids that sort in the order they were written.
type termsPusher struct {
	e     *partsEnv
	actor string
	n     int
	at    time.Time
}

func (p *termsPusher) push(t *testing.T, change projector.TermsChange, edits *apiclient.TermsEdits) *venue.PushTermsOutcome {
	t.Helper()
	p.n++
	p.at = p.at.Add(time.Second)
	op, err := projector.TermsWrite("prj_parts", p.at, projector.Origin{By: "apply"}, change)
	require.NoError(t, err)
	op.ID = workspace.NewOpID(p.at, "")
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	job := p.actor + "-" + op.ID
	parts := map[string]any{
		"context_objects":    []apiclient.ContextObjectWire{{Name: workspace.SegmentName("w"+strings.ReplaceAll(p.actor, "-", ""), op.ID), Data: data}},
		"context_operations": 1,
		"context_fresh":      []string{op.ID},
		"actor_id":           p.actor,
		"principal": principal.Principal{
			Kind: principal.Person, UserID: p.actor, WorkspaceID: partsWorkspace, ProjectID: partsProject,
			Project: p.e.granted, Workspace: p.e.granted,
		},
	}
	if p.e.contextKey(t) == "" {
		parts["context_key"] = "prj_parts"
	}
	if edits != nil {
		maps.Copy(parts, map[string]any{"terms": edits, "terms_author": p.actor})
	}
	require.NoError(t, p.e.push(t, job, parts))
	raw, err := p.e.deps.JobStore.PushParts(t.Context(), "push-"+job)
	require.NoError(t, err)
	var report venue.PushParts
	require.NoError(t, json.Unmarshal([]byte(raw), &report))
	if report.Terms == nil {
		return &venue.PushTermsOutcome{}
	}
	return report.Terms
}

func pusher(e *partsEnv, actor string) *termsPusher {
	return &termsPusher{e: e, actor: actor, at: time.Now().Add(-time.Hour)}
}

func withStatus(id, text, definition string, status model.TermStatus) termtypes.Concept {
	return termtypes.Concept{ID: id, Definition: definition, Terms: []termtypes.Term{{Text: text, Locale: "en", Status: status}}}
}

func put(cs ...termtypes.Concept) projector.TermsChange {
	return projector.TermsChange{PutConcepts: cs}
}

// proposals is the person's change-sets with each one's ops.
func (e *partsEnv) proposals(t *testing.T, actor string, status knowledge.ChangeSetStatus) map[string][]knowledge.OpType {
	t.Helper()
	sets, err := e.ks.ListChangeSetsByOrigin(t.Context(), partsWorkspace, termspush.Origin(partsProject, actor))
	require.NoError(t, err)
	out := map[string][]knowledge.OpType{}
	for _, cs := range sets {
		if cs.Status != status {
			continue
		}
		ops, err := e.ks.ListOps(t.Context(), partsWorkspace, cs.ID)
		require.NoError(t, err)
		for _, op := range ops {
			out[cs.ID] = append(out[cs.ID], op.Op)
		}
	}
	return out
}

func (e *partsEnv) concept(t *testing.T, id string) (termtypes.Concept, bool) {
	t.Helper()
	c, ok, err := e.termsStore(t).GetConcept(t.Context(), id)
	require.NoError(t, err)
	return c, ok
}

// A pushed governed change waits in one change-set, and the ordinary part of
// the push applies. The person's next push from the same copy, with the
// proposed status still in it, applies its ordinary edit and leaves the
// change-set as it was. Another change joins it.
func TestPushReview_OneOpenChangeSetFollowsThePerson(t *testing.T) {
	e := newPartsEnv(t)
	ada := pusher(e, "user-1")
	ada.push(t, put(withStatus("c-berth", "berth", "", model.TermApproved)), &apiclient.TermsEdits{})

	got := ada.push(t, put(withStatus("c-berth", "berth", "Where a ship lies.", model.TermForbidden)), nil)
	require.Len(t, got.Waiting, 1)
	assert.Equal(t, venue.WaitingTerm{ConceptID: "c-berth", Term: "berth", Change: "term.status", ChangesetID: got.ChangesetID}, got.Waiting[0])
	held, _ := e.concept(t, "c-berth")
	assert.Equal(t, model.TermApproved, held.Terms[0].Status)
	assert.Equal(t, "Where a ship lies.", held.Definition)
	first := got.ChangesetID

	got = ada.push(t, put(withStatus("c-berth", "berth", "Where a ship is tied up.", model.TermForbidden)), nil)
	assert.Equal(t, first, got.ChangesetID)
	assert.True(t, got.ChangesetUnchanged)
	held, _ = e.concept(t, "c-berth")
	assert.Equal(t, "Where a ship is tied up.", held.Definition)
	assert.Equal(t, map[string][]knowledge.OpType{first: {knowledge.OpTermStatus}}, e.proposals(t, "user-1", knowledge.ChangeSetInReview))

	got = ada.push(t, put(withStatus("c-dock", "dock", "", model.TermForbidden)), nil)
	assert.Equal(t, map[string][]knowledge.OpType{got.ChangesetID: {knowledge.OpConceptCreate, knowledge.OpTermStatus}},
		e.proposals(t, "user-1", knowledge.ChangeSetInReview))
	assert.NotContains(t, conceptIDs(e.concepts(t)), "c-dock")

	// A colleague's proposal from the same project leaves it open.
	bo := pusher(e, "user-2")
	bo.at = ada.at
	bo.push(t, put(withStatus("c-quay", "quay", "", model.TermPreferred)), nil)
	assert.Len(t, e.proposals(t, "user-1", knowledge.ChangeSetInReview), 1)
	assert.Len(t, e.proposals(t, "user-2", knowledge.ChangeSetInReview), 1)
}

// A rejected change is not proposed again while the person's copy still holds
// it, and a different change of the same term is.
func TestPushReview_ARejectedChangeIsNotProposedAgain(t *testing.T) {
	e := newPartsEnv(t)
	ctx := t.Context()
	ada := pusher(e, "user-1")
	ada.push(t, put(withStatus("c-berth", "berth", "", model.TermApproved)), &apiclient.TermsEdits{})
	got := ada.push(t, put(withStatus("c-berth", "berth", "", model.TermForbidden)), nil)
	rejected := got.ChangesetID
	require.NoError(t, e.ks.AddReview(ctx, &knowledge.ChangeSetReview{WorkspaceID: partsWorkspace, ChangesetID: rejected, Reviewer: "user-9", Verdict: knowledge.VerdictReject}))
	require.NoError(t, e.ks.SetChangeSetStatus(ctx, partsWorkspace, rejected, knowledge.ChangeSetDraft))

	got = ada.push(t, put(withStatus("c-berth", "berth", "Where a ship lies.", model.TermForbidden)), nil)
	require.Len(t, got.Declined, 1)
	assert.Equal(t, rejected, got.Declined[0].ChangesetID)
	assert.Empty(t, got.Waiting)
	assert.Empty(t, e.proposals(t, "user-1", knowledge.ChangeSetInReview))
	held, _ := e.concept(t, "c-berth")
	assert.Equal(t, model.TermApproved, held.Terms[0].Status)
	assert.Equal(t, "Where a ship lies.", held.Definition, "the ordinary edit applies")

	got = ada.push(t, put(withStatus("c-berth", "berth", "Where a ship lies.", model.TermPreferred)), nil)
	assert.Empty(t, got.Declined)
	assert.Len(t, got.Waiting, 1)
	assert.Len(t, e.proposals(t, "user-1", knowledge.ChangeSetInReview), 1)
}

// What the push edits beside a waiting concept waits too: a relation to it
// and an ordinary edit of it. No push fails on them, and each takes effect
// when the change-set merges.
func TestPushReview_DependentEditsWaitAndMerge(t *testing.T) {
	e := newPartsEnv(t)
	ctx := t.Context()
	ada := pusher(e, "user-1")
	berth := withStatus("c-berth", "berth", "", model.TermApproved)
	ada.push(t, put(berth), &apiclient.TermsEdits{})
	ada.push(t, put(withStatus("c-dock", "dock", "", model.TermForbidden)), nil)

	rels, adds := oneRelation(true, "r-dock", "c-dock", "c-berth")
	got := ada.push(t, projector.TermsChange{PutRelations: rels}, &apiclient.TermsEdits{RelationAdds: adds})
	assert.Empty(t, e.relationIDs(t))
	assert.Equal(t, []string{"r-dock"}, got.Suggested)
	dock := withStatus("c-dock", "dock", "A place to moor.", model.TermForbidden)
	got = ada.push(t, put(dock), &apiclient.TermsEdits{Updates: []apiclient.ConceptEdit{{ConceptID: "c-dock",
		Concept: apiclient.UpdateConceptParams{Definition: dock.Definition, Terms: venue.TermInfos(dock.Terms)}}}})
	assert.Equal(t, map[string][]knowledge.OpType{got.ChangesetID: {knowledge.OpConceptCreate, knowledge.OpRelationAdd}},
		e.proposals(t, "user-1", knowledge.ChangeSetInReview))

	require.NoError(t, e.ks.AddReview(ctx, &knowledge.ChangeSetReview{WorkspaceID: partsWorkspace, ChangesetID: got.ChangesetID, Reviewer: "user-9", Verdict: knowledge.VerdictApprove}))
	require.NoError(t, e.ks.SetChangeSetStatus(ctx, partsWorkspace, got.ChangesetID, knowledge.ChangeSetApproved))
	cs, err := e.ks.GetChangeSet(ctx, partsWorkspace, got.ChangesetID)
	require.NoError(t, err)
	require.NotNil(t, cs.Held)
	assert.Len(t, cs.Held.Ops, 3, "it names every operation it decides")
	_, err = knowledge.NewEngine(nil, e.termsStore(t), e.ks).MergeChangeSet(ctx, partsWorkspace, e.ks, *cs)
	require.NoError(t, err)
	held, ok := e.concept(t, "c-dock")
	require.True(t, ok)
	assert.Equal(t, model.TermForbidden, held.Terms[0].Status)
	assert.Equal(t, "A place to moor.", held.Definition)
	assert.Equal(t, []string{"r-dock"}, e.relationIDs(t))
}

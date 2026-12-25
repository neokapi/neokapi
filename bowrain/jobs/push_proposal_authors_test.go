package jobs

import (
	"encoding/json"
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// proposalOf is a push that proposes one governed operation, named as every
// released plugin names it.
func proposalOf(t *testing.T, op knowledge.OpType, payload any) *apiclient.TermsEdits {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	return &apiclient.TermsEdits{Proposal: &apiclient.TermsProposal{
		Name: "kapi push", Origin: knowledge.LegacyPushOrigin,
		Ops: []apiclient.ChangeSetOpInput{{Op: string(op), Payload: raw}},
	}}
}

func forbidding(id, text, definition string) knowledge.ConceptCreatePayload {
	return knowledge.ConceptCreatePayload{Concept: termtypes.Concept{ID: id, Definition: definition,
		Terms: []termtypes.Term{{Text: text, Locale: "en", Status: model.TermForbidden}}}}
}

// proposeAs pushes edits as author and returns what the push reports of them.
func (e *partsEnv) proposeAs(t *testing.T, job, author string, edits *apiclient.TermsEdits, more map[string]any) *venue.PushTermsOutcome {
	t.Helper()
	parts := map[string]any{"terms": edits, "terms_author": author}
	maps.Copy(parts, more)
	require.NoError(t, e.push(t, job, parts))
	raw, err := e.deps.JobStore.PushParts(t.Context(), "push-"+job)
	require.NoError(t, err)
	var report venue.PushParts
	require.NoError(t, json.Unmarshal([]byte(raw), &report))
	require.NotNil(t, report.Terms)
	return report.Terms
}

func (e *partsEnv) statusOf(t *testing.T, id string) knowledge.ChangeSetStatus {
	t.Helper()
	cs, err := e.ks.GetChangeSet(t.Context(), partsWorkspace, id)
	require.NoError(t, err)
	return cs.Status
}

// Two people push in turn. Each has one open proposal, and neither push
// touches the other's.
func TestPushProposal_EachAuthorHasTheirOwn(t *testing.T) {
	e := newPartsEnv(t)
	create := func(id string) *apiclient.TermsEdits {
		return proposalOf(t, knowledge.OpConceptCreate, forbidding(id, id, ""))
	}
	ada := e.proposeAs(t, "ada-1", "ada", create("c-one"), nil).ChangesetID
	ben := e.proposeAs(t, "ben-1", "ben", create("c-two"), nil).ChangesetID
	assert.Equal(t, knowledge.ChangeSetInReview, e.statusOf(t, ada))

	// The same operations from another person are that person's proposal.
	same := e.proposeAs(t, "ben-2", "ben", create("c-one"), nil)
	assert.False(t, same.ChangesetUnchanged)
	assert.NotEqual(t, ada, same.ChangesetID)
	assert.Equal(t, knowledge.ChangeSetSuperseded, e.statusOf(t, ben), "a person's next push replaces their own")
	assert.Equal(t, knowledge.ChangeSetInReview, e.statusOf(t, ada))

	again := e.proposeAs(t, "ada-2", "ada", create("c-one"), nil)
	assert.True(t, again.ChangesetUnchanged)
	assert.Equal(t, ada, again.ChangesetID)
	assert.Equal(t, knowledge.ChangeSetInReview, e.statusOf(t, same.ChangesetID))
}

// One person works in two projects of the workspace. A push of one leaves
// what the other proposed open.
func TestPushProposal_EachProjectHasItsOwn(t *testing.T) {
	e := newPartsEnv(t)
	require.NoError(t, e.cs.CreateProject(t.Context(), &store.Project{ID: "p-second", Name: "Second", WorkspaceID: partsWorkspace}))
	first := e.proposeAs(t, "first", "ada", proposalOf(t, knowledge.OpConceptCreate, forbidding("c-one", "one", "")), nil).ChangesetID
	e.project = "p-second"
	second := e.proposeAs(t, "second", "ada", proposalOf(t, knowledge.OpConceptCreate, forbidding("c-two", "two", "")), nil).ChangesetID
	assert.Equal(t, knowledge.ChangeSetInReview, e.statusOf(t, first))
	assert.Equal(t, knowledge.ChangeSetInReview, e.statusOf(t, second))
}

// A push with a tool token proposes as the tool. It replaces what that tool
// proposed for the same member, not what the member pushed, nor what a tool
// another member gave the same name proposed.
func TestPushProposal_ATokenHasItsOwn(t *testing.T) {
	e := newPartsEnv(t)
	push := func(job, author, issuer, concept string) string {
		return e.proposeAs(t, job, author, proposalOf(t, knowledge.OpConceptCreate, forbidding(concept, concept, "")),
			map[string]any{"terms_on_behalf_of": issuer}).ChangesetID
	}
	person := push("person", "ada", "", "c-person")
	first := push("tool-1", "tool/ci", "ada", "c-one")
	other := push("tool-ben", "tool/ci", "ben", "c-ben")
	second := push("tool-2", "tool/ci", "ada", "c-two")
	assert.Equal(t, knowledge.ChangeSetSuperseded, e.statusOf(t, first))
	for _, id := range []string{person, other, second} {
		assert.Equal(t, knowledge.ChangeSetInReview, e.statusOf(t, id))
	}
	cs, err := e.ks.GetChangeSet(t.Context(), partsWorkspace, second)
	require.NoError(t, err)
	assert.Equal(t, "tool/ci", cs.CreatedBy)
}

// A change-set that carries the pusher's origin but was opened by someone
// else, or that holds an operation of someone else's, is not the pusher's
// proposal. Neither is one under the origin all pushes once shared. Each
// holds the same operations as the push, and the push leaves it open.
func TestPushProposal_IgnoresWhatTheAuthorDidNotWrite(t *testing.T) {
	for _, tc := range []struct {
		name, origin, creator, opAuthor string
	}{
		{"opened by someone else", knowledge.PushOrigin(partsProject, "ada", ""), "ben", "ben"},
		{"opened by someone else with the pusher's operation", knowledge.PushOrigin(partsProject, "ada", ""), "ben", "ada"},
		{"someone else added the operation", knowledge.PushOrigin(partsProject, "ada", ""), "ada", "ben"},
		{"the shared origin", knowledge.LegacyPushOrigin, "ada", "ada"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPartsEnv(t)
			ctx := t.Context()
			edits := proposalOf(t, knowledge.OpConceptCreate, forbidding("c-one", "one", ""))
			planted := &knowledge.ChangeSet{WorkspaceID: partsWorkspace, Name: "planted", CreatedBy: tc.creator}
			require.NoError(t, e.ks.CreateChangeSet(ctx, planted))
			require.NoError(t, e.ks.AppendOp(ctx, &knowledge.ChangeSetOp{
				WorkspaceID: partsWorkspace, ChangesetID: planted.ID, Op: knowledge.OpConceptCreate,
				Payload: edits.Proposal.Ops[0].Payload, CreatedBy: tc.opAuthor,
			}))
			// A row from before the store refused the origin.
			_, err := e.db.ExecContext(ctx, `UPDATE kg_changesets SET origin = $1, status = 'in_review' WHERE id = $2`, tc.origin, planted.ID)
			require.NoError(t, err)

			got := e.proposeAs(t, "ada-1", "ada", edits, nil)
			assert.False(t, got.ChangesetUnchanged)
			assert.NotEqual(t, planted.ID, got.ChangesetID)
			assert.Equal(t, knowledge.ChangeSetInReview, e.statusOf(t, planted.ID))
		})
	}
}

// Two people propose for one concept and both proposals are approved. The
// first merges. The second says the same and changes nothing, or is refused
// with the conflict, and what the first put in place stays.
func TestPushProposal_TheSecondMergeDoesNotUndoTheFirst(t *testing.T) {
	berth := termtypes.Concept{ID: "c-berth", Definition: "Where a ship lies.",
		Terms: []termtypes.Term{{Text: "berth", Locale: "en", Status: model.TermApproved}}}
	quay := termtypes.Concept{ID: "c-quay", Terms: []termtypes.Term{{Text: "quay", Locale: "en", Status: model.TermApproved}}}
	status := func(to model.TermStatus) any {
		return knowledge.TermStatusPayload{ConceptID: "c-berth", Locale: "en", Text: "berth", From: model.TermApproved, To: to}
	}
	add := func(to model.TermStatus) any {
		return knowledge.TermAddPayload{ConceptID: "c-berth", Term: termtypes.Term{Text: "dock", Locale: "en", Status: to}}
	}
	replaced := func(note string) any {
		return knowledge.RelationAddPayload{Relation: termtypes.ConceptRelation{
			ID: "r-one", SourceID: "c-berth", TargetID: "c-quay", RelationType: graph.LabelReplacedBy, Note: note}}
	}
	for _, tc := range []struct {
		name          string
		op            knowledge.OpType
		first, second any
		conflict      bool
	}{
		{"status", knowledge.OpTermStatus, status(model.TermForbidden), status(model.TermPreferred), true},
		{"new concept", knowledge.OpConceptCreate, forbidding("c-new", "pier", "A first."), forbidding("c-new", "pier", "A second."), true},
		{"the same new concept", knowledge.OpConceptCreate, forbidding("c-new", "pier", "A first."), forbidding("c-new", "pier", "A first."), false},
		{"new term", knowledge.OpTermAdd, add(model.TermForbidden), add(model.TermPreferred), true},
		{"the same new term", knowledge.OpTermAdd, add(model.TermForbidden), add(model.TermForbidden), false},
		{"new relation", knowledge.OpRelationAdd, replaced("a"), replaced("b"), true},
		{"the same new relation", knowledge.OpRelationAdd, replaced("a"), replaced("a"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPartsEnv(t)
			ctx := t.Context()
			tb := e.termsStore(t)
			require.NoError(t, tb.AddConcept(ctx, berth))
			require.NoError(t, tb.AddConcept(ctx, quay))
			ada := e.proposeAs(t, "ada-1", "ada", proposalOf(t, tc.op, tc.first), nil).ChangesetID
			ben := e.proposeAs(t, "ben-1", "ben", proposalOf(t, tc.op, tc.second), nil).ChangesetID

			engine := knowledge.NewEngine(nil, tb, e.ks)
			merge := func(id string) error {
				require.NoError(t, e.ks.AddReview(ctx, &knowledge.ChangeSetReview{
					WorkspaceID: partsWorkspace, ChangesetID: id, Reviewer: "carol", Verdict: knowledge.VerdictApprove, Basis: knowledge.BasisPeer,
				}))
				require.NoError(t, e.ks.SetChangeSetStatus(ctx, partsWorkspace, id, knowledge.ChangeSetApproved))
				cs, err := e.ks.GetChangeSet(ctx, partsWorkspace, id)
				require.NoError(t, err)
				_, err = engine.MergeChangeSet(ctx, partsWorkspace, e.ks, *cs)
				return err
			}
			state := func() string {
				rels, err := tb.ListRelations(ctx, nil)
				require.NoError(t, err)
				data, err := json.Marshal([]any{e.concepts(t), rels})
				require.NoError(t, err)
				return string(data)
			}
			before := state()
			require.NoError(t, merge(ada))
			merged := state()
			require.NotEqual(t, before, merged)

			err := merge(ben)
			if tc.conflict {
				require.ErrorIs(t, err, knowledge.ErrMergeConflict)
				assert.Equal(t, knowledge.ChangeSetApproved, e.statusOf(t, ben))
			} else {
				require.NoError(t, err)
			}
			if !tc.conflict {
				// The merge may stamp updated_at; what the rows say is the same.
				assert.Len(t, e.concepts(t), map[bool]int{true: 3, false: 2}[tc.op == knowledge.OpConceptCreate])
				for _, c := range e.concepts(t) {
					if c.ID == "c-berth" && tc.op == knowledge.OpTermAdd {
						assert.Len(t, c.Terms, 2)
					}
				}
				return
			}
			assert.Equal(t, merged, state(), "what the first proposal put in place stays")
		})
	}
}

// A proposal adds a relation, or changes one the workspace holds by naming the
// content it replaces. A change whose starting content moved is a conflict, as
// is an addition over a relation that is already there. A removal that names
// what it removes takes out nothing else. What a change-set removed earlier is
// free for its later operations to add.
func TestPushedRelation_ReplacesOnlyWhatItNames(t *testing.T) {
	relation := func(kind, note string) termtypes.ConceptRelation {
		return termtypes.ConceptRelation{ID: "r-one", SourceID: "c-berth", TargetID: "c-quay", RelationType: kind, Note: note}
	}
	held := relation(graph.LabelReplacedBy, "held")
	other := relation(graph.LabelReplacedBy, "other")
	edited := relation(graph.LabelReplacedBy, "edited")
	op := func(kind knowledge.OpType, payload any) apiclient.ChangeSetOpInput {
		data, err := json.Marshal(payload)
		require.NoError(t, err)
		return apiclient.ChangeSetOpInput{Op: string(kind), Payload: data}
	}
	add := func(rel termtypes.ConceptRelation, replaces *termtypes.ConceptRelation) apiclient.ChangeSetOpInput {
		return op(knowledge.OpRelationAdd, knowledge.RelationAddPayload{Relation: rel, Replaces: replaces})
	}
	remove := op(knowledge.OpRelationRemove, knowledge.RelationRemovePayload{RelationID: "r-one"})
	removeHeld := op(knowledge.OpRelationRemove, knowledge.RelationRemovePayload{RelationID: "r-one", Relation: &held})
	gone := &termtypes.ConceptRelation{}
	ended := relation(graph.LabelRelated, "held")
	berth := termtypes.Concept{ID: "c-berth", Terms: []termtypes.Term{{Text: "berth", Locale: "en", Status: model.TermApproved}}}
	quay := termtypes.Concept{ID: "c-quay", Terms: []termtypes.Term{{Text: "quay", Locale: "en", Status: model.TermApproved}}}
	again := berth
	again.Definition = "A place to moor."

	for _, tc := range []struct {
		name   string
		stored *termtypes.ConceptRelation
		ops    []apiclient.ChangeSetOpInput
		want   *termtypes.ConceptRelation // nil: the merge is a conflict
		// since is what somebody stores after the push, gone when they remove
		// the relation.
		since *termtypes.ConceptRelation
	}{
		{"an addition", nil, []apiclient.ChangeSetOpInput{add(edited, nil)}, &edited, nil},
		{"an addition over a stored relation", &held, []apiclient.ChangeSetOpInput{add(edited, nil)}, nil, nil},
		{"an addition of what somebody added since", nil, []apiclient.ChangeSetOpInput{add(held, nil)}, &held, &held},
		{"a change of what is stored", &held, []apiclient.ChangeSetOpInput{add(edited, &held)}, &edited, nil},
		{"a change of type", &held, []apiclient.ChangeSetOpInput{add(ended, &held)}, &ended, nil},
		{"a change of what was stored before", &other, []apiclient.ChangeSetOpInput{add(edited, &held)}, nil, nil},
		{"a change of a removed relation", nil, []apiclient.ChangeSetOpInput{add(edited, &held)}, nil, nil},
		{"a change that somebody made since", &held, []apiclient.ChangeSetOpInput{add(edited, &held)}, &edited, &edited},
		{"a removal, then an addition", &held, []apiclient.ChangeSetOpInput{remove, add(edited, nil)}, &edited, nil},
		{"a removal, then a change", &held, []apiclient.ChangeSetOpInput{remove, add(edited, &held)}, nil, nil},
		{"two additions that differ", nil, []apiclient.ChangeSetOpInput{add(edited, nil), add(other, nil)}, nil, nil},
		{"a removal of what is stored", &held, []apiclient.ChangeSetOpInput{removeHeld}, gone, nil},
		{"a removal of what was stored before", &other, []apiclient.ChangeSetOpInput{removeHeld}, nil, nil},
		{"a removal that somebody made since", &held, []apiclient.ChangeSetOpInput{removeHeld}, gone, gone},
		{"a change, then a removal of what was stored before", &held, []apiclient.ChangeSetOpInput{add(edited, &held), removeHeld}, nil, nil},
		{"its concept deleted and created again", &held, []apiclient.ChangeSetOpInput{
			op(knowledge.OpConceptDelete, knowledge.ConceptDeletePayload{ConceptID: "c-berth"}),
			op(knowledge.OpConceptCreate, knowledge.ConceptCreatePayload{Concept: again}),
			add(edited, nil),
		}, &edited, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPartsEnv(t)
			ctx := t.Context()
			tb := e.termsStore(t)
			require.NoError(t, tb.AddConcept(ctx, berth))
			require.NoError(t, tb.AddConcept(ctx, quay))
			if tc.stored != nil {
				require.NoError(t, tb.AddRelation(ctx, *tc.stored))
			}
			before, err := tb.ListRelations(ctx, nil)
			require.NoError(t, err)
			id := e.proposeAs(t, "ada-1", "ada", &apiclient.TermsEdits{Proposal: &apiclient.TermsProposal{
				Name: "relations", Origin: knowledge.LegacyPushOrigin, Ops: tc.ops,
			}}, nil).ChangesetID
			if tc.since != nil {
				if tc.stored != nil {
					require.NoError(t, tb.DeleteRelation(ctx, tc.stored.ID))
				}
				if tc.since != gone {
					require.NoError(t, tb.AddRelation(ctx, *tc.since))
				}
			}
			require.NoError(t, e.ks.AddReview(ctx, &knowledge.ChangeSetReview{
				WorkspaceID: partsWorkspace, ChangesetID: id, Reviewer: "carol", Verdict: knowledge.VerdictApprove, Basis: knowledge.BasisPeer,
			}))
			require.NoError(t, e.ks.SetChangeSetStatus(ctx, partsWorkspace, id, knowledge.ChangeSetApproved))
			cs, err := e.ks.GetChangeSet(ctx, partsWorkspace, id)
			require.NoError(t, err)
			res, err := knowledge.NewEngine(nil, tb, e.ks).MergeChangeSet(ctx, partsWorkspace, e.ks, *cs)
			if tc.want == nil {
				require.ErrorIs(t, err, knowledge.ErrMergeConflict)
			} else {
				require.NoError(t, err)
			}

			after, err := tb.ListRelations(ctx, nil)
			require.NoError(t, err)
			if tc.want == nil {
				assert.Equal(t, before, after, "a refused merge changes nothing")
				return
			}
			if tc.want == gone {
				assert.Empty(t, after)
				assert.ElementsMatch(t, []string{"c-berth", "c-quay"}, res.ConceptsTouched, "both ends get a revision")
				return
			}
			require.Len(t, after, 1)
			assert.True(t, sqlterms.SameRelation(*tc.want, after[0]), "the workspace holds %+v", after[0])
		})
	}
}

// Nobody has anything to approve in a push whose edits the terms hold already:
// it opens no change-set, and the terms stay as they are.
func TestPushedRelation_ProposesNothingThatIsInPlace(t *testing.T) {
	was := termtypes.ConceptRelation{ID: "r-one", SourceID: "c-berth", TargetID: "c-quay", RelationType: graph.LabelReplacedBy, Note: "was"}
	is := was
	is.Note = "is"
	for name, tc := range map[string]struct {
		stored  []termtypes.ConceptRelation
		op      knowledge.OpType
		payload any
	}{
		"an addition of what is stored": {[]termtypes.ConceptRelation{is}, knowledge.OpRelationAdd, knowledge.RelationAddPayload{Relation: is}},
		"a change already made":         {[]termtypes.ConceptRelation{is}, knowledge.OpRelationAdd, knowledge.RelationAddPayload{Relation: is, Replaces: &was}},
		"a removal already made":        {nil, knowledge.OpRelationRemove, knowledge.RelationRemovePayload{RelationID: "r-one", Relation: &was}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newPartsEnv(t)
			tb := e.termsStore(t)
			for _, id := range []string{"c-berth", "c-quay"} {
				require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: id, Terms: []termtypes.Term{{Text: id, Locale: "en", Status: model.TermApproved}}}))
			}
			for _, r := range tc.stored {
				require.NoError(t, tb.AddRelation(t.Context(), r))
			}
			before, err := tb.ListRelations(t.Context(), nil)
			require.NoError(t, err)
			require.Len(t, before, len(tc.stored))
			data, err := json.Marshal(tc.payload)
			require.NoError(t, err)
			out := e.proposeAs(t, "ada-1", "ada", &apiclient.TermsEdits{Proposal: &apiclient.TermsProposal{
				Name: "relations", Origin: knowledge.LegacyPushOrigin, Ops: []apiclient.ChangeSetOpInput{{Op: string(tc.op), Payload: data}},
			}}, nil)
			assert.Empty(t, out.ChangesetID)
			assert.Zero(t, out.ConceptsProposed)
			for _, status := range []knowledge.ChangeSetStatus{knowledge.ChangeSetDraft, knowledge.ChangeSetInReview} {
				sets, err := e.ks.ListChangeSets(t.Context(), partsWorkspace, status)
				require.NoError(t, err)
				assert.Empty(t, sets)
			}
			after, err := tb.ListRelations(t.Context(), nil)
			require.NoError(t, err)
			assert.Equal(t, before, after)
		})
	}
}

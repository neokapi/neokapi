package jobs

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// termsSegment is the ledger part a checkout sends for a terms write it made
// itself.
func termsSegment(t *testing.T, writer string, changes ...projector.TermsChange) map[string]any {
	t.Helper()
	return termsSegmentAt(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), writer, changes...)
}

// termsSegmentAt is termsSegment for writes made at one time. A log is read in
// the order its entries were made.
func termsSegmentAt(t *testing.T, at time.Time, writer string, changes ...projector.TermsChange) map[string]any {
	t.Helper()
	var ops []workspace.Op
	last := ""
	for _, change := range changes {
		op, err := projector.TermsWrite("prj_parts", at, projector.Origin{By: "import"}, change)
		require.NoError(t, err)
		op.ID = workspace.NewOpID(at, last)
		last = op.ID
		ops = append(ops, op)
	}
	data, err := workspace.EncodeSegment(ops)
	require.NoError(t, err)
	return map[string]any{
		"context_objects":    []apiclient.ContextObjectWire{{Name: workspace.SegmentName(writer, ops[0].ID), Data: data}},
		"context_key":        "prj_parts",
		"context_operations": len(ops),
	}
}

// threeConcepts is three concepts and a relation as a checkout that imported
// them holds them: the change its log records, and the edits its push plans.
func threeConcepts(withIDs bool) (projector.TermsChange, *apiclient.TermsEdits) {
	var change projector.TermsChange
	edits := &apiclient.TermsEdits{}
	for _, id := range []string{"c-one", "c-two", "c-three"} {
		c := termtypes.Concept{ID: id, Domain: "ui", Definition: "Concept " + id + ".",
			Terms: []termtypes.Term{{Text: id, Locale: "en", Status: model.TermApproved}}}
		change.PutConcepts = append(change.PutConcepts, c)
		p := apiclient.CreateConceptParams{Domain: c.Domain, Definition: c.Definition, Terms: venue.TermInfos(c.Terms)}
		if withIDs {
			p.ID = id
		}
		edits.Creates = append(edits.Creates, p)
	}
	change.PutRelations, edits.RelationAdds = oneRelation(withIDs, "r-one", "c-one", "c-two")
	return change, edits
}

func oneRelation(withID bool, id, source, target string) ([]termtypes.ConceptRelation, []apiclient.RelationEdit) {
	rel := termtypes.ConceptRelation{ID: id, SourceID: source, TargetID: target, RelationType: graph.LabelRelated}
	add := apiclient.RelationEdit{SourceID: source, Relation: apiclient.AddRelationParams{TargetID: target, RelationType: rel.RelationType}}
	if withID {
		add.Relation.ID = id
	}
	return []termtypes.ConceptRelation{rel}, []apiclient.RelationEdit{add}
}

func (e *partsEnv) relationIDs(t *testing.T) []string {
	t.Helper()
	rels, err := e.termsStore(t).ListRelations(t.Context(), nil)
	require.NoError(t, err)
	ids := []string{}
	for _, r := range rels {
		ids = append(ids, r.ID)
	}
	return ids
}

func conceptIDs(cs []termtypes.Concept) []string {
	ids := []string{}
	for _, c := range cs {
		ids = append(ids, c.ID)
	}
	return ids
}

func (e *partsEnv) termsOutcome(t *testing.T, pushID string) *venue.PushTermsOutcome {
	t.Helper()
	raw, err := e.deps.JobStore.PushParts(t.Context(), pushID)
	require.NoError(t, err)
	var parts venue.PushParts
	require.NoError(t, json.Unmarshal([]byte(raw), &parts))
	require.NotNil(t, parts.Terms)
	return parts.Terms
}

// A push carries a new concept as an edit and as an operation in its context
// log. The workspace holds one concept for the two, under the id the log
// names, whether or not the edit names it.
func TestPushParts_ANewConceptIsStoredOnce(t *testing.T) {
	for _, tc := range []struct {
		name    string
		withIDs bool
	}{{"a plugin that sends ids", true}, {"a plugin that sends none", false}} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPartsEnv(t)
			change, edits := threeConcepts(tc.withIDs)
			parts := termsSegment(t, "w1", change)
			parts["terms"], parts["terms_author"] = edits, "user-1"
			require.NoError(t, e.push(t, "job-first", parts))

			held := e.concepts(t)
			assert.ElementsMatch(t, []string{"c-one", "c-two", "c-three"}, conceptIDs(held))
			for _, c := range held {
				assert.True(t, termscope.Workspace(c), "%s applies in the whole workspace", c.ID)
			}
			assert.Equal(t, []string{"r-one"}, e.relationIDs(t))
			out := e.termsOutcome(t, "push-job-first")
			assert.Equal(t, 3, out.ConceptsApplied)
			assert.Equal(t, 1, out.RelationsApplied)
			assert.True(t, out.KeepsIDs)
			assert.Empty(t, out.Suggested)

			// A relation added later to concepts the workspace holds.
			rels, adds := oneRelation(tc.withIDs, "r-two", "c-two", "c-three")
			later := termsSegment(t, "w2", projector.TermsChange{PutRelations: rels})
			later["terms"], later["terms_author"] = &apiclient.TermsEdits{RelationAdds: adds}, "user-1"
			require.NoError(t, e.pushBlocks(t, "job-relation", "Hello there", later))
			assert.ElementsMatch(t, []string{"r-one", "r-two"}, e.relationIDs(t))

			if !tc.withIDs {
				return
			}
			// The same edits again, as a checkout sends them that was not told
			// the first push landed.
			require.NoError(t, e.pushBlocks(t, "job-second", "Hello again", map[string]any{"terms": edits, "terms_author": "user-1"}))
			assert.Len(t, e.concepts(t), 3)
			assert.Len(t, e.relationIDs(t), 2)
			assert.Zero(t, e.termsOutcome(t, "push-job-second").ConceptsApplied)
		})
	}
}

// An edit its pusher may not make stands as a suggestion, and the outcome
// names it, so the pusher's checkout does not take it for applied.
func TestPushParts_ASuggestedCreateIsNamed(t *testing.T) {
	e := newPartsEnvGranting(t, platauth.PermViewContent|platauth.PermTranslate)
	change, edits := threeConcepts(true)
	change.PutRelations, edits.RelationAdds = nil, nil
	parts := termsSegment(t, "w1", change)
	parts["terms"], parts["terms_author"] = edits, "user-1"
	require.NoError(t, e.push(t, "job-suggest", parts))
	assert.Empty(t, e.concepts(t))
	out := e.termsOutcome(t, "push-job-suggest")
	assert.True(t, out.KeepsIDs)
	assert.ElementsMatch(t, []string{"c-one", "c-two", "c-three"}, out.Suggested)
	assert.Zero(t, out.ConceptsApplied, "none took effect")
	assert.Empty(t, out.OutsideRegion, "a region is not why")
}

// A push that puts a term outside the region its pusher manages names the
// term, and no other, in the part that carried it.
func TestPushParts_ATermOutsideTheRegionIsNamed(t *testing.T) {
	acme := platauth.CoordinateReach{{"brand": "acme"}}
	at := func(id, brand string) termtypes.Concept {
		c := termtypes.Concept{ID: id, Terms: []termtypes.Term{{Text: "word of " + id, Locale: "en", Status: model.TermApproved}}}
		c.ScopeToPoint("", map[string]string{"brand": brand})
		return c
	}
	pusher := func(e *partsEnv) principal.Principal {
		return principal.Principal{Kind: principal.Person, UserID: "user-1", WorkspaceID: partsWorkspace, ProjectID: e.project,
			Project: e.granted, Workspace: e.granted, Coordinates: acme}
	}

	e := newPartsEnv(t)
	log := termsSegment(t, "w1", projector.TermsChange{PutConcepts: []termtypes.Concept{at("c-acme", "acme"), at("c-globex", "globex")}})
	log["principal"] = pusher(e)
	require.NoError(t, e.push(t, "job-log", log))
	raw, err := e.deps.JobStore.PushParts(t.Context(), "push-job-log")
	require.NoError(t, err)
	var report venue.PushParts
	require.NoError(t, json.Unmarshal([]byte(raw), &report))
	require.NotNil(t, report.Ledger)
	assert.Equal(t, []string{"word of c-globex"}, report.Ledger.OutsideRegion)
	assert.Empty(t, e.concepts(t), "a change is one suggestion, whole")

	// A term edit names no region, so it is one of the whole project.
	require.NoError(t, e.push(t, "job-edits", map[string]any{
		"principal": pusher(e), "terms_author": "user-1",
		"terms": &apiclient.TermsEdits{Creates: []apiclient.CreateConceptParams{{ID: "c-plain", ProjectID: e.project, Terms: []apiclient.TermInfo{{Text: "plain", Locale: "en", Status: string(model.TermApproved)}}}}},
	}))
	out := e.termsOutcome(t, "push-job-edits")
	assert.Equal(t, []string{"plain"}, out.OutsideRegion)
	assert.Equal(t, []string{"c-plain"}, out.Suggested)
	assert.Zero(t, out.ConceptsApplied)
}

// The context log is no way around the checks on a push's edits: a reserved id
// or a date out of range in it fails the push, and the worker goes on.
func TestPushParts_TheLedgerNamesNoReservedIDOrLateDate(t *testing.T) {
	late, err := time.Parse(time.RFC3339, "9999-12-31T23:00:00-05:00")
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		change projector.TermsChange
		want   string
	}{
		"a reserved id": {projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: terms.ShadowIDPrefix + "p:c"}}}, "reserved for the server"},
		"a late date": {projector.TermsChange{
			PutConcepts:  []termtypes.Concept{{ID: "a"}, {ID: "b"}},
			PutRelations: []termtypes.ConceptRelation{{ID: "r", SourceID: "a", TargetID: "b", RelationType: graph.LabelRelated, Validity: &graph.Validity{ValidTo: &late}}},
		}, "years 1 to 9998"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newPartsEnv(t)
			require.ErrorContains(t, e.push(t, "job-refused", termsSegment(t, "w1", tc.change)), tc.want)
			assert.Empty(t, e.concepts(t))
			assert.Zero(t, e.blocks(t))
			change, edits := threeConcepts(true)
			parts := termsSegment(t, "w2", change)
			parts["terms"], parts["terms_author"] = edits, "user-1"
			require.NoError(t, e.push(t, "job-next", parts))
			assert.Len(t, e.concepts(t), 3)
		})
	}
}

// An import records concepts and the relations between them as separate
// operations. One push carries both and the workspace holds both.
func TestPushParts_ARelationBetweenConceptsOfTheSamePush(t *testing.T) {
	e := newPartsEnv(t)
	change, edits := threeConcepts(true)
	relations := projector.TermsChange{PutRelations: change.PutRelations}
	change.PutRelations = nil
	parts := termsSegment(t, "w1", change, relations)
	parts["terms"], parts["terms_author"] = edits, "user-1"
	require.NoError(t, e.push(t, "job-import", parts))
	assert.ElementsMatch(t, []string{"c-one", "c-two", "c-three"}, conceptIDs(e.concepts(t)))
	assert.Equal(t, []string{"r-one"}, e.relationIDs(t))
}

// A checkout that removes a relation sends the removal as an edit and in its
// context log. The push goes through and counts it once. So does the push of a
// second checkout that removed the same relation.
func TestPushParts_ARemovedRelation(t *testing.T) {
	e := newPartsEnv(t)
	change, edits := threeConcepts(true)
	added := termsSegment(t, "w1", change)
	added["terms"], added["terms_author"] = edits, "user-1"
	require.NoError(t, e.push(t, "job-add", added))
	require.Equal(t, []string{"r-one"}, e.relationIDs(t))

	for i := range 2 {
		writer, job := fmt.Sprintf("w%d", i+2), fmt.Sprintf("job-remove-%d", i)
		parts := termsSegmentAt(t, time.Date(2026, 1, 2+i, 0, 0, 0, 0, time.UTC), writer, projector.TermsChange{DeleteRelations: []string{"r-one"}})
		parts["terms"], parts["terms_author"] = &apiclient.TermsEdits{RelationRemoves: []apiclient.RelationRemoval{{SourceID: "c-one", RelationID: "r-one"}}}, "user-1"
		require.NoError(t, e.pushBlocks(t, job, "Hello "+writer, parts))
		assert.Empty(t, e.relationIDs(t))
		out := e.termsOutcome(t, "push-"+job)
		assert.Equal(t, 1, out.RelationsApplied)
		assert.Empty(t, out.Suggested)
	}
}

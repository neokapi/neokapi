package knowledge

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/terms/termstest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A push proposes the edits that the terms do not hold yet, and leaves out those
// that its own log put in force before.
func TestOutstanding(t *testing.T) {
	st := termstest.Memory()
	boat := termtypes.Concept{ID: "c-boat", Terms: []termtypes.Term{
		{Text: "boat", Locale: "en", Status: model.TermForbidden}, {Text: "ship", Locale: "en", Status: model.TermPreferred},
	}}
	elsewhere := termtypes.Concept{
		ID: "c-elsewhere", Terms: boat.Terms, Properties: map[string]string{store.ProjectsProperty: `["p2"]`},
	}
	follows := termtypes.ConceptRelation{ID: "r-1", SourceID: "c-boat", TargetID: "c-elsewhere", RelationType: "RELATED"}
	for _, c := range []termtypes.Concept{boat, elsewhere} {
		require.NoError(t, st.AddConcept(t.Context(), c))
	}
	require.NoError(t, st.AddRelation(t.Context(), follows))
	unsaid := boat
	unsaid.Definition = "a small ship"
	other := follows
	other.TargetID, other.SourceID = "c-boat", "c-elsewhere"

	for name, tc := range map[string]struct {
		op      OpType
		payload any
		held    bool
	}{
		"a concept the terms hold":           {OpConceptCreate, ConceptCreatePayload{Concept: boat}, true},
		"a concept with another definition":  {OpConceptCreate, ConceptCreatePayload{Concept: unsaid}, false},
		"a concept of another project":       {OpConceptCreate, ConceptCreatePayload{Concept: elsewhere}, false},
		"a concept nobody has":               {OpConceptCreate, ConceptCreatePayload{Concept: termtypes.Concept{ID: "c-new", Terms: boat.Terms}}, false},
		"a concept that is gone":             {OpConceptDelete, ConceptDeletePayload{ConceptID: "c-gone"}, true},
		"a concept that is not gone":         {OpConceptDelete, ConceptDeletePayload{ConceptID: "c-boat"}, false},
		"a term the concept has":             {OpTermAdd, TermAddPayload{ConceptID: "c-boat", Term: boat.Terms[0]}, true},
		"a term with another status":         {OpTermAdd, TermAddPayload{ConceptID: "c-boat", Term: termtypes.Term{Text: "boat", Locale: "en", Status: model.TermApproved}}, false},
		"a term that is gone":                {OpTermRemove, TermRemovePayload{ConceptID: "c-boat", Locale: "en", Text: "dory"}, true},
		"a term that is not gone":            {OpTermRemove, TermRemovePayload{ConceptID: "c-boat", Locale: "en", Text: "ship"}, false},
		"a status the term has":              {OpTermStatus, TermStatusPayload{ConceptID: "c-boat", Locale: "en", Text: "boat", From: model.TermApproved, To: model.TermForbidden}, true},
		"a status the term does not have":    {OpTermStatus, TermStatusPayload{ConceptID: "c-boat", Locale: "en", Text: "ship", From: model.TermPreferred, To: model.TermDeprecated}, false},
		"a relation the terms hold":          {OpRelationAdd, RelationAddPayload{Relation: follows}, true},
		"the relation the other way":         {OpRelationAdd, RelationAddPayload{Relation: other}, false},
		"a relation that is gone":            {OpRelationRemove, RelationRemovePayload{RelationID: "r-gone"}, true},
		"a relation that is not gone":        {OpRelationRemove, RelationRemovePayload{RelationID: "r-1"}, false},
		"an operation that nobody can read":  {OpConceptCreate, map[string]any{"concept": "boat"}, false},
		"an operation of a kind nobody has":  {OpType("concept.rename"), map[string]any{"concept_id": "c-boat"}, false},
		"the release of what waits in a log": {OpLogRelease, LogReleasePayload{ProjectID: "p1"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := json.Marshal(tc.payload)
			require.NoError(t, err)
			op := &ChangeSetOp{Op: tc.op, Payload: raw}
			got, err := Outstanding(t.Context(), st, "p1", []*ChangeSetOp{op})
			require.NoError(t, err)
			if tc.held {
				assert.Empty(t, got)
				return
			}
			assert.Equal(t, []*ChangeSetOp{op}, got)
		})
	}

	// An edit that the terms hold stays beside one that takes it away first.
	op := func(kind OpType, payload any) *ChangeSetOp {
		raw, err := json.Marshal(payload)
		require.NoError(t, err)
		return &ChangeSetOp{Op: kind, Payload: raw}
	}
	create := op(OpConceptCreate, ConceptCreatePayload{Concept: boat})
	remove := op(OpConceptDelete, ConceptDeletePayload{ConceptID: "c-boat"})
	add := op(OpRelationAdd, RelationAddPayload{Relation: follows})
	takeOut := op(OpRelationRemove, RelationRemovePayload{RelationID: "r-1"})
	apart := op(OpTermAdd, TermAddPayload{ConceptID: "c-elsewhere", Term: termtypes.Term{Text: "dory", Locale: "en", Status: model.TermForbidden}})
	unrelated := op(OpConceptCreate, ConceptCreatePayload{Concept: termtypes.Concept{ID: "c-new", Terms: boat.Terms}})
	for name, tc := range map[string]struct{ ops, want []*ChangeSetOp }{
		"a relation removed and added again":           {[]*ChangeSetOp{takeOut, add}, []*ChangeSetOp{takeOut, add}},
		"a concept deleted and created again":          {[]*ChangeSetOp{remove, create}, []*ChangeSetOp{remove, create}},
		"a concept deleted, then its relation":         {[]*ChangeSetOp{remove, add}, []*ChangeSetOp{remove, add}},
		"all of them in place":                         {[]*ChangeSetOp{create, add}, []*ChangeSetOp{}},
		"beside a new concept":                         {[]*ChangeSetOp{create, unrelated, add}, []*ChangeSetOp{unrelated}},
		"beside an edit of a concept the relation has": {[]*ChangeSetOp{create, add, apart}, []*ChangeSetOp{create, add, apart}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Outstanding(t.Context(), st, "p1", tc.ops)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

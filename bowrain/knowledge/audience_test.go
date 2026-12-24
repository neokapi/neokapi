package knowledge

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/terms/termstest"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

func payload(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

func limited(id, projects string) termtypes.Concept {
	c := concept(id, term("widget", "en-US", model.TermApproved))
	if projects != "" {
		c.Properties = map[string]string{platstore.ProjectsProperty: projects}
	}
	return c
}

// The audience of a change-set is the limits of everything it names, whichever
// operation names it.
func TestAudiences_ComeFromWhatAChangeSetNames(t *testing.T) {
	ctx := t.Context()
	const ws = "ws"
	tb, store := termstest.Memory(), newMemStore()
	for _, c := range []termtypes.Concept{limited("open", ""), limited("of-a", "a"), limited("of-ab", "b,a"), limited("of-c", "c")} {
		_, err := tb.CreateConcept(ctx, c, "")
		require.NoError(t, err)
	}
	require.NoError(t, tb.AddRelation(ctx, termtypes.ConceptRelation{ID: "r1", SourceID: "open", TargetID: "of-c", RelationType: graph.LabelBroader}))
	require.NoError(t, store.AddRevision(ctx, &ConceptRevision{
		WorkspaceID: ws, ConceptID: "gone", Rev: 1, Snapshot: []byte(`{"concept_id":"gone","deleted":true,"projects":["d"]}`),
	}))

	about := func(id string) ChangeSetOp {
		return ChangeSetOp{Op: OpTermAdd, Payload: payload(t, TermAddPayload{ConceptID: id, Term: term("gadget", "en-US", model.TermApproved)})}
	}
	create := func(id, projects string) ChangeSetOp {
		return ChangeSetOp{Op: OpConceptCreate, Payload: payload(t, ConceptCreatePayload{Concept: limited(id, projects)})}
	}
	many := make([]ChangeSetOp, 0, 2*manyConcepts+3)
	for i := range 2 * manyConcepts {
		many = append(many, create("new-"+strconv.Itoa(i), ""))
	}
	many = append(many, about("open"), about("of-a"), about("gone"))

	for _, tc := range []struct {
		name string
		from string // the project a push proposes it from
		ops  []ChangeSetOp
		want Audience
		// The project an entry about the change-set is filed under, and whether
		// it names the change-set.
		file  string
		named bool
	}{
		{name: "nothing yet", named: true},
		{name: "a concept of the workspace", ops: []ChangeSetOp{about("open")}, named: true},
		{name: "a concept of one project", ops: []ChangeSetOp{about("of-a"), about("open")}, want: Audience{OneOf: [][]string{{"a"}}}, file: "a", named: true},
		{name: "a concept of two projects", ops: []ChangeSetOp{about("of-ab")}, want: Audience{OneOf: [][]string{{"a", "b"}}}},
		{name: "concepts of different projects", ops: []ChangeSetOp{about("of-c"), about("of-ab"), about("of-ab")}, want: Audience{OneOf: [][]string{{"a", "b"}, {"c"}}}},
		{name: "a concept it deletes", ops: []ChangeSetOp{{Op: OpConceptDelete, Payload: payload(t, ConceptDeletePayload{ConceptID: "of-a"})}}, want: Audience{OneOf: [][]string{{"a"}}}, file: "a", named: true},
		{name: "a concept that is gone", ops: []ChangeSetOp{about("gone")}, want: Audience{OneOf: [][]string{{"d"}}}, file: "d", named: true},
		{name: "a concept nobody knows", ops: []ChangeSetOp{about("of-a"), about("nowhere")}, want: Audience{OneOf: [][]string{{"a"}}, Unknown: true}},
		{name: "a concept it creates", ops: []ChangeSetOp{create("new", "a"), about("new")}, want: Audience{OneOf: [][]string{{"a"}}}, file: "a", named: true},
		{name: "a limit it sets", ops: []ChangeSetOp{{Op: OpConceptUpdate, Payload: payload(t, ConceptUpdatePayload{
			ConceptID: "open", Properties: map[string]string{platstore.ProjectsProperty: "a"},
		})}}, want: Audience{OneOf: [][]string{{"a"}}}, file: "a", named: true},
		{name: "a relation it adds", ops: []ChangeSetOp{{Op: OpRelationAdd, Payload: payload(t, RelationAddPayload{
			Relation: termtypes.ConceptRelation{ID: "r2", SourceID: "open", TargetID: "of-a"},
			Replaces: &termtypes.ConceptRelation{ID: "r2", SourceID: "open", TargetID: "of-c"},
		})}}, want: Audience{OneOf: [][]string{{"a"}, {"c"}}}},
		{name: "a relation it removes", ops: []ChangeSetOp{{Op: OpRelationRemove, Payload: payload(t, RelationRemovePayload{RelationID: "r1"})}}, want: Audience{OneOf: [][]string{{"c"}}}, file: "c", named: true},
		{name: "a relation that is gone", ops: []ChangeSetOp{{Op: OpRelationRemove, Payload: payload(t, RelationRemovePayload{RelationID: "r9"})}}, named: true},
		{name: "a context log it releases", ops: []ChangeSetOp{{Op: OpLogRelease, Payload: payload(t, LogReleasePayload{ProjectID: "a"})}}, want: Audience{OneOf: [][]string{{"a"}}}, file: "a", named: true},
		{name: "a push", from: "a", ops: []ChangeSetOp{about("open")}, want: Audience{OneOf: [][]string{{"a"}}}, file: "a", named: true},
		{name: "an operation that cannot be read", ops: []ChangeSetOp{{Op: OpTermAdd, Payload: []byte(`{"concept_id":7}`)}}, want: Audience{Unknown: true}},
		{name: "many concepts", ops: many, want: Audience{OneOf: [][]string{{"a"}, {"d"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cs := &ChangeSet{WorkspaceID: ws, ID: tc.name, Name: tc.name, CreatedBy: "alice"}
			if tc.from != "" {
				cs.ProposeFromPush(tc.from, "")
			}
			require.NoError(t, store.CreateChangeSet(ctx, cs))
			ops := make([]*ChangeSetOp, 0, len(tc.ops))
			for _, op := range tc.ops {
				op.WorkspaceID, op.ChangesetID = ws, cs.ID
				require.NoError(t, store.AppendOp(ctx, &op))
				ops = append(ops, &op)
			}
			engine := NewEngine(nil, tb, store)
			got, err := engine.AudienceOf(ctx, *cs, ops)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			read, err := engine.Audiences(ctx, ws, []*ChangeSet{cs})
			require.NoError(t, err)
			assert.Equal(t, map[string]Audience{cs.ID: tc.want}, read)

			file, named := got.File("")
			assert.Equal(t, tc.file, file)
			assert.Equal(t, tc.named, named)
		})
	}
}

// A reader needs one project of every limit. An entry filed under a project
// names only a change-set that everybody who may view that project may read.
func TestAudience_IncludesAReaderOfEveryLimit(t *testing.T) {
	views := func(ids ...string) func(string) bool {
		return func(id string) bool { return slices.Contains(ids, id) }
	}
	open, ofA := Audience{}, Audience{OneOf: [][]string{{"a"}}}
	ofBoth := Audience{OneOf: [][]string{{"a", "b"}, {"c"}}}
	assert.True(t, open.Includes(views(), false))
	assert.True(t, ofA.Includes(views("a"), false))
	assert.False(t, ofA.Includes(views("b"), false))
	assert.True(t, ofBoth.Includes(views("b", "c"), false))
	assert.False(t, ofBoth.Includes(views("a", "b"), false))
	assert.False(t, Audience{Unknown: true}.Includes(views("a", "b", "c"), false))
	assert.True(t, Audience{Unknown: true}.Includes(views(), true))

	for _, tc := range []struct {
		a     Audience
		named bool
	}{{open, true}, {ofA, false}, {Audience{OneOf: [][]string{{"b"}}}, true}, {ofBoth, false}} {
		project, named := tc.a.File("b")
		assert.Equal(t, "b", project, "an entry about a project stays there")
		assert.Equal(t, tc.named, named)
	}
}

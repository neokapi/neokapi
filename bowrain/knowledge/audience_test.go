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

// withForeignFields is the payload of a term.add about a concept, with fields
// of the other operations, which a merge does not read.
func withForeignFields(t *testing.T, conceptID string) []byte {
	t.Helper()
	return payload(t, map[string]any{
		"concept_id": conceptID, "term": map[string]string{"text": "gadget", "locale": "en"},
		"concept": limited("gone", "c"), "relation": map[string]string{"source_id": "of-c"}, "relation_id": "r1",
		"properties": limited("", "c").Properties, "project_id": "c",
	})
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
		{name: "a relation that is gone, as its author read it", ops: []ChangeSetOp{{Op: OpRelationRemove, Payload: payload(t, RelationRemovePayload{
			RelationID: "r9", Relation: &termtypes.ConceptRelation{ID: "r9", SourceID: "open", TargetID: "of-c", Note: "a note"},
		})}}, want: Audience{OneOf: [][]string{{"c"}}}, file: "c", named: true},
		{name: "a relation that is gone", ops: []ChangeSetOp{{Op: OpRelationRemove, Payload: payload(t, RelationRemovePayload{RelationID: "r9"})}}, named: true},
		{name: "a context log it releases", ops: []ChangeSetOp{{Op: OpLogRelease, Payload: payload(t, LogReleasePayload{ProjectID: "a"})}}, want: Audience{OneOf: [][]string{{"a"}}}, file: "a", named: true},
		{name: "a push", from: "a", ops: []ChangeSetOp{about("open")}, want: Audience{OneOf: [][]string{{"a"}}}, file: "a", named: true},
		{name: "an operation that cannot be read", ops: []ChangeSetOp{{Op: OpTermAdd, Payload: []byte(`{"concept_id":7}`)}}, want: Audience{Unknown: true}},
		{name: "fields of another operation", ops: []ChangeSetOp{{Op: OpTermAdd, Payload: withForeignFields(t, "of-a")}}, want: Audience{OneOf: [][]string{{"a"}}}, file: "a", named: true},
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

// What a change-set edits is each concept it names as the workspace holds it,
// and as it creates the concept or writes where it applies.
func TestEditsOf(t *testing.T) {
	ctx := t.Context()
	tb := termstest.Memory()
	for _, c := range []termtypes.Concept{limited("open", ""), limited("of-a", "a"), limited("of-c", "c")} {
		_, err := tb.CreateConcept(ctx, c, "")
		require.NoError(t, err)
	}
	require.NoError(t, tb.AddRelation(ctx, termtypes.ConceptRelation{ID: "r1", SourceID: "open", TargetID: "of-c", RelationType: graph.LabelBroader}))
	op := func(kind OpType, v any) []ChangeSetOp { return []ChangeSetOp{{Op: kind, Payload: payload(t, v)}} }
	about := func(id string) TermAddPayload {
		return TermAddPayload{ConceptID: id, Term: term("gadget", "en-US", model.TermApproved)}
	}
	rival := term("gadget", "en-US", model.TermApproved)
	rival.CompetitorTerm = true
	rival.Validity = &graph.Validity{Tags: map[string]string{"market": "dach"}}
	many := op(OpConceptCreate, ConceptCreatePayload{Concept: limited("new", "b")})
	for i := range 2 * manyConcepts {
		many = append(many, op(OpConceptCreate, ConceptCreatePayload{Concept: limited("new-"+strconv.Itoa(i), "")})...)
	}

	type edit struct {
		// at are the edited concepts, as "id" or "id in projects".
		at              []string
		unknown, unread bool
		waiting         string
	}
	type edits []edit
	var sets [][]ChangeSetOp
	want := []edits{}
	for _, tc := range []struct {
		ops  []ChangeSetOp
		want edit
		// more are the edits after the first.
		more edits
	}{
		{ops: op(OpTermAdd, about("of-a")), want: edit{at: []string{"of-a in a"}}},
		{ops: op(OpTermAdd, about("gone")), want: edit{unknown: true}},
		{ops: op(OpTermUpdate, TermUpdatePayload{ConceptID: "of-a", Locale: "en-US", Text: "gadget", Term: rival}), want: edit{at: []string{"of-a in a"}}},
		{ops: op(OpTermRemove, TermRemovePayload{ConceptID: "of-c", Locale: "en-US", Text: "gadget"}), want: edit{at: []string{"of-c in c"}}},
		{ops: op(OpTermRemove, TermRemovePayload{ConceptID: "gone", Locale: "en-US", Text: "gadget"}), want: edit{unknown: true}},
		{ops: op(OpTermStatus, TermStatusPayload{ConceptID: "of-a", Locale: "en-US", Text: "gadget"}), want: edit{at: []string{"of-a in a"}}},
		{ops: op(OpConceptUpdate, ConceptUpdatePayload{ConceptID: "open"}), want: edit{at: []string{"open"}}},
		{ops: op(OpConceptUpdate, ConceptUpdatePayload{ConceptID: "of-a", Properties: limited("", "c").Properties}), want: edit{at: []string{"of-a in a", "of-a in c"}}},
		{ops: op(OpConceptUpdate, json.RawMessage(`{"concept_id":"of-a","properties":{}}`)), want: edit{at: []string{"of-a", "of-a in a"}}},
		{ops: op(OpConceptCreate, ConceptCreatePayload{Concept: limited("new", "b")}), want: edit{at: []string{"new in b"}}},
		{ops: op(OpConceptDelete, ConceptDeletePayload{ConceptID: "of-c"}), want: edit{at: []string{"of-c in c"}}},
		{ops: op(OpRelationAdd, RelationAddPayload{Relation: termtypes.ConceptRelation{ID: "r2", SourceID: "open", TargetID: "of-a"}}), want: edit{at: []string{"of-a in a", "open"}}},
		{ops: op(OpRelationRemove, RelationRemovePayload{RelationID: "r1"}), want: edit{at: []string{"of-c in c", "open"}}},
		{ops: op(OpRelationRemove, RelationRemovePayload{RelationID: "r9"}), want: edit{unknown: true}},
		// What an author says of a relation adds to what the workspace holds.
		{
			ops:  op(OpRelationRemove, RelationRemovePayload{RelationID: "r1", Relation: &termtypes.ConceptRelation{ID: "r1", SourceID: "open", TargetID: "of-a"}}),
			want: edit{at: []string{"of-a in a", "of-c in c", "open"}},
		},
		{ops: op(OpLogRelease, LogReleasePayload{ProjectID: "a", Ops: []string{"op1", "op2"}, Digest: "d"}), want: edit{waiting: "op1 of a"}, more: edits{{waiting: "op2 of a"}}},
		{ops: []ChangeSetOp{{Op: OpTermAdd, Payload: []byte(`{"concept_id":7}`)}}, want: edit{unread: true}},
		{ops: []ChangeSetOp{{Op: "term.move", Payload: []byte(`{"concept_id":"of-a"}`)}}, want: edit{unread: true}},
		// An edit of a concept that another edit creates knows it.
		{
			ops:  slices.Concat(op(OpTermAdd, about("made")), op(OpConceptCreate, ConceptCreatePayload{Concept: limited("made", "b")}), op(OpTermAdd, about("of-c"))),
			want: edit{at: []string{"made in b"}}, more: edits{{at: []string{"made in b"}}, {at: []string{"of-c in c"}}},
		},
		// A field that the merge does not read for the type has no part in it.
		{ops: op(OpTermAdd, json.RawMessage(withForeignFields(t, "of-a"))), want: edit{at: []string{"of-a in a"}}},
		{ops: op(OpTermAdd, json.RawMessage(withForeignFields(t, "gone"))), want: edit{unknown: true}},
	} {
		sets, want = append(sets, tc.ops), append(want, append(edits{tc.want}, tc.more...))
	}
	read := func(all ...[]ChangeSetOp) []edits {
		t.Helper()
		got, err := NewEngine(nil, tb, nil).EditsOf(ctx, all...)
		require.NoError(t, err)
		out := make([]edits, len(got))
		for i, set := range got {
			for _, e := range set {
				read := edit{unknown: e.Unknown, unread: e.Unread}
				if e.Waiting != "" {
					read.waiting = e.Waiting + " of " + e.Project
				}
				for _, c := range e.Concepts {
					at := c.ID
					if projects := platstore.ConceptProjects(c); len(projects) > 0 {
						at += " in " + projects[0]
					}
					read.at = append(read.at, at)
				}
				slices.Sort(read.at)
				out[i] = append(out[i], read)
			}
		}
		return out
	}
	assert.Equal(t, want, read(sets...))
	assert.Equal(t, want, read(append(slices.Clone(sets), many)...)[:len(sets)], "from one read of all the concepts")

	assert.Empty(t, read(nil)[0])

	none, err := NewEngine(nil, nil, nil).EditsOf(ctx, op(OpTermAdd, about("of-a")))
	require.NoError(t, err)
	assert.True(t, none[0][0].Unknown, "without a terms store no concept is found")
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

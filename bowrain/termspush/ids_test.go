package termspush

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/terms/termstest"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms/termtypes"
)

func createOf(id, definition, text, status string) apiclient.CreateConceptParams {
	return apiclient.CreateConceptParams{
		ID: id, Domain: "ui", Definition: definition,
		Terms: []apiclient.TermInfo{{Text: text, Locale: "en", Status: status}},
	}
}

func conceptOf(id, definition, text string, status model.TermStatus) termtypes.Concept {
	return termtypes.Concept{ID: id, Domain: "ui", Definition: definition,
		Terms: []termtypes.Term{{Text: text, Locale: "en", Status: status}}}
}

func creates(cs ...apiclient.CreateConceptParams) *apiclient.TermsEdits {
	return &apiclient.TermsEdits{Creates: cs}
}

// The same create sent twice is one concept, and the second one writes
// nothing.
func TestApply_ACreateTheWorkspaceHoldsIsSkipped(t *testing.T) {
	st := termstest.Memory()
	ctx := t.Context()
	edits := creates(createOf("c-save", "Keep the work.", "Save", "approved"))

	res, err := Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, edits)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Outcome.ConceptsApplied)
	assert.True(t, res.Outcome.KeepsIDs)
	_, rev, ok, err := st.GetConceptAt(ctx, "c-save")
	require.NoError(t, err)
	require.True(t, ok, "the concept keeps the id the push named")

	res, err = Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, edits)
	require.NoError(t, err)
	assert.Zero(t, res.Outcome.ConceptsApplied)
	assert.Empty(t, res.Events)
	_, again, _, err := st.GetConceptAt(ctx, "c-save")
	require.NoError(t, err)
	assert.Equal(t, rev, again)
}

// An id comes from a client, so it reaches only the workspace the push is
// for. Another workspace's concept under the same id is neither matched, nor
// changed, nor mentioned.
func TestApply_AnIDReachesOnlyItsOwnWorkspace(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()
	ours, err := sqlterms.NewPostgresStoreFromDB(db, "ours")
	require.NoError(t, err)
	theirs, err := sqlterms.NewPostgresStoreFromDB(db, "theirs")
	require.NoError(t, err)
	for _, c := range []termtypes.Concept{
		conceptOf("c-shared", "Their definition.", "Secret name", model.TermForbidden),
		conceptOf("c-other", "Another of theirs.", "Other", model.TermApproved),
	} {
		require.NoError(t, theirs.AddConcept(ctx, c))
	}
	require.NoError(t, theirs.AddRelation(ctx, termtypes.ConceptRelation{
		ID: "r-shared", SourceID: "c-shared", TargetID: "c-other", RelationType: graph.LabelReplacedBy,
	}))
	before, err := theirs.Revision(ctx)
	require.NoError(t, err)

	edits := creates(createOf("c-shared", "Our definition.", "Save", "approved"), createOf("c-mine", "", "Mine", "approved"))
	edits.RelationAdds = []apiclient.RelationEdit{{SourceID: "c-shared", Relation: apiclient.AddRelationParams{
		ID: "r-shared", TargetID: "c-mine", RelationType: graph.LabelRelated,
	}}}
	res, err := Apply(ctx, Stores{Terms: ours}, Params{WorkspaceID: "ours"}, edits)
	require.NoError(t, err, "the answer is the one an unused id gets")
	assert.Equal(t, 2, res.Outcome.ConceptsApplied)
	assert.Equal(t, 1, res.Outcome.RelationsApplied)

	got, ok, err := ours.GetConcept(ctx, "c-shared")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "Our definition.", got.Definition)
	after, err := theirs.Revision(ctx)
	require.NoError(t, err)
	assert.Equal(t, before, after, "the other workspace's terms are not written")

	// A relation to a concept only the other workspace holds is refused as
	// one that names nothing.
	dangling := func(target string) string {
		_, err := Apply(ctx, Stores{Terms: ours}, Params{WorkspaceID: "ours"}, &apiclient.TermsEdits{RelationAdds: []apiclient.RelationEdit{{
			SourceID: "c-mine", Relation: apiclient.AddRelationParams{ID: "r-new", TargetID: target, RelationType: graph.LabelRelated},
		}}})
		require.Error(t, err)
		return strings.ReplaceAll(err.Error(), target, "ID")
	}
	assert.Equal(t, dangling("c-nowhere"), dangling("c-other"))
}

// A create under an id the workspace holds is an edit, and an edit that makes
// a governed change is refused.
func TestApply_ACreateUnderAKnownIDIsAnEdit(t *testing.T) {
	for _, tc := range []struct {
		name     string
		held     termtypes.Concept
		create   apiclient.CreateConceptParams
		governed bool
	}{
		{
			name:   "an ordinary difference is edited",
			held:   conceptOf("c", "Before.", "Save", model.TermApproved),
			create: createOf("c", "After.", "Save", "approved"),
		},
		{
			name:     "a ban is not lifted",
			held:     conceptOf("c", "", "Click here", model.TermForbidden),
			create:   createOf("c", "", "Click here", "approved"),
			governed: true,
		},
		{
			name:     "a forbidden term is not removed",
			held:     conceptOf("c", "", "Click here", model.TermForbidden),
			create:   createOf("c", "", "Select", "approved"),
			governed: true,
		},
		{
			name:     "a preferred term is not removed",
			held:     conceptOf("c", "", "Select", model.TermPreferred),
			create:   createOf("c", "", "Click", "approved"),
			governed: true,
		},
		{
			name:     "a term is not banned",
			held:     conceptOf("c", "", "Click here", model.TermApproved),
			create:   createOf("c", "", "Click here", "forbidden"),
			governed: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := termstest.Memory()
			ctx := t.Context()
			require.NoError(t, st.AddConcept(ctx, tc.held))
			before, _, _, err := st.GetConceptAt(ctx, "c")
			require.NoError(t, err)

			res, err := Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, creates(tc.create))
			got, _, _, gerr := st.GetConceptAt(ctx, "c")
			require.NoError(t, gerr)
			if tc.governed {
				require.ErrorIs(t, err, ErrGoverned)
				assert.Equal(t, before, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 1, res.Outcome.ConceptsApplied)
			assert.Equal(t, tc.create.Definition, got.Definition)
		})
	}
}

// Do-not-translate is governed. A create says nothing about it, so a concept
// that carries the flag keeps it.
func TestApply_ACreateUnderAKnownIDKeepsDoNotTranslate(t *testing.T) {
	st := termstest.Memory()
	ctx := t.Context()
	held := conceptOf("c", "Before.", "kapi", model.TermApproved)
	held.DoNotTranslate = true
	require.NoError(t, st.AddConcept(ctx, held))
	_, err := Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, creates(createOf("c", "After.", "kapi", "approved")))
	require.NoError(t, err)
	got, _, _, err := st.GetConceptAt(ctx, "c")
	require.NoError(t, err)
	assert.Equal(t, "After.", got.Definition)
	assert.True(t, got.DoNotTranslate)
}

// The commit handler checks a create limited to one project against the
// pusher's rights in that project alone, so such a create edits nothing that
// applies further.
func TestApply_AProjectsCreateEditsOnlyItsOwnConcept(t *testing.T) {
	for _, tc := range []struct {
		name    string
		limit   []string
		refused bool
	}{
		{"a workspace concept", nil, true},
		{"another project's concept", []string{"proj-b"}, true},
		{"a concept of both projects", []string{"proj-a", "proj-b"}, true},
		{"the project's concept", []string{"proj-a"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := termstest.Memory()
			ctx := t.Context()
			held := conceptOf("c", "Before.", "Save", model.TermApproved)
			termscope.Limit(&held, tc.limit...)
			require.NoError(t, st.AddConcept(ctx, held))
			c := createOf("c", "After.", "Save", "approved")
			c.ProjectID = "proj-a"
			_, err := Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, creates(c))
			got, _, _, gerr := st.GetConceptAt(ctx, "c")
			require.NoError(t, gerr)
			if tc.refused {
				require.Error(t, err)
				assert.Equal(t, "Before.", got.Definition)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "After.", got.Definition)
		})
	}
}

// A create with no id takes the id of the concept the push's ledger carries
// only when the two are equal in everything the create says.
func TestApply_ACreateWithNoIDMatchesTheWholeCarriedConcept(t *testing.T) {
	st := termstest.Memory()
	ctx := t.Context()
	imported := conceptOf("c-bank-money", "Holds money.", "bank", model.TermApproved)
	imported.Source, imported.Advisory = termtypes.TermSourceBrandVocabulary, true
	carried := Carried{Concepts: map[string]termtypes.Concept{
		"c-bank-money": imported,
		"c-bank-river": conceptOf("c-bank-river", "The side of a river.", "bank", model.TermApproved),
	}}
	res, err := Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws", Carried: carried}, creates(
		createOf("", "The side of a river.", "bank", "approved"),
		createOf("", "Holds money.", "bank", "approved"),
		createOf("", "A row of switches.", "bank", "approved"),
	))
	require.NoError(t, err)
	assert.Equal(t, 3, res.Outcome.ConceptsApplied)
	all, err := st.Concepts(ctx)
	require.NoError(t, err)
	got := map[string]termtypes.Concept{}
	for _, c := range all {
		got[c.Definition] = c
	}
	require.Len(t, got, 3, "one spelling under three definitions is three concepts")
	assert.Equal(t, "c-bank-river", got["The side of a river."].ID)
	assert.Equal(t, "c-bank-money", got["Holds money."].ID)
	assert.True(t, got["Holds money."].Advisory, "the fields a create cannot name survive")
	assert.NotContains(t, []string{"", "c-bank-river", "c-bank-money"}, got["A row of switches."].ID)
}

// What the ledger says about where a concept applies does not widen a create
// the commit handler checked for one project.
func TestApply_ACarriedConceptAppliesWhereTheCreateSays(t *testing.T) {
	st := termstest.Memory()
	ctx := t.Context()
	carried := conceptOf("c", "Keep the work.", "Save", model.TermApproved)
	termscope.Limit(&carried, "proj-b")
	carried.ProjectID = "proj-a"
	c := createOf("c", "Keep the work.", "Save", "approved")
	c.ProjectID = "proj-a"
	_, err := Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws", Carried: Carried{Concepts: map[string]termtypes.Concept{"c": carried}}}, creates(c))
	require.NoError(t, err)
	got, _, _, err := st.GetConceptAt(ctx, "c")
	require.NoError(t, err)
	assert.Equal(t, []string{"proj-a"}, termscope.Projects(got))
}

func TestApply_RelationsKeepTheirIDs(t *testing.T) {
	st := termstest.Memory()
	ctx := t.Context()
	for _, id := range []string{"a", "b"} {
		require.NoError(t, st.AddConcept(ctx, conceptOf(id, "", id, model.TermApproved)))
	}
	require.NoError(t, st.AddRelation(ctx, termtypes.ConceptRelation{ID: "r-governed", SourceID: "a", TargetID: "b", RelationType: graph.LabelReplacedBy}))
	add := func(id, note string) *apiclient.TermsEdits {
		return &apiclient.TermsEdits{RelationAdds: []apiclient.RelationEdit{{SourceID: "a", Relation: apiclient.AddRelationParams{
			ID: id, TargetID: "b", RelationType: graph.LabelRelated, Note: note,
		}}}}
	}
	count := func() int {
		rels, err := st.ListRelations(ctx, nil)
		require.NoError(t, err)
		return len(rels)
	}
	res, err := Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, add("r-1", "n"))
	require.NoError(t, err)
	assert.Equal(t, 1, res.Outcome.RelationsApplied)
	res, err = Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, add("r-1", "n"))
	require.NoError(t, err)
	assert.Zero(t, res.Outcome.RelationsApplied, "the workspace holds it already")
	assert.Equal(t, 2, count())

	// An add with no id takes the carried relation's.
	carried := Carried{Relations: map[string]termtypes.ConceptRelation{"r-2": {ID: "r-2", SourceID: "a", TargetID: "b", RelationType: graph.LabelRelated, Note: "two"}}}
	_, err = Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws", Carried: carried}, add("", "two"))
	require.NoError(t, err)
	rels, err := st.ListRelations(ctx, nil)
	require.NoError(t, err)
	var ids []string
	for _, r := range rels {
		ids = append(ids, r.ID)
	}
	assert.ElementsMatch(t, []string{"r-governed", "r-1", "r-2"}, ids)

	_, err = Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, add("r-governed", ""))
	require.ErrorIs(t, err, ErrGoverned, "an ordinary add does not replace a REPLACED_BY relation")
}

func TestValidate_IDs(t *testing.T) {
	for _, tc := range []struct {
		id string
		ok bool
	}{
		{"", true},
		{"c-save", true},
		{"term:en:basket-ful", true},
		{"term:nb:blåbær", true},
		{"two words", true},
		{" c", false},
		{"c\n", false},
		{"c\x00d", false},
		{"c\u202ed", false},
		{string([]byte{0xff, 'c'}), false},
		{strings.Repeat("c", maxIDLength), true},
		{strings.Repeat("c", maxIDLength+1), false},
	} {
		concept := Validate(creates(createOf(tc.id, "", "Save", "approved")))
		relation := Validate(&apiclient.TermsEdits{RelationAdds: []apiclient.RelationEdit{{SourceID: "a", Relation: apiclient.AddRelationParams{
			ID: tc.id, TargetID: "b", RelationType: graph.LabelRelated,
		}}}})
		if tc.ok {
			require.NoError(t, concept, "%q", tc.id)
			require.NoError(t, relation, "%q", tc.id)
			continue
		}
		require.ErrorContains(t, concept, "malformed id", "%q", tc.id)
		require.ErrorContains(t, relation, "malformed id", "%q", tc.id)
	}
}

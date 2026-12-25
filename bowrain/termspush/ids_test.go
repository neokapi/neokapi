package termspush

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/terms/termstest"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/termsinput"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms"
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

// What waits for a review is read once the direct edits of the push are made, so
// the reviewer is shown what it changes in the terms the push leaves.
func TestApply_ReadsWhatWaitsAfterTheDirectEdits(t *testing.T) {
	ctx := t.Context()
	st := termstest.Memory()
	var held bool
	_, err := Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws", Release: func(ctx context.Context) (*knowledge.LogReleasePayload, error) {
		var err error
		_, held, err = st.GetConcept(ctx, "c-quay")
		return nil, err
	}}, creates(createOf("c-quay", "", "quay", "approved")))
	require.NoError(t, err)
	assert.True(t, held)
}

// An id comes from a client, so it reaches only the workspace the push is
// for. Another workspace's concept under the same id is neither matched, nor
// changed, nor mentioned.
func TestApply_AnIDReachesOnlyItsOwnWorkspace(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()
	ours, err := sqlterms.NewPostgresStoreFromDB(db, storekeytest.Key(t, "ours"))
	require.NoError(t, err)
	theirs, err := sqlterms.NewPostgresStoreFromDB(db, storekeytest.Key(t, "theirs"))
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

// A create under an id the workspace holds adds what the concept lacks. It
// takes nothing out and replaces nothing: the push knows of no concept there,
// so its author has to see it first.
func TestApply_ACreateUnderAKnownIDAddsToTheConcept(t *testing.T) {
	approved, forbidden := model.TermApproved, model.TermForbidden
	for _, tc := range []struct {
		name    string
		held    termtypes.Concept
		create  apiclient.CreateConceptParams
		terms   []string
		refused string
	}{
		{"a definition it lacks", conceptOf("c", "", "Save", approved), createOf("c", "After.", "Save", "approved"), []string{"Save"}, ""},
		{"another definition", conceptOf("c", "Before.", "Save", approved), createOf("c", "After.", "Save", "approved"), nil, "pull, then choose a version"},
		{"a ban is not lifted", conceptOf("c", "", "Click here", forbidden), createOf("c", "", "Click here", "approved"), nil, "pull, then choose a version"},
		{"a term beside a forbidden one", conceptOf("c", "", "Click here", forbidden), createOf("c", "", "Select", "approved"), []string{"Click here", "Select"}, ""},
		{"a term beside a preferred one", conceptOf("c", "", "Select", model.TermPreferred), createOf("c", "", "Click", "approved"), []string{"Select", "Click"}, ""},
		{"a term is not banned", conceptOf("c", "", "Click here", approved), createOf("c", "", "Click here", "forbidden"), nil, ErrGoverned.Error()},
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
			if tc.refused != "" {
				require.ErrorContains(t, err, tc.refused)
				assert.Equal(t, before, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 1, res.Outcome.ConceptsApplied)
			assert.Equal(t, tc.create.Definition, got.Definition)
			var texts []string
			for _, term := range got.Terms {
				texts = append(texts, term.Text)
			}
			assert.Equal(t, tc.terms, texts)
		})
	}
}

// Do-not-translate is governed. A create says nothing about it, so a concept
// that carries the flag keeps it.
func TestApply_ACreateUnderAKnownIDKeepsDoNotTranslate(t *testing.T) {
	st := termstest.Memory()
	ctx := t.Context()
	held := conceptOf("c", "", "kapi", model.TermApproved)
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
			held := conceptOf("c", "", "Save", model.TermApproved)
			termscope.Limit(&held, tc.limit...)
			require.NoError(t, st.AddConcept(ctx, held))
			c := createOf("c", "After.", "Save", "approved")
			c.ProjectID = "proj-a"
			_, err := Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, creates(c))
			got, _, _, gerr := st.GetConceptAt(ctx, "c")
			require.NoError(t, gerr)
			if tc.refused {
				require.Error(t, err)
				assert.Empty(t, got.Definition)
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

	remove := func(id string) error {
		_, err := Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, &apiclient.TermsEdits{RelationRemoves: []apiclient.RelationRemoval{{SourceID: "a", RelationID: id}}})
		return err
	}
	require.ErrorIs(t, remove("r-governed"), ErrGoverned, "removing a REPLACED_BY relation takes a rule out of force")
	require.NoError(t, remove("r-1"))
	require.NoError(t, remove("r-gone"), "somebody else removed it")
	assert.Equal(t, 2, count())

	// What the push's log removes and the workspace still holds waits there.
	carried = Carried{Removed: map[string]bool{"r-governed": true, "r-2": true}}
	res, err = Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws", Carried: carried}, &apiclient.TermsEdits{RelationRemoves: []apiclient.RelationRemoval{
		{SourceID: "a", RelationID: "r-governed"}, {SourceID: "a", RelationID: "r-2"},
	}})
	require.NoError(t, err)
	assert.Equal(t, []string{"r-2"}, res.Outcome.Suggested)
	assert.Zero(t, res.Outcome.RelationsApplied)
	assert.Equal(t, 2, count())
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

// Pilots keep copies of terms under reserved ids, which the reads that list
// terms leave out. No field of a push names one.
func TestValidate_ReservedIDs(t *testing.T) {
	const pilot = terms.ShadowIDPrefix + "p:c-save"
	relation := func(id, source, target string) *apiclient.TermsEdits {
		return &apiclient.TermsEdits{RelationAdds: []apiclient.RelationEdit{{SourceID: source, Relation: apiclient.AddRelationParams{
			ID: id, TargetID: target, RelationType: graph.LabelRelated,
		}}}}
	}
	propose := func(op, payload string) *apiclient.TermsEdits {
		return &apiclient.TermsEdits{Proposal: &apiclient.TermsProposal{Ops: []apiclient.ChangeSetOpInput{{Op: op, Payload: json.RawMessage(payload)}}}}
	}
	for name, edits := range map[string]*apiclient.TermsEdits{
		"a create":            creates(createOf(pilot, "", "Save", "approved")),
		"an update":           {Updates: []apiclient.ConceptEdit{{ConceptID: pilot}}},
		"a relation's id":     relation(pilot, "a", "b"),
		"a relation's source": relation("r", pilot, "b"),
		"a relation's target": relation("r", "a", pilot),
		"a removal":           {RelationRemoves: []apiclient.RelationRemoval{{SourceID: "a", RelationID: pilot}}},
		"a removal's source":  {RelationRemoves: []apiclient.RelationRemoval{{SourceID: pilot, RelationID: "r"}}},
		"a proposed create":   propose("concept.create", `{"concept":{"id":"`+pilot+`"}}`),
		"a proposed delete":   propose("concept.delete", `{"concept_id":"`+pilot+`"}`),
		"a proposed relation": propose("relation.add", `{"relation":{"id":"r","source_id":"a","target_id":"`+pilot+`","relation_type":"REPLACED_BY"}}`),
		"a proposed removal":  propose("relation.remove", `{"relation_id":"`+pilot+`"}`),
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, Validate(edits), termsinput.ErrReservedID)
			_, err := Apply(t.Context(), Stores{Terms: termstest.Memory()}, Params{WorkspaceID: "ws"}, edits)
			require.ErrorIs(t, err, termsinput.ErrReservedID)
		})
	}
}

// A pilot's relation stays as the pilot left it, and the writer's lookup sees
// it although no list does.
func TestApply_APilotsRelationIsNotReplaced(t *testing.T) {
	ctx := t.Context()
	pg, err := sqlterms.NewPostgresStoreFromDB(pgtest.NewTestDB(t), storekeytest.Key(t, "ws"))
	require.NoError(t, err)
	for name, st := range map[string]sqlterms.Store{"memory": termstest.Memory(), "postgres": pg} {
		t.Run(name, func(t *testing.T) {
			held := termtypes.ConceptRelation{ID: terms.ShadowIDPrefix + "p:r", SourceID: "a", TargetID: "b", RelationType: graph.LabelReplacedBy, Note: "the pilot's"}
			for _, id := range []string{"a", "b"} {
				require.NoError(t, st.AddConcept(ctx, conceptOf(id, "", id, model.TermApproved)))
			}
			require.NoError(t, st.AddRelation(ctx, held))
			listed, err := st.ListRelations(ctx, nil)
			require.NoError(t, err)
			require.Empty(t, listed)

			_, err = Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, &apiclient.TermsEdits{RelationAdds: []apiclient.RelationEdit{{
				SourceID: "a", Relation: apiclient.AddRelationParams{ID: held.ID, TargetID: "b", RelationType: graph.LabelRelated},
			}}})
			require.ErrorIs(t, err, termsinput.ErrReservedID)
			got, ok, err := st.GetRelation(ctx, held.ID)
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, graph.LabelReplacedBy, got.RelationType)
			assert.Equal(t, "the pilot's", got.Note)
		})
	}
}

// lateInUTC is in year 9999 where it was written and in year 10000 in UTC, so
// it reads from JSON and cannot be written back in UTC.
func lateInUTC(t *testing.T) *time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, "9999-12-31T23:00:00-05:00")
	require.NoError(t, err)
	_, err = json.Marshal(at.UTC())
	require.Error(t, err)
	return &at
}

func TestValidate_DatesOutOfRange(t *testing.T) {
	day := func(s string) *time.Time {
		at, err := time.Parse(time.RFC3339, s)
		require.NoError(t, err)
		return &at
	}
	for name, tc := range map[string]struct {
		at *time.Time
		ok bool
	}{
		"past the range in UTC only":   {lateInUTC(t), false},
		"before the range in UTC only": {day("0001-01-01T01:00:00+05:00"), false},
		"year 9999":                    {day("9999-01-01T00:00:00Z"), false},
		"year 9998":                    {day("9998-12-31T23:59:59Z"), true},
		"year 1":                       {day("0001-01-01T00:00:00Z"), true},
	} {
		t.Run(name, func(t *testing.T) {
			v := &graph.Validity{ValidTo: tc.at}
			rel := Validate(&apiclient.TermsEdits{RelationAdds: []apiclient.RelationEdit{{SourceID: "a", Relation: apiclient.AddRelationParams{TargetID: "b", RelationType: graph.LabelRelated, Validity: v}}}})
			c := createOf("c", "", "Save", "approved")
			c.Terms[0].Validity = v
			create := Validate(creates(c))
			if tc.ok {
				require.NoError(t, rel)
				require.NoError(t, create)
				return
			}
			require.ErrorIs(t, rel, termsinput.ErrDate)
			require.ErrorIs(t, create, termsinput.ErrDate)
		})
	}
}

// A relation stored with such a date, or carried by the ledger with one, is an
// error of the push that names it.
func TestApply_AStoredDateOutOfRangeFailsOnlyThePush(t *testing.T) {
	ctx := t.Context()
	st := termstest.Memory()
	for _, id := range []string{"a", "b"} {
		require.NoError(t, st.AddConcept(ctx, conceptOf(id, "", id, model.TermApproved)))
	}
	late := termtypes.ConceptRelation{ID: "r-late", SourceID: "a", TargetID: "b", RelationType: graph.LabelRelated, Validity: &graph.Validity{ValidTo: lateInUTC(t)}}
	require.NoError(t, st.AddRelation(ctx, late))
	add := func(id string) *apiclient.TermsEdits {
		return &apiclient.TermsEdits{RelationAdds: []apiclient.RelationEdit{{SourceID: "a", Relation: apiclient.AddRelationParams{ID: id, TargetID: "b", RelationType: graph.LabelRelated}}}}
	}
	_, err := Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, add("r-late"))
	require.ErrorContains(t, err, "compare relation r-late")
	_, err = Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws", Carried: Carried{Relations: map[string]termtypes.ConceptRelation{"r-late": late}}}, add(""))
	require.ErrorContains(t, err, "compare relation r-late")
	_, err = Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, add("r-other"))
	require.NoError(t, err, "an edit of something else lands")
}

// PostgreSQL gives a date back in another zone and to the microsecond. The
// relation is still the one the push named.
func TestApply_ARelationsDatesCompareAsInstants(t *testing.T) {
	ctx := t.Context()
	st, err := sqlterms.NewPostgresStoreFromDB(pgtest.NewTestDB(t), storekeytest.Key(t, "ws"))
	require.NoError(t, err)
	for _, id := range []string{"a", "b"} {
		require.NoError(t, st.AddConcept(ctx, conceptOf(id, "", id, model.TermApproved)))
	}
	from := time.Date(2026, 3, 1, 9, 0, 0, 123456789, time.FixedZone("", 5*3600))
	edits := &apiclient.TermsEdits{RelationAdds: []apiclient.RelationEdit{{SourceID: "a", Relation: apiclient.AddRelationParams{
		ID: "r", TargetID: "b", RelationType: graph.LabelRelated, Validity: &graph.Validity{ValidFrom: &from},
	}}}}
	for _, want := range []int{1, 0} {
		res, err := Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, edits)
		require.NoError(t, err)
		assert.Equal(t, want, res.Outcome.RelationsApplied)
	}
}

// A create can leave out that a term is a rival's name. The ledger's copy of the
// concept says so, and waits for review.
func TestApply_ACarriedGovernedConceptIsNotCreated(t *testing.T) {
	st := termstest.Memory()
	carried := conceptOf("c-new", "", "Backup+", model.TermApproved)
	carried.Terms[0].CompetitorTerm = true
	_, err := Apply(t.Context(), Stores{Terms: st}, Params{WorkspaceID: "ws", Carried: Carried{Concepts: map[string]termtypes.Concept{"c-new": carried}}},
		creates(createOf("c-new", "", "Backup+", "approved")))
	require.ErrorIs(t, err, ErrGoverned)
	_, held, err := st.GetConcept(t.Context(), "c-new")
	require.NoError(t, err)
	assert.False(t, held)
}

package commands

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The same translation needs review on a new concept and on one pulled from
// the workspace. In either case, the push must leave the direct edits empty.
func TestPushProposesNewGovernedTerms(t *testing.T) {
	source := termtypes.Term{Text: "warning", Locale: "en", Status: model.TermApproved}
	pulled := []termtypes.Concept{{ID: "c1", Terms: []termtypes.Term{source}}}
	for _, status := range []model.TermStatus{model.TermPreferred, model.TermForbidden} {
		t.Run(string(status), func(t *testing.T) {
			translation := termtypes.Term{Text: "Warnung", Locale: "de", Status: status}
			local := []termtypes.Concept{{ID: "c1", Terms: []termtypes.Term{source, translation}}}
			create := planOf(t, local, nil, buildBaseline(nil, nil))
			assert.Empty(t, create.creates)
			require.Len(t, create.governed, 1)
			assert.Equal(t, opConceptCreate, create.governed[0].Op)

			add := planOf(t, local, nil, buildBaseline(pulled, nil))
			assert.Empty(t, add.updates)
			require.Len(t, add.governed, 1)
			assert.Equal(t, opTermAdd, add.governed[0].Op)

			remove := planOf(t, pulled, nil, buildBaseline(local, nil))
			assert.Empty(t, remove.updates)
			require.Len(t, remove.governed, 1)
			assert.Equal(t, opTermRemove, remove.governed[0].Op)
			var payload termRemovePayload
			require.NoError(t, json.Unmarshal(remove.governed[0].Payload, &payload))
			assert.Equal(t, string(status), payload.From)
		})
	}
}

// A change to a pulled REPLACED_BY relation is proposed with the content it
// replaces. A change to any other relation is not sent, and neither is one to
// a relation whose baseline an earlier release wrote.
func TestBuildPushPlan_ARelationEditNamesWhatItReplaces(t *testing.T) {
	from := time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.UTC)
	stored := from.Truncate(time.Microsecond).In(time.FixedZone("", 3600))
	relation := func(kind, note string, at *time.Time) termtypes.ConceptRelation {
		return termtypes.ConceptRelation{ID: "r", SourceID: "a", TargetID: "b", RelationType: kind, Note: note, Validity: &graph.Validity{ValidFrom: at}}
	}
	for _, tc := range []struct {
		name        string
		held, local termtypes.ConceptRelation
		proposed    bool
	}{
		{"a note", relation(graph.LabelReplacedBy, "old", nil), relation(graph.LabelReplacedBy, "new", nil), true},
		{"a window", relation(graph.LabelReplacedBy, "", nil), relation(graph.LabelReplacedBy, "", &from), true},
		{"to replaced by", relation(graph.LabelRelated, "", nil), relation(graph.LabelReplacedBy, "", nil), true},
		{"from replaced by", relation(graph.LabelReplacedBy, "", nil), relation(graph.LabelRelated, "", nil), true},
		{"unchanged", relation(graph.LabelReplacedBy, "", &stored), relation(graph.LabelReplacedBy, "", &from), false},
		{"another type", relation(graph.LabelRelated, "old", nil), relation(graph.LabelRelated, "new", nil), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := buildBaseline(nil, []termtypes.ConceptRelation{tc.held})
			plan := planOf(t, nil, []termtypes.ConceptRelation{tc.local}, base)
			assert.Empty(t, plan.relAdds)
			assert.Empty(t, plan.relRemoves)
			if !tc.proposed {
				assert.Empty(t, plan.governed)
				return
			}
			require.Len(t, plan.governed, 1)
			var p relationAddPayload
			require.NoError(t, json.Unmarshal(plan.governed[0].Payload, &p))
			assert.True(t, sameRelation(tc.local, p.Relation))
			require.NotNil(t, p.Replaces)
			assert.True(t, sameRelation(tc.held, *p.Replaces))

			old := base.Relations["r"]
			old.Pulled = nil
			base.Relations["r"] = old
			assert.Empty(t, planOf(t, nil, []termtypes.ConceptRelation{tc.local}, base).governed)
		})
	}
}

// Removing a pulled REPLACED_BY relation is proposed, and the proposal names
// the relation. Any other relation is removed directly.
func TestBuildPushPlan_RemovingAReplacementIsProposed(t *testing.T) {
	relation := func(id, kind string) termtypes.ConceptRelation {
		return termtypes.ConceptRelation{ID: id, SourceID: "a", TargetID: "b", RelationType: kind, Note: "old"}
	}
	replaced := relation("r-1", graph.LabelReplacedBy)
	base := buildBaseline(nil, []termtypes.ConceptRelation{replaced, relation("r-2", graph.LabelRelated)})
	plan := planOf(t, nil, nil, base)
	require.Len(t, plan.relRemoves, 1)
	assert.Equal(t, "r-2", plan.relRemoves[0].relationID)
	require.Len(t, plan.governed, 1)
	assert.Equal(t, opRelationRemove, plan.governed[0].Op)
	var p relationRemovePayload
	require.NoError(t, json.Unmarshal(plan.governed[0].Payload, &p))
	assert.Equal(t, "r-1", p.RelationID)
	require.NotNil(t, p.Relation)
	assert.True(t, sameRelation(replaced, *p.Relation))
}

func planOf(t *testing.T, local []termtypes.Concept, rels []termtypes.ConceptRelation, base *bproject.ConceptBaseline) pushPlan {
	t.Helper()
	plan, err := buildPushPlan(local, rels, base)
	require.NoError(t, err)
	return plan
}

// An edit says what the project changed since it pulled, so the workspace
// keeps what somebody else changed in the same concept meanwhile.
func TestBuildPushPlan_AnEditNamesWhatItChanges(t *testing.T) {
	from := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	pulled := termtypes.Concept{ID: "c", Domain: "storage", Definition: "Keeps it.", Terms: []termtypes.Term{
		{Text: "save", Locale: "en", Status: model.TermApproved, CompetitorTerm: true, Validity: &graph.Validity{ValidFrom: &from}},
		{Text: "sichern", Locale: "de", Status: model.TermApproved},
	}}
	base := buildBaseline([]termtypes.Concept{pulled}, nil)
	assert.Empty(t, planOf(t, []termtypes.Concept{pulled}, nil, base).updates)

	local := pulled
	local.Definition = "Keeps your work."
	local.Terms = []termtypes.Term{pulled.Terms[0], {Text: "sichern", Locale: "de", Status: model.TermApproved, Note: "short"}}
	plan := planOf(t, []termtypes.Concept{local}, nil, base)
	require.Len(t, plan.updates, 1)
	meanwhile := pulled
	meanwhile.Domain = "files"
	merged, merge, err := venue.MergeConcept(meanwhile, plan.edits("", "", "").Updates[0].Changes)
	require.NoError(t, err)
	assert.Empty(t, merge.Conflicts)
	assert.Equal(t, []string{"files", "Keeps your work.", "short"}, []string{merged.Domain, merged.Definition, merged.Terms[1].Note})
	assert.True(t, merged.Terms[0].CompetitorTerm)
}

// Where or when a term applies, and that it is a rival's name, are not changed by
// a direct edit. A rival's name comes and goes in the proposal, and the context
// ledger carries the rest.
func TestBuildPushPlan_WhereATermAppliesIsNoDirectEdit(t *testing.T) {
	from := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	term := func(text string, edits ...func(*termtypes.Term)) termtypes.Term {
		out := termtypes.Term{Text: text, Locale: "en", Status: model.TermApproved}
		for _, edit := range edits {
			edit(&out)
		}
		return out
	}
	dated := func(t *termtypes.Term) { t.Validity = &graph.Validity{ValidFrom: &from} }
	rival := func(t *termtypes.Term) { t.CompetitorTerm = true }
	noted := func(t *termtypes.Term) { t.Note = "in menus" }
	preferred := func(t *termtypes.Term) { t.Status = model.TermPreferred }
	forbidden := func(t *termtypes.Term) { t.Status = model.TermForbidden }
	forms := func(forms ...string) func(*termtypes.Term) { return func(t *termtypes.Term) { t.Forms = forms } }
	for _, tc := range []struct {
		name          string
		pulled, local []termtypes.Term
		ops           []string
		updates       int
	}{
		{"a validity set, with a note", []termtypes.Term{term("save")}, []termtypes.Term{term("save", dated, noted)}, nil, 0},
		{"a validity cleared", []termtypes.Term{term("save", dated)}, []termtypes.Term{term("save")}, nil, 0},
		{"the mark set", []termtypes.Term{term("save")}, []termtypes.Term{term("save", rival)}, nil, 0},
		{"a new term with a validity", []termtypes.Term{term("save")}, []termtypes.Term{term("save"), term("keep", dated)}, nil, 0},
		{"a status and a validity", []termtypes.Term{term("save")}, []termtypes.Term{term("save", preferred, dated)}, []string{opTermStatus}, 0},
		{"a new rival's name", []termtypes.Term{term("save")}, []termtypes.Term{term("save"), term("Backup+", rival)}, []string{opTermAdd}, 0},
		{"a rival's name out", []termtypes.Term{term("save"), term("Backup+", rival)}, []termtypes.Term{term("save")}, []string{opTermRemove}, 0},
		{"a note on a term with a validity", []termtypes.Term{term("save", dated)}, []termtypes.Term{term("save", dated, noted)}, nil, 1},
		{"a form of a word to avoid", []termtypes.Term{term("save", forbidden)}, []termtypes.Term{term("save", forbidden, forms("saved"))}, nil, 0},
		{"a form out, of a word that is allowed again", []termtypes.Term{term("save", forbidden, forms("saved"))}, []termtypes.Term{term("save")}, []string{opTermStatus}, 0},
		{"a form of a word in use", []termtypes.Term{term("save")}, []termtypes.Term{term("save", forms("saved"))}, nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := buildBaseline([]termtypes.Concept{{ID: "c", Terms: tc.pulled}}, nil)
			plan := planOf(t, []termtypes.Concept{{ID: "c", Terms: tc.local}}, nil, base)
			assert.Len(t, plan.updates, tc.updates)
			var ops []string
			for _, op := range plan.governed {
				ops = append(ops, op.Op)
			}
			assert.Equal(t, tc.ops, ops)
		})
	}

	// The flag is the concept's. The server refuses a direct edit of the forms of a
	// name that is kept, so none is sent, and what else changes still is.
	save, saves := term("Save"), term("Save", forms("Saves"))
	for _, tc := range []struct {
		name          string
		was, is       bool
		pulled, local []termtypes.Term
		ops           []string
		updates       int
	}{
		{"a form", true, true, []termtypes.Term{save}, []termtypes.Term{saves}, nil, 0},
		{"a form, with the flag set", false, true, []termtypes.Term{save}, []termtypes.Term{saves}, []string{opConceptUpdate}, 0},
		{"a form, with the flag cleared", true, false, []termtypes.Term{save}, []termtypes.Term{saves}, []string{opConceptUpdate}, 0},
		{"the case of the word", true, true, []termtypes.Term{save}, []termtypes.Term{term("SAVE")}, nil, 0},
		{"a note", true, true, []termtypes.Term{save}, []termtypes.Term{term("Save", noted)}, nil, 1},
		{"a form, of a concept that keeps none", false, false, []termtypes.Term{save}, []termtypes.Term{saves}, nil, 1},
	} {
		t.Run("kept: "+tc.name, func(t *testing.T) {
			base := buildBaseline([]termtypes.Concept{{ID: "c", DoNotTranslate: tc.was, Terms: tc.pulled}}, nil)
			local := termtypes.Concept{ID: "c", DoNotTranslate: tc.is, Terms: tc.local}
			plan := planOf(t, []termtypes.Concept{local}, nil, base)
			assert.Len(t, plan.updates, tc.updates)
			var ops []string
			for _, op := range plan.governed {
				ops = append(ops, op.Op)
			}
			assert.Equal(t, tc.ops, ops)

			local.Definition = "a rope"
			plan = planOf(t, []termtypes.Concept{local}, nil, base)
			require.Len(t, plan.updates, 1)
			assert.Len(t, plan.updates[0].changes, 1+tc.updates)
		})
	}

	plan := planOf(t, []termtypes.Concept{{ID: "c", Terms: []termtypes.Term{term("Backup+", rival)}}}, nil, buildBaseline(nil, nil))
	assert.Empty(t, plan.creates)
	require.Len(t, plan.governed, 1)
	assert.Equal(t, opConceptCreate, plan.governed[0].Op)
}

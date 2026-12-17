package commands

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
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
			create := buildPushPlan(local, nil, buildBaseline(nil, nil))
			assert.Empty(t, create.creates)
			require.Len(t, create.governed, 1)
			assert.Equal(t, opConceptCreate, create.governed[0].Op)

			add := buildPushPlan(local, nil, buildBaseline(pulled, nil))
			assert.Empty(t, add.updates)
			require.Len(t, add.governed, 1)
			assert.Equal(t, opTermAdd, add.governed[0].Op)

			remove := buildPushPlan(pulled, nil, buildBaseline(local, nil))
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
			plan := buildPushPlan(nil, []termtypes.ConceptRelation{tc.local}, base)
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
			assert.Empty(t, buildPushPlan(nil, []termtypes.ConceptRelation{tc.local}, base).governed)
		})
	}
}

package commands

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

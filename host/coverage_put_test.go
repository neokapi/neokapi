package host

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
)

// A document's key can hold a pre-review while the older spelling of its scope
// holds what a person decided, and the other way round. The unit answers with
// both, and its record is the decided one.
func TestReviewedIndex_ADecisionAndAPreReviewUnderTwoSpellings(t *testing.T) {
	decided := state.UnitState{Unit: "p#1", Variant: model.Variant("fr"), Status: model.TargetStatusDraft,
		Decision: state.Decision{ReviewState: ReviewDecisionRejected}, Revision: "r:1"}
	reviewed := state.UnitState{Unit: "p#1", Variant: model.Variant("fr"), AIReview: &state.AIReview{Score: 80, Revision: "r:1"}}
	other := state.UnitState{Unit: "p#1", Variant: model.Variant("fr"), Status: model.TargetStatusEstablished,
		Decision: state.Decision{ReviewState: ReviewDecisionApproved}, Revision: "r:2"}
	tests := []struct {
		name string
		put  []state.UnitState
	}{
		{"the decision last", []state.UnitState{reviewed, decided}},
		{"the pre-review last", []state.UnitState{decided, reviewed}},
		{"another decision last", []state.UnitState{reviewed, decided, other}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			idx := reviewedIndex{byUnit: map[reviewUnit]reviewedEntry{}, aiReviews: map[reviewUnit]aiReviewEntry{}, records: map[reviewDocument][]state.UnitState{}}
			for _, u := range tt.put {
				idx.put(u, "d-1")
			}
			key := reviewUnitKey("d-1", "p#1", "fr")
			assert.Equal(t, model.TargetStatusDraft, idx.byUnit[key].status)
			assert.Equal(t, 80, idx.aiReviews[key].score)
			assert.Equal(t, []state.UnitState{decided}, idx.records[reviewDocument{"d-1", "fr"}])
		})
	}
}

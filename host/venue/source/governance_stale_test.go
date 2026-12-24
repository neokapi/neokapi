package source

import (
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A venue refuses a rejection of a translation it has since replaced, and one by
// somebody who may not review the language. The project's record follows: it
// takes the record the venue holds when the venue sends one back, and otherwise
// keeps the basis without the rejection, so the same rejection is not sent again
// on every push.
func TestRetireRefusedVerdicts_Rejection(t *testing.T) {
	for _, reason := range []string{venue.RefusedStaleRejection, venue.RefusedRejection} {
		t.Run(reason, func(t *testing.T) { retiresRejection(t, reason) })
	}
}

// A checkout whose record lost the rejection the venue holds gets it back when
// its push would have taken it back without the review permission.
func TestRetireRefusedVerdicts_ARejectionIsNotTakenBack(t *testing.T) {
	undecided := state.UnitState{
		Scope: "locales/en.json", Unit: "greeting", Variant: model.Variant(model.LocaleID("fr")),
		Status: model.TargetStatusTranslated, Revision: "r:target", Basis: "r:source",
		Decision: state.Decision{Note: "Still too formal?"},
	}
	held := venue.UnitDecision{
		ItemName: "locales/en.json", Unit: "greeting", Variant: "fr",
		Status: string(model.TargetStatusDraft), ReviewState: venue.ReviewStateRejected,
		Revision: "r:target", Basis: "r:source", DecidedBy: "reviewer@example.com", DecidedAt: "2026-09-10T10:00:00Z",
	}
	a := &host.App{}
	defer a.Shutdown()
	c, _ := committedProject(t, a, undecided)
	retired, err := c.retireRefusedVerdicts(t.Context(), &venue.PushGovernance{
		Refusals: []venue.DecisionRefusal{{Locale: "fr", Kind: venue.VerdictDemotion, Reason: venue.RefusedRejectionWithdrawal, Count: 1}},
		Units: []venue.RefusedUnit{{ItemName: "locales/en.json", Unit: "greeting", Variant: "fr",
			Reason: venue.RefusedRejectionWithdrawal, Held: &held}},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, retired)
	after, err := c.projectDecisions(t.Context())
	require.NoError(t, err)
	require.Len(t, after, 1)
	assert.Equal(t, venue.ReviewStateRejected, after[0].ReviewState)
	assert.Equal(t, "reviewer@example.com", after[0].DecidedBy)
}

func retiresRejection(t *testing.T, reason string) {
	rejected := state.UnitState{
		Scope:    "locales/en.json",
		Unit:     "greeting",
		Variant:  model.Variant(model.LocaleID("fr")),
		Status:   model.TargetStatusDraft,
		Revision: "r:target-older",
		Basis:    "r:source-greeting",
		Decision: state.Decision{
			ReviewState: venue.ReviewStateRejected,
			By:          "me@example.com",
			At:          "2026-09-14T10:00:00Z",
			Note:        "Renders check as sjekk",
		},
		Updated: "2026-09-14T10:00:00Z",
	}
	held := venue.UnitDecision{
		ItemName: "locales/en.json", Unit: "greeting", Variant: "fr",
		Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
		Revision: "r:target-current", Basis: "r:source-greeting",
		DecidedBy: "reviewer@example.com", DecidedAt: "2026-09-10T10:00:00Z",
		Updated: "2026-09-10T10:00:00Z",
	}
	refusal := venue.DecisionRefusal{
		Locale: "fr", Kind: venue.VerdictDemotion, Reason: reason, Count: 1,
	}

	t.Run("the project's record takes the record the venue holds", func(t *testing.T) {
		a := &host.App{}
		defer a.Shutdown()
		c, _ := committedProject(t, a, rejected)

		retired, err := c.retireRefusedVerdicts(t.Context(), &venue.PushGovernance{
			Refusals: []venue.DecisionRefusal{refusal},
			Units: []venue.RefusedUnit{{
				ItemName: "locales/en.json", Unit: "greeting", Variant: "fr",
				Reason: reason, Held: &held,
			}},
		})
		require.NoError(t, err)
		assert.Equal(t, 1, retired)

		after, err := c.projectDecisions(t.Context())
		require.NoError(t, err)
		assert.Equal(t, venue.DecisionsComponent([]venue.UnitDecision{held}), venue.DecisionsComponent(after),
			"the project's record folds to what the venue holds, so the rejection is not sent again")
	})

	t.Run("with no record at the venue the rejection leaves only its basis", func(t *testing.T) {
		a := &host.App{}
		defer a.Shutdown()
		c, _ := committedProject(t, a, rejected)

		retired, err := c.retireRefusedVerdicts(t.Context(), &venue.PushGovernance{
			Refusals: []venue.DecisionRefusal{refusal},
			Units: []venue.RefusedUnit{{
				ItemName: "locales/en.json", Unit: "greeting", Variant: "fr",
				Reason: reason,
			}},
		})
		require.NoError(t, err)
		assert.Equal(t, 1, retired)

		after, err := c.projectDecisions(t.Context())
		require.NoError(t, err)
		require.Len(t, after, 1)
		assert.Empty(t, after[0].ReviewState, "the rejection is retired")
		assert.Equal(t, string(model.TargetStatusTranslated), after[0].Status)
		assert.Equal(t, rejected.Revision, after[0].Revision, "the basis still names the translation it was written for")
	})
}

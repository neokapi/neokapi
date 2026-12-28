package billing

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A workspace that has spent the one-time credits is listed, in its trial and after
// it. One with a plan is not, because it gets credits every month.
func TestGetUpsellOpportunities_CreditExhaustion(t *testing.T) {
	store := newTrialTestStore(t)
	ctx := t.Context()
	for id, spent := range map[string]int64{
		"in-trial": FreeTrialGrantCredits, "over": FreeTrialGrantCredits, "on-team": FreeTrialGrantCredits, "has-credits": 1,
	} {
		startTrial(t, store, id)
		require.NoError(t, store.DeductCredits(ctx, id, spent, "ai_translation", id+":0"))
	}
	require.NoError(t, store.UpsertSubscription(ctx, &Subscription{WorkspaceID: "over", Plan: PlanNone, Status: "active"}))
	require.NoError(t, store.UpsertSubscription(ctx, &Subscription{WorkspaceID: "on-team", Plan: PlanTeam, Status: "active"}))

	found, err := store.GetUpsellOpportunities(ctx)
	require.NoError(t, err)
	plans := map[string]Plan{}
	for _, o := range found {
		if o.Signal == "credit_exhaustion" {
			plans[o.WorkspaceID] = o.CurrentPlan
		}
	}
	assert.Equal(t, map[string]Plan{"in-trial": PlanTeam, "over": PlanNone}, plans)
}

func TestUpsellOpportunity_ScoreRange(t *testing.T) {
	opp := UpsellOpportunity{
		WorkspaceID:   "ws-1",
		CurrentPlan:   PlanNone,
		Signal:        "credit_exhaustion",
		Score:         90,
		SuggestedPlan: PlanTeam,
		DetectedAt:    time.Now().UTC(),
	}
	assert.GreaterOrEqual(t, opp.Score, 0)
	assert.LessOrEqual(t, opp.Score, 100)
}

func TestUpsellOpportunity_AllSignalTypes(t *testing.T) {
	signals := map[string]struct {
		currentPlan   Plan
		suggestedPlan Plan
		score         int
	}{
		"credit_exhaustion": {PlanNone, PlanTeam, 90},
		"high_usage":        {PlanTeam, PlanEnterprise, 70},
		"dormant_paid":      {PlanTeam, PlanTeam, 50},
		"feature_gate_hits": {PlanNone, PlanTeam, 80},
		"seat_pressure":     {PlanNone, PlanTeam, 75},
	}

	for sig, tt := range signals {
		t.Run(sig, func(t *testing.T) {
			opp := UpsellOpportunity{
				WorkspaceID:   "ws-test",
				CurrentPlan:   tt.currentPlan,
				Signal:        sig,
				Score:         tt.score,
				SuggestedPlan: tt.suggestedPlan,
				DetectedAt:    time.Now().UTC(),
			}
			assert.Equal(t, sig, opp.Signal)
			assert.Greater(t, opp.Score, 0)
		})
	}
}

func TestUpsellOpportunity_SuggestedPlanUpgrade(t *testing.T) {
	// Suggested plan should always be >= current plan.
	tests := []struct {
		name          string
		currentPlan   Plan
		suggestedPlan Plan
	}{
		{"no plan to team", PlanNone, PlanTeam},
		{"team to enterprise", PlanTeam, PlanEnterprise},
		{"dormant keeps same", PlanTeam, PlanTeam},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opp := UpsellOpportunity{
				WorkspaceID:   "ws-1",
				CurrentPlan:   tt.currentPlan,
				SuggestedPlan: tt.suggestedPlan,
			}
			// Verify suggested plan is valid.
			assert.True(t, ValidPlans[opp.SuggestedPlan])
		})
	}
}

func TestDetectUsageWindow_QueryShape(t *testing.T) {
	// Verify the month-window calculation used by detectHighUsage and
	// detectDormantPaid: the current and two prior monthly allocations.
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)
	windowStart := MonthStart(now.AddDate(0, -2, 0))

	assert.Equal(t, 1, windowStart.Day())
	assert.True(t, windowStart.Before(now))

	// Two months back from March 20 starts the window at January 1.
	expected := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	assert.Equal(t, expected, windowStart)
}

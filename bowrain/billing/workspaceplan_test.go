package billing

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseWorkspacePlan(t *testing.T) {
	for _, tc := range []struct {
		value string
		sells bool
		want  Plan
		fails string
	}{
		{value: "", want: ""},
		{value: "", sells: true, want: ""},
		{value: "enterprise", want: PlanEnterprise},
		{value: "team", fails: `BOWRAIN_WORKSPACE_PLAN is "team"`},
		{value: "free", fails: "it can only be enterprise. Without it, a workspace is in a trial"},
		{value: "enterprise", sells: true, fails: "a server without Stripe"},
	} {
		got, err := ParseWorkspacePlan(tc.value, tc.sells)
		assert.Equal(t, tc.want, got, tc.value)
		if tc.fails == "" {
			assert.NoError(t, err, tc.value)
		} else {
			assert.ErrorContains(t, err, tc.fails)
		}
	}
}

// Every workspace moves to the plan, with and without a billing record, and a trial
// ends. A subscription in Stripe stays. A second start moves nothing.
func TestMoveWorkspacesToPlan(t *testing.T) {
	store := newTrialTestStore(t)
	ctx := t.Context()
	for id, plan := range map[string]string{"bare": "free", "free": "free", "trial": "free", "paid": "team"} {
		seedWorkspace(t, store, id, plan)
	}
	require.NoError(t, store.UpsertSubscription(ctx, &Subscription{WorkspaceID: "free", Plan: PlanNone, Status: "active", SeatCount: 1}))
	startTrial(t, store, "trial")
	require.NoError(t, store.UpsertSubscription(ctx, &Subscription{
		WorkspaceID: "paid", Plan: PlanTeam, Status: "active", SeatCount: 2, StripeCustomerID: "cus_1", StripeSubscriptionID: "sub_1",
	}))

	moved, err := store.MoveWorkspacesToPlan(ctx, PlanEnterprise)
	require.NoError(t, err)
	assert.Equal(t, int64(3), moved)
	for _, id := range []string{"bare", "free", "trial"} {
		sub, err := store.GetSubscription(ctx, id)
		require.NoError(t, err, id)
		assert.Equal(t, PlanEnterprise, sub.Plan, id)
		assert.Equal(t, "active", sub.Status, id)
		assert.Nil(t, sub.TrialEndsAt, id)
		assert.Equal(t, "enterprise", workspacePlan(t, store, id))
	}
	paid, err := store.GetSubscription(ctx, "paid")
	require.NoError(t, err)
	assert.Equal(t, PlanTeam, paid.Plan)
	assert.Equal(t, "team", workspacePlan(t, store, "paid"))

	moved, err = store.MoveWorkspacesToPlan(ctx, PlanEnterprise)
	require.NoError(t, err)
	assert.Zero(t, moved)
}

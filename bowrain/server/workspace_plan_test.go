package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
)

// A server that sells no plans puts each new workspace on the plan of its setting,
// at once and without a trial. The workspaces from before get it when the server
// starts, and the Billing page sells nothing.
func TestWorkspacePlan_OwnServer(t *testing.T) {
	before := newSignUps(t)
	ada := before.person(t, "ada")
	first := before.onboard(t, ada, "ada")
	require.Equal(t, "team", first["plan"], "a new account has its trial")

	cfg := before.Config
	cfg.WorkspacePlan = billing.PlanEnterprise
	own := signUps{shutdownOnCleanup(t, NewServer(cfg)), before.sent}
	require.NoError(t, own.StartupError())
	own.assertPlan(t, first["id"].(string), billing.PlanEnterprise)

	second := own.create(t, ada, "second")
	assert.Equal(t, "enterprise", second["plan"])
	own.assertPlan(t, second["id"].(string), billing.PlanEnterprise)

	bob := own.person(t, "bob")
	personal := own.onboard(t, bob, "bob")
	assert.Equal(t, "enterprise", personal["plan"])
	own.assertPlan(t, personal["id"].(string), billing.PlanEnterprise)
}

// Without the setting, the start of the server moves no workspace, with a key of
// Stripe and without one.
func TestWorkspacePlan_WithoutTheSetting(t *testing.T) {
	s := newSignUps(t)
	ada := s.person(t, "ada")
	trial, free := s.onboard(t, ada, "ada"), s.create(t, ada, "second")

	for _, key := range []string{"", "sk_test_1"} {
		cfg := s.Config
		cfg.StripeSecretKey = key
		again := signUps{shutdownOnCleanup(t, NewServer(cfg)), s.sent}
		require.NoError(t, again.StartupError())
		again.assertTrial(t, trial)
		again.assertFree(t, free, 0)
	}
}

// assertPlan checks that a workspace has a plan without a trial, in its record and
// in the plan that the limits are read from.
func (s signUps) assertPlan(t *testing.T, id string, plan billing.Plan) {
	t.Helper()
	sub, err := s.BillingStore.GetSubscription(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, plan, sub.Plan)
	assert.Equal(t, "active", sub.Status)
	assert.Nil(t, sub.TrialEndsAt)
	w, err := s.AuthStore.GetWorkspace(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, string(plan), w.Plan)
}

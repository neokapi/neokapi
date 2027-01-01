package billing

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The pricing pages show what plans.go states: the committed catalogs are the
// bytes that the generator writes.
func TestPlanCatalogNoDrift(t *testing.T) {
	t.Parallel()

	want, err := MarshalPlanCatalog()
	require.NoError(t, err)
	for _, path := range []string{
		"../web/landing/src/generated/plans.json",
		"../packages/app/src/generated/plans.json",
		"../apps/ctrl/src/generated/plans.json",
	} {
		got, err := os.ReadFile(path)
		require.NoError(t, err, "run `go generate ./billing` in the bowrain module")
		assert.Equal(t, string(want), string(got), "%s is stale: run `go generate ./billing` in the bowrain module", path)
	}
}

// What a buyer pays and gets. A change of a price or of an amount of credits
// needs a change here, because the pages, the provisioning in Stripe and the
// estimate of a run follow it.
func TestPlanCatalog_Prices(t *testing.T) {
	t.Parallel()

	catalog := BuildPlanCatalog()
	assert.Equal(t, CatalogPack{Credits: 1_000_000, PriceCents: 1500}, catalog.CreditPack)
	assert.Equal(t, 14, catalog.TrialDays)
	assert.Equal(t, PlanTeam, catalog.TrialPlan)
	prices := map[Plan]*int64{}
	for _, p := range catalog.Plans {
		prices[p.ID] = p.PriceCents
	}
	assert.Equal(t, map[Plan]*int64{PlanPro: new(int64(900)), PlanTeam: new(int64(4900)), PlanEnterprise: nil}, prices)
	assert.InDelta(t, 15.0, CreditPackDollars(1_000_000), 0.0001)
}

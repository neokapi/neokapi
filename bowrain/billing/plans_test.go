package billing

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHasFeature(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		plan      Plan
		feature   Feature
		overrides map[Feature]bool
		want      bool
	}{
		{"no plan has no git connectors", PlanNone, FeatureConnectorsGit, nil, false},
		{"team has git connectors", PlanTeam, FeatureConnectorsGit, nil, true},
		{"team has no sso", PlanTeam, FeatureSSOSAML, nil, false},
		{"enterprise has sso", PlanEnterprise, FeatureSSOSAML, nil, true},
		{"pro has git connectors", PlanPro, FeatureConnectorsGit, nil, true},
		{"pro has no sso", PlanPro, FeatureSSOSAML, nil, false},
		{"no plan has api access, so kapi pull works in a read-only workspace", PlanNone, FeatureAPIAccess, nil, true},
		{"team has api access", PlanTeam, FeatureAPIAccess, nil, true},
		{"override grants feature without a plan", PlanNone, FeatureConnectorsGit, map[Feature]bool{FeatureConnectorsGit: true}, true},
		{"override revokes feature from team", PlanTeam, FeatureConnectorsGit, map[Feature]bool{FeatureConnectorsGit: false}, false},
		{"override only affects specified feature", PlanNone, FeatureSSOSAML, map[Feature]bool{FeatureConnectorsGit: true}, false},
		{"unknown plan returns false", Plan("unknown"), FeatureAPIAccess, nil, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := HasFeature(tt.plan, tt.feature, tt.overrides)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestMinimumPlanFor(t *testing.T) {
	t.Parallel()

	tests := []struct {
		feature Feature
		want    Plan
	}{
		{FeatureConnectorsGit, PlanPro},
		{FeatureAPIAccess, PlanPro},
		{FeatureConnectorsCustom, PlanPro},
		{FeatureSSOSAML, PlanEnterprise},
	}

	for _, tt := range tests {
		t.Run(string(tt.feature), func(t *testing.T) {
			t.Parallel()
			got := MinimumPlanFor(tt.feature)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestMinimumPlanFor_UnknownFeature(t *testing.T) {
	t.Parallel()
	got := MinimumPlanFor(Feature("nonexistent"))
	assert.Equal(t, Plan(""), got)
}

// The limits and the credits are part of what a plan costs. These pins exist so a change of
// them is a conscious edit here and on the pricing surfaces, never an accident.
func TestPlans(t *testing.T) {
	t.Parallel()

	type terms struct {
		cents, credits           int64
		members, markets, brands int
		selfServe                bool
	}
	got := map[Plan]terms{}
	var order []Plan
	for _, p := range Plans() {
		got[p.ID] = terms{p.PriceCents, p.MonthlyCredits, p.MaxMembers, p.MaxMarkets, p.MaxBrands, p.SelfServe()}
		order = append(order, p.ID)
	}
	assert.Equal(t, map[Plan]terms{
		PlanPro:        {900, 300_000, 1, 25, 3, true},
		PlanTeam:       {4900, 2_000_000, Unlimited, 25, 3, true},
		PlanEnterprise: {0, Unlimited, Unlimited, Unlimited, Unlimited, false},
	}, got)
	assert.Equal(t, []Plan{PlanPro, PlanTeam, PlanEnterprise}, order, "from the lowest to the highest")
	assert.Equal(t, int64(200_000), int64(FreeTrialGrantCredits))
}

// Each higher plan has everything of the plan below it, so a move up takes nothing away.
func TestPlans_AHigherPlanHasMore(t *testing.T) {
	t.Parallel()
	most := func(n int) int {
		if n == Unlimited {
			return math.MaxInt
		}
		return n
	}
	all := Plans()
	for i, higher := range all[1:] {
		lower := all[i]
		t.Run(string(higher.ID), func(t *testing.T) {
			t.Parallel()
			assert.GreaterOrEqual(t, most(higher.MaxMembers), most(lower.MaxMembers))
			assert.GreaterOrEqual(t, most(higher.MaxMarkets), most(lower.MaxMarkets))
			assert.GreaterOrEqual(t, most(higher.MaxBrands), most(lower.MaxBrands))
			assert.GreaterOrEqual(t, most(int(higher.MonthlyCredits)), most(int(lower.MonthlyCredits)))
			assert.Subset(t, higher.Features, lower.Features)
			if higher.SelfServe() {
				assert.Greater(t, higher.PriceCents, lower.PriceCents)
			}
		})
	}
}

func TestCreditsForPlan(t *testing.T) {
	t.Parallel()
	for plan, want := range map[Plan]int64{
		PlanNone: 0, PlanPro: 300_000, PlanTeam: 2_000_000, PlanEnterprise: -1,
		Plan("unknown"): 0,
	} {
		assert.Equal(t, want, CreditsForPlan(plan), "plan %q", plan)
	}
}

// A row can have a plan that no longer exists. It works, gives no feature that
// has to be paid, and sets no limit.
func TestUnknownPlan(t *testing.T) {
	t.Parallel()
	const old = Plan("starter")
	assert.False(t, old.Known())
	assert.False(t, HasFeature(old, FeatureConnectorsGit, nil))
	assert.Equal(t, int64(0), CreditsForPlan(old))
	spec := old.Spec()
	assert.Equal(t, "starter", spec.Name)
	assert.Equal(t, Unlimited, spec.MaxMembers)
	assert.Equal(t, Unlimited, spec.MaxMarkets)
	assert.False(t, spec.SelfServe())
}

func TestPlanKnown(t *testing.T) {
	t.Parallel()
	for plan, want := range map[Plan]bool{PlanNone: true, PlanPro: true, PlanTeam: true, PlanEnterprise: true, Plan("unknown"): false} {
		assert.Equal(t, want, plan.Known(), "plan %q", plan)
	}
}

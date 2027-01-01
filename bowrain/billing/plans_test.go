package billing

import (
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
		{"enterprise has all features", PlanEnterprise, FeatureSSOSAML, nil, true},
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
		{FeatureConnectorsGit, PlanTeam},
		{FeatureAPIAccess, PlanTeam},
		{FeatureConnectorsCustom, PlanTeam},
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

func TestPlanLimits(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		plan      Plan
		limitName string
		want      int
	}{
		{"team markets", PlanTeam, LimitMaxMarkets, 25},
		{"team brands", PlanTeam, LimitMaxBrands, 3},
		{"enterprise unlimited markets", PlanEnterprise, LimitMaxMarkets, -1},
		{"enterprise unlimited brands", PlanEnterprise, LimitMaxBrands, -1},
		{"unknown limit returns -1", PlanTeam, "unknown-limit", -1},
		{"members are not metered", PlanTeam, "max-members", -1},
		{"projects are not metered", PlanTeam, "max-projects", -1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := GetLimit(tt.plan, tt.limitName)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestCreditsForPlan(t *testing.T) {
	t.Parallel()

	tests := []struct {
		plan Plan
		want int64
	}{
		{PlanNone, 0},
		{PlanTeam, TeamMonthlyCredits},
		{PlanEnterprise, -1},
	}

	for _, tt := range tests {
		t.Run(string(tt.plan), func(t *testing.T) {
			t.Parallel()
			got := CreditsForPlan(tt.plan)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestCreditsForPlan_Unknown(t *testing.T) {
	t.Parallel()
	got := CreditsForPlan(Plan("unknown"))
	assert.Equal(t, int64(0), got, "an unknown plan has no recurring allowance")
}

// The credits are part of what a plan costs. These pins exist so a change of them
// is a conscious edit here and on the pricing surfaces, never an accident.
func TestMonthlyCreditConstants(t *testing.T) {
	t.Parallel()
	assert.Equal(t, int64(2_000_000), int64(TeamMonthlyCredits))
	assert.Equal(t, int64(200_000), int64(FreeTrialGrantCredits))
}

// A row can have a plan that no longer exists. It works, gives no feature that
// has to be paid, and sets no limit.
func TestUnknownPlan(t *testing.T) {
	t.Parallel()
	const old = Plan("pro")
	assert.False(t, ValidPlans[old])
	assert.False(t, HasFeature(old, FeatureConnectorsGit, nil))
	assert.Equal(t, int64(0), CreditsForPlan(old))
	assert.Equal(t, -1, GetLimit(old, LimitMaxMarkets))
	info := DescribePlan(old, false, true)
	assert.Equal(t, "pro", info.Name)
}

func TestValidPlans(t *testing.T) {
	t.Parallel()
	assert.True(t, ValidPlans[PlanNone])
	assert.True(t, ValidPlans[PlanTeam])
	assert.True(t, ValidPlans[PlanEnterprise])
	assert.False(t, ValidPlans[Plan("unknown")])
}

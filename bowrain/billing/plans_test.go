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
		{"free has no git connectors", PlanFree, FeatureConnectorsGit, nil, false},
		{"team has git connectors", PlanTeam, FeatureConnectorsGit, nil, true},
		{"team has no sso", PlanTeam, FeatureSSOSAML, nil, false},
		{"enterprise has sso", PlanEnterprise, FeatureSSOSAML, nil, true},
		{"enterprise has all features", PlanEnterprise, FeatureSSOSAML, nil, true},
		{"free has api access — tokens are the front door to the kapi loop", PlanFree, FeatureAPIAccess, nil, true},
		{"team has api access", PlanTeam, FeatureAPIAccess, nil, true},
		{"override grants feature to free", PlanFree, FeatureConnectorsGit, map[Feature]bool{FeatureConnectorsGit: true}, true},
		{"override revokes feature from team", PlanTeam, FeatureConnectorsGit, map[Feature]bool{FeatureConnectorsGit: false}, false},
		{"override only affects specified feature", PlanFree, FeatureSSOSAML, map[Feature]bool{FeatureConnectorsGit: true}, false},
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
		{FeatureAPIAccess, PlanFree},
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
		{"free has one editor, the owner", PlanFree, LimitMaxEditors, 1},
		{"free markets", PlanFree, LimitMaxMarkets, 2},
		{"free brands", PlanFree, LimitMaxBrands, 1},
		{"team has a seat for each editor", PlanTeam, LimitMaxEditors, -1},
		{"team markets", PlanTeam, LimitMaxMarkets, 25},
		{"team brands", PlanTeam, LimitMaxBrands, 3},
		{"enterprise unlimited editors", PlanEnterprise, LimitMaxEditors, -1},
		{"enterprise unlimited markets", PlanEnterprise, LimitMaxMarkets, -1},
		{"unknown limit returns -1", PlanFree, "unknown-limit", -1},
		// Members, projects and checks are not metered at all, so their old
		// limit names resolve to unlimited like any other name nobody set.
		{"members are not metered", PlanFree, "max-seats", -1},
		{"projects are not metered", PlanFree, "max-projects", -1},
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
		// Free has NO recurring allowance — its credits are the one-time
		// FreeTrialGrantCredits grant, not a monthly allocation.
		{PlanFree, 0},
		{PlanTeam, TeamCreditsPerEditor},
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
	assert.Equal(t, int64(0), got, "unknown plan should default to free (no recurring allowance) — the safe default is to grant nothing")
}

// The credits are part of what a plan costs. These pins exist so a change of them
// is a conscious edit here and on the pricing surfaces, never an accident.
func TestMonthlyCreditConstants(t *testing.T) {
	t.Parallel()
	assert.Equal(t, int64(3_000_000), int64(TeamCreditsPerEditor))
	assert.Equal(t, int64(200_000), int64(FreeTrialGrantCredits))
}

func TestMonthlyAllowance(t *testing.T) {
	t.Parallel()
	assert.Equal(t, int64(0), MonthlyAllowance(PlanFree, 1))
	assert.Equal(t, int64(3_000_000), MonthlyAllowance(PlanTeam, 1))
	assert.Equal(t, int64(21_000_000), MonthlyAllowance(PlanTeam, 7), "each editor adds the same credits, and the workspace shares them")
	assert.Equal(t, int64(3_000_000), MonthlyAllowance(PlanTeam, 0), "a record without a number of seats has one")
	assert.Equal(t, int64(-1), MonthlyAllowance(PlanEnterprise, 1))
	assert.Equal(t, int64(0), MonthlyAllowance(Plan("pro"), 1), "a plan that does not exist gives nothing")
}

// A row can have a plan that no longer exists. It works, gives no feature that
// has to be paid, and sets no limit.
func TestUnknownPlan(t *testing.T) {
	t.Parallel()
	const old = Plan("pro")
	assert.False(t, ValidPlans[old])
	assert.False(t, HasFeature(old, FeatureConnectorsGit, nil))
	assert.Equal(t, int64(0), CreditsForPlan(old))
	assert.False(t, OnlyOwnerEdits(old))
	assert.Equal(t, -1, GetLimit(old, LimitMaxEditors))
	info := DescribePlan(old, false, true)
	assert.Equal(t, "pro", info.Name)
	assert.False(t, info.PerSeat)
}

func TestValidPlans(t *testing.T) {
	t.Parallel()
	assert.True(t, ValidPlans[PlanFree])
	assert.True(t, ValidPlans[PlanTeam])
	assert.True(t, ValidPlans[PlanEnterprise])
	assert.False(t, ValidPlans[Plan("unknown")])
}

// A plan that includes more starts at once, whatever it costs.
func TestStartsAtOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		from, to Plan
		seats    [2]int
		want     bool
	}{
		{"a larger plan with fewer seats", PlanTeam, PlanEnterprise, [2]int{5, 1}, true},
		{"a smaller plan with more seats", PlanEnterprise, PlanTeam, [2]int{1, 5}, false},
		{"a plan that is gone", "pro", PlanTeam, [2]int{1, 1}, true},
		{"more seats", PlanTeam, PlanTeam, [2]int{2, 3}, true},
		{"fewer seats", PlanTeam, PlanTeam, [2]int{3, 2}, false},
	} {
		sub := StripeSubscription{Plan: tc.from, Seats: tc.seats[0]}
		assert.Equal(t, tc.want, sub.startsAtOnce(tc.to, tc.seats[1]), tc.name)
	}
}

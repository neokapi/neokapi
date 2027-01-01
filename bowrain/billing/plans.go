// Package billing implements plan management, usage credits, Stripe integration,
// and feature gating for the Bowrain platform.
package billing

import "slices"

// Plan is the id of a plan. Its PlanSpec is in plans.
type Plan string

const (
	// PlanNone is the value of a workspace without a plan: its trial is over, its
	// subscription ended, or it never had either of them. While payment is open, such
	// a workspace is read-only (ReadOnlyGuard). While payment is closed, the server
	// puts it into a trial (OpenTrials). No page shows the stored value "free".
	PlanNone       Plan = "free"
	PlanPro        Plan = "pro"
	PlanTeam       Plan = "team"
	PlanEnterprise Plan = "enterprise"
)

// Feature represents a gated platform capability.
type Feature string

const (
	FeatureConnectorsGit    Feature = "connectors-git"
	FeatureConnectorsCustom Feature = "connectors-custom"
	FeatureAPIAccess        Feature = "api-access"
	FeatureSSOSAML          Feature = "sso-saml"
)

// Unlimited is the value of an allowance or a limit that has no end.
const Unlimited = -1

// PlanSpec is everything that differs between two plans. A plan is for the whole
// workspace, and its price does not depend on the number of members.
type PlanSpec struct {
	ID   Plan
	Name string
	// PriceCents is the price for one month in US cents, without VAT. A plan with 0 is
	// sold by hand, and nobody can buy it in the app.
	PriceCents int64
	// MonthlyCredits is the AI credits that each paid month adds, for the whole
	// workspace.
	MonthlyCredits int64
	// MaxMembers is how many people can be in the workspace (Server.roomFor). Nobody
	// loses access when a workspace already has more.
	MaxMembers int
	MaxMarkets int
	MaxBrands  int
	Features   []Feature
}

// SelfServe reports whether an owner can buy the plan in the app.
func (p PlanSpec) SelfServe() bool { return p.PriceCents > 0 }

// plans has the plans, from the lowest to the highest. The order determines which change
// of a plan starts at once (StripeSubscription.startsAtOnce).
//
// To add a plan, add an entry here, run `go generate ./billing`, give the plan a text on
// the two pricing pages, and run cmd/stripe-provision for both accounts of Stripe.
// Everything else reads the entry: the limits, the credits of a payment, the pages, the
// terms of service, and the price in Stripe, which has the key LookupKey.
//
// The prices here and CreditPackPriceCents are the only ones in the code.
// cmd/stripe-provision puts them into Stripe, and plans.json has them for the pricing
// pages. A buyer pays the amount in Stripe (DECISIONS L4), and the Billing page reads it
// there.
var plans = []PlanSpec{
	{
		ID: PlanPro, Name: "Pro", PriceCents: 900, MonthlyCredits: 300_000,
		MaxMembers: 1, MaxMarkets: 25, MaxBrands: 3,
		Features: []Feature{FeatureConnectorsGit, FeatureConnectorsCustom, FeatureAPIAccess},
	},
	{
		ID: PlanTeam, Name: "Team", PriceCents: 4900, MonthlyCredits: TeamMonthlyCredits,
		MaxMembers: Unlimited, MaxMarkets: 25, MaxBrands: 3,
		Features: []Feature{FeatureConnectorsGit, FeatureConnectorsCustom, FeatureAPIAccess},
	},
	{
		ID: PlanEnterprise, Name: "Enterprise", MonthlyCredits: Unlimited,
		MaxMembers: Unlimited, MaxMarkets: Unlimited, MaxBrands: Unlimited,
		Features: []Feature{FeatureConnectorsGit, FeatureConnectorsCustom, FeatureAPIAccess, FeatureSSOSAML},
	},
}

// noPlan is the PlanSpec of a workspace without a plan. Its content can be read with an
// API token, and kapi pull works. Its limits do not matter, because it is read-only.
var noPlan = PlanSpec{
	ID: PlanNone, Name: "No plan",
	MaxMembers: Unlimited, MaxMarkets: Unlimited, MaxBrands: Unlimited,
	Features: []Feature{FeatureAPIAccess},
}

const (
	// TeamMonthlyCredits is the monthly allowance of a workspace on Team.
	TeamMonthlyCredits = 2_000_000
	// FreeTrialGrantCredits is the one-time, non-expiring credit grant of an
	// account, in the first workspace that it creates (source='trial'). A trial has
	// no monthly allowance, so an account that pays nothing costs at most one grant.
	FreeTrialGrantCredits = 200_000
)

// One purchase of a credit pack adds CreditPackCredits for CreditPackPriceCents.
// The credits do not expire. The workspace uses them after the monthly allowance
// and the trial grant (the order is in credits.go).
const (
	CreditPackCredits    = 1_000_000
	CreditPackPriceCents = 1500
)

// CreditPackDollars returns what a number of credits costs at the price of a
// credit pack.
func CreditPackDollars(credits int64) float64 {
	return float64(credits) / CreditPackCredits * CreditPackPriceCents / 100
}

// Plans returns the plans, from the lowest to the highest.
func Plans() []PlanSpec { return slices.Clone(plans) }

// SelfServePlans returns the plans that an owner can buy in the app, from the lowest.
func SelfServePlans() []PlanSpec {
	return slices.DeleteFunc(Plans(), func(p PlanSpec) bool { return !p.SelfServe() })
}

// Known reports whether the value is a plan, or the one for no plan.
func (p Plan) Known() bool { return p == PlanNone || p.Spec().ID == p }

// Spec returns the PlanSpec of a plan. A row can have a plan that is no longer in plans:
// it has no features and sets no limit, and its name is its id.
func (p Plan) Spec() PlanSpec {
	if i := p.rank(); i >= 0 {
		return plans[i]
	}
	spec := noPlan
	if p != PlanNone && p != "" {
		spec.Name, spec.Features = string(p), nil
	}
	return spec
}

// rank is the place of a plan among the plans, and -1 without one.
func (p Plan) rank() int {
	return slices.IndexFunc(plans, func(s PlanSpec) bool { return s.ID == p })
}

// next is the plan above this one. Without a plan it is the one of a trial, and above the
// highest there is none, so it is the plan itself.
func (p Plan) next() Plan {
	if p.rank() < 0 {
		return DefaultTrialPlan
	}
	return plans[min(p.rank()+1, len(plans)-1)].ID
}

// LookupKey is the key of the plan's price in Stripe. A key belongs to one price of an
// account, so a new price takes it over from the one before.
func (p Plan) LookupKey() string { return "bowrain_" + string(p) + "_monthly" }

// CreditPackLookupKey is the key of the price of a credit pack in Stripe.
const CreditPackLookupKey = "bowrain_credits_1m"

// PlanInfo describes a plan to the client. Its price comes from Stripe.
type PlanInfo struct {
	ID   Plan   `json:"id"`
	Name string `json:"name"`
	// MonthlyCredits is the monthly allowance. -1 = unlimited, 0 = no recurring
	// allowance.
	MonthlyCredits int64 `json:"monthly_credits"`
	// MaxMembers, MaxMarkets and MaxBrands are limits. -1 = unlimited.
	MaxMembers  int  `json:"max_members"`
	MaxMarkets  int  `json:"max_markets"`
	MaxBrands   int  `json:"max_brands"`
	Purchasable bool `json:"purchasable"`
	Current     bool `json:"current"`
	// Price is the price per month in Stripe. It is nil for a plan that is not
	// purchasable, and when the price could not be read.
	Price *Price `json:"price"`
}

// DescribePlan builds the client-facing description of a plan. The caller knows whether
// this deployment sells it.
func DescribePlan(p PlanSpec, purchasable, current bool) PlanInfo {
	return PlanInfo{
		ID: p.ID, Name: p.Name, MonthlyCredits: p.MonthlyCredits,
		MaxMembers: p.MaxMembers, MaxMarkets: p.MaxMarkets, MaxBrands: p.MaxBrands,
		Purchasable: purchasable, Current: current,
	}
}

// HasFeature checks whether a plan grants access to a feature,
// considering optional per-workspace overrides, which take precedence over the plan.
func HasFeature(plan Plan, feature Feature, overrides ...map[Feature]bool) bool {
	if len(overrides) > 0 && overrides[0] != nil {
		if enabled, ok := overrides[0][feature]; ok {
			return enabled
		}
	}
	return slices.Contains(plan.Spec().Features, feature)
}

// MinimumPlanFor returns the lowest plan that includes the given feature.
// Returns an empty string if no plan includes it.
func MinimumPlanFor(feature Feature) Plan {
	for _, p := range plans {
		if slices.Contains(p.Features, feature) {
			return p.ID
		}
	}
	return ""
}

// CreditsForPlan returns the monthly credit allowance of a workspace on a plan. It
// returns -1 for unlimited (Enterprise) and 0 for no recurring allowance, which a
// workspace without a plan has.
func CreditsForPlan(plan Plan) int64 { return plan.Spec().MonthlyCredits }

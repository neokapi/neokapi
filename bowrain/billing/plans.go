// Package billing implements plan management, usage credits, Stripe integration,
// and feature gating for the Bowrain platform.
package billing

import "cmp"

// Plan represents a subscription tier.
type Plan string

const (
	PlanFree       Plan = "free"
	PlanTeam       Plan = "team"
	PlanEnterprise Plan = "enterprise"
)

// ValidPlans is the set of valid Plan values.
var ValidPlans = map[Plan]bool{
	PlanFree:       true,
	PlanTeam:       true,
	PlanEnterprise: true,
}

// Feature represents a gated platform capability.
type Feature string

const (
	FeatureConnectorsGit    Feature = "connectors-git"
	FeatureConnectorsCustom Feature = "connectors-custom"
	FeatureAPIAccess        Feature = "api-access"
	FeatureSSOSAML          Feature = "sso-saml"
)

// PlanFeatures defines which features are available on each plan.
// This is the source of truth for feature gating.
var PlanFeatures = map[Plan]map[Feature]bool{
	PlanFree: {
		FeatureConnectorsGit: false,
		// API tokens are the front door to the kapi loop — push from CI,
		// machine-authored proposals, review in the app. Every plan has them;
		// credits and token-count limits do the metering, not the door.
		FeatureAPIAccess:        true,
		FeatureConnectorsCustom: false,
		FeatureSSOSAML:          false,
	},
	PlanTeam: {
		FeatureConnectorsGit:    true,
		FeatureConnectorsCustom: true,
		FeatureAPIAccess:        true,
		FeatureSSOSAML:          false,
	},
	PlanEnterprise: {
		FeatureConnectorsGit:    true,
		FeatureConnectorsCustom: true,
		FeatureAPIAccess:        true,
		FeatureSSOSAML:          true,
	},
}

// PlanLimits defines numeric plan limits; -1 means unlimited.
//
// An editor is a person who may change the voice or the terms, in the workspace
// or in any of its projects (principal.Editors). On Free that is the owner. Team
// has a seat for each editor, and a workspace that buys it may have as many as it
// pays for.
//
// Every other member is free, and so are machine tokens. Markets and brands are
// plan limits, not per-coordinate charges.
//
// The prices are PriceCents and CreditPackPriceCents.
// Named limits below let the compiler catch misspelled keys.
const (
	LimitMaxEditors = "max-editors"
	LimitMaxMarkets = "max-markets"
	LimitMaxBrands  = "max-brands"
)

// FreeProjectAbuseCap bounds how many projects a free workspace may hold.
//
// This is an abuse guard, not a meter, and the difference is the reason it
// lives here rather than in PlanLimits. A meter is something a customer buys
// more of. What this stops is scripted workspace creation burning storage behind
// an account with no payment instrument, which is also why it applies only to
// Free. A card is its own abuse control.
//
// The people on Free need the number before they reach it, so the pricing pages,
// the Billing page and the documentation have it as a fact about Free. They read
// it from PlanCatalog and from the answer of HandleListPlans, beside the plans.
//
// Keep it out of PlanLimits, PlanInfo and CatalogPlan. With a project count for
// each plan, customers start contorting their project structure to fit the bill,
// which is exactly what dropping the old max-projects meter was for.
const FreeProjectAbuseCap = 3

// ProjectAbuseCap returns the project ceiling for a plan, or -1 for no ceiling.
// Only Free is bounded; see FreeProjectAbuseCap for why.
func ProjectAbuseCap(plan Plan) int {
	if plan == PlanFree {
		return FreeProjectAbuseCap
	}
	return -1
}

var PlanLimits = map[Plan]map[string]int{
	PlanFree:       {LimitMaxEditors: 1, LimitMaxMarkets: 2, LimitMaxBrands: 1},
	PlanTeam:       {LimitMaxEditors: -1, LimitMaxMarkets: 25, LimitMaxBrands: 3},
	PlanEnterprise: {LimitMaxEditors: -1, LimitMaxMarkets: -1, LimitMaxBrands: -1},
}

// OnlyOwnerEdits reports whether the owner is the only editor on a plan. The
// rights of other people to change the voice and the terms are then stored and
// have no effect.
func OnlyOwnerEdits(plan Plan) bool { return GetLimit(plan, LimitMaxEditors) == 1 }

// The credit allowances. Every surface (the allocations, the plans response, the
// pricing pages) derives its numbers from them.
const (
	// TeamCreditsPerEditor is the monthly allowance that each editor's seat adds
	// on Team. The workspace shares the credits of all its seats.
	TeamCreditsPerEditor = 3_000_000
	// FreeTrialGrantCredits is the one-time, non-expiring credit grant of an
	// account, in the first workspace that it creates (source='trial'). Free has no
	// monthly allowance, so an account that pays nothing costs at most one grant.
	FreeTrialGrantCredits = 200_000
)

// MonthlyCredits defines the monthly AI credit allowance per plan, for each seat
// on a plan with a price per seat. A value of -1 means unlimited (Enterprise); 0
// means no recurring allowance (Free, whose credits are the one-time
// FreeTrialGrantCredits grant).
var MonthlyCredits = map[Plan]int64{
	PlanFree:       0,
	PlanTeam:       TeamCreditsPerEditor,
	PlanEnterprise: -1,
}

// PriceCents is the price of a plan for one month in US cents, without VAT. A
// plan with a price per seat has it for each seat. Enterprise has no price here,
// because it is sold by hand.
//
// These amounts and CreditPackPriceCents are the only place in the code with a
// price. cmd/stripe-provision puts them into Stripe, and plans.json has them for
// the pricing pages. A buyer pays the amount in Stripe (DECISIONS L4), and the
// Billing page reads it there.
var PriceCents = map[Plan]int64{
	PlanFree: 0,
	PlanTeam: 2000,
}

// One purchase of a credit pack adds CreditPackCredits for CreditPackPriceCents.
// The credits do not expire. The workspace uses them after the monthly allowance
// and the trial grant (the order is in credits.go).
const (
	CreditPackCredits    = 500_000
	CreditPackPriceCents = 500
)

// CreditPackDollars returns what a number of credits costs at the price of a
// credit pack.
func CreditPackDollars(credits int64) float64 {
	return float64(credits) / CreditPackCredits * CreditPackPriceCents / 100
}

// PerSeatPlans are the plans priced per seat: the quantity of the Stripe
// subscription is the number of editors the workspace pays for, and each seat adds
// the plan's monthly credits.
var PerSeatPlans = map[Plan]bool{
	PlanTeam: true,
}

// MinSeats is the smallest number of seats to buy for a plan with a price per
// seat. The server, the Billing page and the customer portal use it.
const MinSeats = 1

// MaxSeats is the largest quantity of a price in Stripe. The plans set no limit
// of their own.
const MaxSeats = 999_999

// SelfServePlans are the plans a workspace owner can buy in the app. Free has no
// price, and Enterprise is sold by hand.
var SelfServePlans = []Plan{PlanTeam}

// PlanDisplayNames are the human-readable plan names shown in the UI.
var PlanDisplayNames = map[Plan]string{
	PlanFree:       "Free",
	PlanTeam:       "Team",
	PlanEnterprise: "Enterprise",
}

// PlanInfo describes a plan to the client. Its price comes from Stripe.
type PlanInfo struct {
	ID   Plan   `json:"id"`
	Name string `json:"name"`
	// MonthlyCredits is the monthly allowance, for each editor on a plan with a
	// price per seat. -1 = unlimited, 0 = no recurring allowance.
	MonthlyCredits int64 `json:"monthly_credits"`
	// MaxMarkets is the headline number: how much of the world this plan
	// covers. -1 = unlimited.
	MaxMarkets int `json:"max_markets"`
	// MaxBrands is the coarser boundary. -1 = unlimited.
	MaxBrands int `json:"max_brands"`
	// MaxEditors is how many people may change the voice and the terms. It is 1
	// on Free, where that is the owner, and -1 when the plan sets no limit. Every
	// other member is free.
	MaxEditors int  `json:"max_editors"`
	PerSeat    bool `json:"per_seat"` // the Stripe quantity is the number of editors
	// MinSeats is the smallest number of seats to buy, on a plan with a price per
	// seat.
	MinSeats    int  `json:"min_seats,omitempty"`
	Purchasable bool `json:"purchasable"`
	Current     bool `json:"current"`
	// Price is the price per month in Stripe, for one editor on a plan with a
	// price per seat. It is nil for a plan that is not purchasable, and when the
	// price could not be read.
	Price *Price `json:"price"`
}

// DescribePlan builds the client-facing description of a plan. purchasable is
// decided by the caller, which knows whether the plan's Stripe price is
// configured in this deployment.
func DescribePlan(plan Plan, purchasable, current bool) PlanInfo {
	info := PlanInfo{
		ID:             plan,
		Name:           cmp.Or(PlanDisplayNames[plan], string(plan)),
		MonthlyCredits: CreditsForPlan(plan),
		MaxMarkets:     GetLimit(plan, LimitMaxMarkets),
		MaxBrands:      GetLimit(plan, LimitMaxBrands),
		MaxEditors:     GetLimit(plan, LimitMaxEditors),
		PerSeat:        PerSeatPlans[plan],
		Purchasable:    purchasable,
		Current:        current,
	}
	if info.PerSeat {
		info.MinSeats = MinSeats
	}
	return info
}

// planOrder defines the hierarchy from lowest to highest tier.
var planOrder = []Plan{PlanFree, PlanTeam, PlanEnterprise}

// HasFeature checks whether a plan grants access to a feature,
// considering optional per-workspace overrides. Overrides take
// precedence over the plan matrix.
func HasFeature(plan Plan, feature Feature, overrides ...map[Feature]bool) bool {
	// Check per-workspace override first.
	if len(overrides) > 0 && overrides[0] != nil {
		if enabled, ok := overrides[0][feature]; ok {
			return enabled
		}
	}
	// Fall back to plan matrix.
	if features, ok := PlanFeatures[plan]; ok {
		return features[feature]
	}
	return false
}

// MinimumPlanFor returns the lowest plan that includes the given feature.
// Returns an empty string if no plan includes it.
func MinimumPlanFor(feature Feature) Plan {
	for _, p := range planOrder {
		if features, ok := PlanFeatures[p]; ok {
			if features[feature] {
				return p
			}
		}
	}
	return ""
}

// CreditsForPlan returns the monthly credit allowance of a plan, for one seat on a
// plan with a price per seat. It returns -1 for unlimited (Enterprise) and 0 for
// no recurring allowance, which Free and an unknown plan have.
func CreditsForPlan(plan Plan) int64 { return MonthlyCredits[plan] }

// MonthlyAllowance returns the monthly credit allowance of a workspace on a plan
// with a number of seats. The workspace shares it.
func MonthlyAllowance(plan Plan, seats int) int64 {
	each := CreditsForPlan(plan)
	if each <= 0 || !PerSeatPlans[plan] {
		return each
	}
	return each * int64(max(seats, MinSeats))
}

// GetLimit returns a numeric limit for a plan. Returns -1 if the limit
// is not defined (treated as unlimited).
func GetLimit(plan Plan, limitName string) int {
	if limits, ok := PlanLimits[plan]; ok {
		if v, ok := limits[limitName]; ok {
			return v
		}
	}
	return -1
}

package billing

import (
	"bytes"
	"encoding/json"
	"regexp"
)

// CatalogPlan is one plan in the committed catalog of the pricing pages
// (plans.json). The pages add the description and the wording of the features to
// it, by the id of the plan.
type CatalogPlan struct {
	ID   Plan   `json:"id"`
	Name string `json:"name"`
	// PriceCents is the price of a month in US cents, for each editor when PerSeat
	// is true. It is null for a plan that is sold by hand.
	PriceCents     *int64    `json:"priceCents"`
	MonthlyCredits int64     `json:"monthlyCredits"` // -1 = unlimited, 0 = no recurring allowance
	MaxMarkets     int       `json:"maxMarkets"`     // -1 = unlimited
	MaxBrands      int       `json:"maxBrands"`      // -1 = unlimited
	MaxEditors     int       `json:"maxEditors"`     // 1 on Free, -1 = no limit
	Features       []Feature `json:"features"`
	PerSeat        bool      `json:"perSeat"` // the price and the credits are for each editor
	SelfServe      bool      `json:"selfServe"`
}

// CatalogPack is the credit pack in the catalog.
type CatalogPack struct {
	Credits    int64 `json:"credits"`
	PriceCents int64 `json:"priceCents"`
}

// PlanCatalog is what plans.go states about the plans, for the pricing page of
// the website and the one of the app.
type PlanCatalog struct {
	Note              string        `json:"_note"`
	TrialPlan         Plan          `json:"trialPlan"`
	TrialDays         int           `json:"trialDays"`
	TrialGrantCredits int64         `json:"trialGrantCredits"`
	PaymentOpen       bool          `json:"paymentOpen"`  // see SitePaymentOpen
	FreeProjects      int           `json:"freeProjects"` // how many projects a workspace on Free can have
	CreditPack        CatalogPack   `json:"creditPack"`
	Plans             []CatalogPlan `json:"plans"`
}

// SitePaymentOpen is what the website states about payment. An administrator opens
// payment with the switch in ctrl, and the website is built before that. Set this to
// true, generate plans.json and release the website on the day payment opens. The
// pricing section and the docs page on billing then leave out the texts on the time
// before it. The app reads the switch itself.
const SitePaymentOpen = false

const planCatalogNote = "GENERATED from bowrain/billing/plans.go by `go generate ./billing` in the bowrain module (directives in billing/gen.go). Do not edit by hand: change plans.go and generate the file again."

// features is the order of the features in the catalog.
var features = []Feature{FeatureConnectorsGit, FeatureConnectorsCustom, FeatureAPIAccess, FeatureSSOSAML}

// BuildPlanCatalog returns the catalog, with the plans from the lowest to the
// highest.
func BuildPlanCatalog() PlanCatalog {
	selfServe := make(map[Plan]bool, len(SelfServePlans))
	for _, p := range SelfServePlans {
		selfServe[p] = true
	}
	plans := make([]CatalogPlan, 0, len(planOrder))
	for _, p := range planOrder {
		included := make([]Feature, 0, len(features))
		for _, f := range features {
			if HasFeature(p, f) {
				included = append(included, f)
			}
		}
		var price *int64
		if cents, ok := PriceCents[p]; ok {
			price = &cents
		}
		plans = append(plans, CatalogPlan{
			ID:             p,
			Name:           PlanDisplayNames[p],
			PriceCents:     price,
			MonthlyCredits: CreditsForPlan(p),
			MaxMarkets:     GetLimit(p, LimitMaxMarkets),
			MaxBrands:      GetLimit(p, LimitMaxBrands),
			MaxEditors:     GetLimit(p, LimitMaxEditors),
			Features:       included,
			PerSeat:        PerSeatPlans[p],
			SelfServe:      selfServe[p],
		})
	}
	return PlanCatalog{
		Note:              planCatalogNote,
		TrialPlan:         DefaultTrialPlan,
		TrialDays:         DefaultTrialDays,
		TrialGrantCredits: FreeTrialGrantCredits,
		PaymentOpen:       SitePaymentOpen,
		FreeProjects:      FreeProjectAbuseCap,
		CreditPack:        CatalogPack{Credits: CreditPackCredits, PriceCents: CreditPackPriceCents},
		Plans:             plans,
	}
}

// featureList is a list of features in indented JSON, with a line for each one.
var featureList = regexp.MustCompile(`\[\s+"[^\[\]{}]*"\s+\]`)

// MarshalPlanCatalog returns the bytes of plans.json: two spaces of indentation,
// a newline at the end, and no HTML escaping. The generator writes them, and
// plans_gen_test.go compares them with the committed files.
func MarshalPlanCatalog() ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(BuildPlanCatalog()); err != nil {
		return nil, err
	}
	// The formatter of the repository keeps a short list on one line.
	return featureList.ReplaceAllFunc(buf.Bytes(), func(list []byte) []byte {
		features := bytes.Join(bytes.Fields(list[1:len(list)-1]), []byte(" "))
		return append(append([]byte("["), features...), ']')
	}), nil
}

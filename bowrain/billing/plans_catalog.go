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
	// PriceCents is the price of a month for a workspace in US cents. It is null for a
	// plan that is sold by hand.
	PriceCents     *int64    `json:"priceCents"`
	MonthlyCredits int64     `json:"monthlyCredits"` // -1 = unlimited, 0 = no recurring allowance
	MaxMembers     int       `json:"maxMembers"`     // -1 = unlimited
	MaxMarkets     int       `json:"maxMarkets"`     // -1 = unlimited
	MaxBrands      int       `json:"maxBrands"`      // -1 = unlimited
	Features       []Feature `json:"features"`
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
	PaymentOpen       bool          `json:"paymentOpen"` // see SitePaymentOpen
	CreditPack        CatalogPack   `json:"creditPack"`
	Plans             []CatalogPlan `json:"plans"`
}

// SitePaymentOpen is what the website states about payment. An administrator opens
// payment with the switch in ctrl, and the website is built before that. Set this to
// true, generate plans.json and release the website on the day payment opens. The
// pricing section and the docs page on billing then leave out the texts on the time
// before it. The app reads the switch itself. All steps of that day are in
// docs/internals/opening-payment.md.
const SitePaymentOpen = false

const planCatalogNote = "GENERATED from bowrain/billing/plans.go by `go generate ./billing` in the bowrain module (directives in billing/gen.go). Do not edit by hand: change plans.go and generate the file again."

// BuildPlanCatalog returns the catalog, with the plans from the lowest to the
// highest.
func BuildPlanCatalog() PlanCatalog {
	catalog := make([]CatalogPlan, 0, len(plans))
	for _, p := range plans {
		var price *int64
		if p.SelfServe() {
			price = &p.PriceCents
		}
		catalog = append(catalog, CatalogPlan{
			ID: p.ID, Name: p.Name, PriceCents: price, MonthlyCredits: p.MonthlyCredits,
			MaxMembers: p.MaxMembers, MaxMarkets: p.MaxMarkets, MaxBrands: p.MaxBrands,
			Features: p.Features, SelfServe: p.SelfServe(),
		})
	}
	return PlanCatalog{
		Note:              planCatalogNote,
		TrialPlan:         DefaultTrialPlan,
		TrialDays:         DefaultTrialDays,
		TrialGrantCredits: FreeTrialGrantCredits,
		PaymentOpen:       SitePaymentOpen,
		CreditPack:        CatalogPack{Credits: CreditPackCredits, PriceCents: CreditPackPriceCents},
		Plans:             catalog,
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

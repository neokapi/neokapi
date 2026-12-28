package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// checkoutServer builds a Server whose Stripe client exists but whose price
// configuration is under the test's control. Its Stripe account is empty, so an
// assertion about a rejected request is reached before the handler talks to
// Stripe: validation happens server-side, not at Stripe.
func checkoutServer(t *testing.T, cfg Config) *Server {
	t.Helper()
	account := stripetest.New()
	t.Cleanup(account.Close)
	authStore := newMockAuthStoreForBilling()
	authStore.workspaces["ws-1"] = &platauth.Workspace{ID: "ws-1", Plan: "free"}
	return &Server{
		Config:         cfg,
		BillingStore:   &mockBillingStore{},
		StripeClient:   billing.NewStripeClient("sk_test_fake", billing.WithStripeAPI(account.URL)),
		PlatformConfig: openedPayment(),
		AuthStore:      authStore,
	}
}

func checkoutRequest(t *testing.T, s *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	return checkoutRequestIn(t, s, "ws-1", body)
}

func checkoutRequestIn(t *testing.T, s *Server, wsID, body string) *httptest.ResponseRecorder {
	t.Helper()
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/billing/checkout", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("workspace_id", wsID)
	c.Set("workspace_role", platauth.RoleOwner)
	setCallerPermissions(c, platauth.PermAll)
	require.NoError(t, s.HandleCreateCheckout(c))
	return rec
}

// The checkout endpoint used to forward any client-supplied price_id straight to
// Stripe: an authenticated owner could check out against *any* price in the
// Stripe account, including a $0 one, and get the plan attached to it. The field
// no longer exists — a body carrying only price_id names no plan and is rejected
// without Stripe ever being called.
func TestCreateCheckout_ClientSuppliedPriceIDIsRejected(t *testing.T) {
	s := checkoutServer(t, Config{StripeTeamPriceID: "price_team"})

	rec := checkoutRequest(t, s, `{"price_id":"price_attacker_chose_this","success_url":"https://x/ok"}`)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "unknown plan")
}

func TestCreateCheckout_UnknownPlanIsRejected(t *testing.T) {
	s := checkoutServer(t, Config{StripeTeamPriceID: "price_team"})

	for _, plan := range []string{"", "free", "enterprise", "pro", "TEAM"} {
		rec := checkoutRequest(t, s, `{"plan":"`+plan+`","success_url":"https://x/ok"}`)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "plan %q must not be self-serve purchasable", plan)
	}
}

// A plan whose price this deployment has not configured is not purchasable. It
// must say so rather than send an empty price to Stripe.
func TestCreateCheckout_UnconfiguredPlanIsNotPurchasable(t *testing.T) {
	s := checkoutServer(t, Config{}) // no team price

	rec := checkoutRequest(t, s, `{"plan":"team","success_url":"https://x/ok"}`)

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, rec.Body.String(), "not purchasable")
}

func TestCreateCheckout_SuccessURLRequired(t *testing.T) {
	s := checkoutServer(t, Config{StripeTeamPriceID: "price_team"})

	rec := checkoutRequest(t, s, `{"plan":"team"}`)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "success_url")
}

// Only an owner may spend the workspace's money.
func TestCreateCheckout_RequiresOwner(t *testing.T) {
	s := checkoutServer(t, Config{StripeTeamPriceID: "price_team"})

	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/billing/checkout",
		strings.NewReader(`{"plan":"team","success_url":"https://x/ok"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("workspace_id", "ws-1")
	c.Set("workspace_role", platauth.RoleViewer)

	_ = s.HandleCreateCheckout(c)
	assert.NotEqual(t, http.StatusOK, rec.Code)
}

func decodePlans(t *testing.T, rec *httptest.ResponseRecorder) map[billing.Plan]billing.PlanInfo {
	t.Helper()
	var resp struct {
		Plans      []billing.PlanInfo `json:"plans"`
		CreditPack struct {
			Credits     int64 `json:"credits"`
			Purchasable bool  `json:"purchasable"`
		} `json:"credit_pack"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	byID := map[billing.Plan]billing.PlanInfo{}
	for _, p := range resp.Plans {
		byID[p.ID] = p
	}
	return byID
}

func listPlans(t *testing.T, s *Server) *httptest.ResponseRecorder {
	t.Helper()
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/billing/plans", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("workspace_id", "ws-1")
	setCallerPermissions(c, platauth.PermViewContent)
	require.NoError(t, s.HandleListPlans(c))
	assert.Equal(t, http.StatusOK, rec.Code)
	return rec
}

// The client renders upgrade buttons from this endpoint, so "purchasable" must
// mean the price actually exists in this deployment's configuration.
func TestListPlans_PurchasableFollowsConfiguredPrices(t *testing.T) {
	unsold := decodePlans(t, listPlans(t, checkoutServer(t, Config{})))
	assert.False(t, unsold[billing.PlanTeam].Purchasable, "no team price configured")

	plans := decodePlans(t, listPlans(t, checkoutServer(t, Config{StripeTeamPriceID: "price_team"})))

	assert.Len(t, plans, 3)
	assert.True(t, plans[billing.PlanTeam].Purchasable)
	assert.False(t, plans[billing.PlanFree].Purchasable, "free is the downgrade target, not a purchase")
	assert.False(t, plans[billing.PlanEnterprise].Purchasable, "enterprise is sold by hand")

	assert.Equal(t, int64(billing.TeamCreditsPerEditor), plans[billing.PlanTeam].MonthlyCredits)
	assert.Equal(t, int64(0), plans[billing.PlanFree].MonthlyCredits, "free has no recurring allowance")
	assert.True(t, plans[billing.PlanTeam].PerSeat)
	assert.Equal(t, 1, plans[billing.PlanFree].MaxEditors)
	assert.Equal(t, -1, plans[billing.PlanTeam].MaxEditors)
}

// With no Stripe at all (self-hosted, or prod before provisioning) nothing is
// purchasable — the UI shows no upgrade buttons rather than buttons that 503.
func TestListPlans_NoStripeMeansNothingPurchasable(t *testing.T) {
	s := &Server{
		Config:       Config{StripeTeamPriceID: "price_team"},
		BillingStore: &mockBillingStore{},
	}

	plans := decodePlans(t, listPlans(t, s))

	for _, p := range plans {
		assert.False(t, p.Purchasable, "plan %s must not be purchasable without a Stripe client", p.ID)
	}
}

// The Billing page shows how many projects a workspace can have on a server that puts
// every workspace on Free. The number is beside the plans: no plan sells more projects
// (see TestProjectCapIsNotAPlanFeature).
func TestListPlans_HasTheProjectsOfFree(t *testing.T) {
	limit := func(plan billing.Plan) *int {
		var resp struct {
			FreeProjectLimit *int `json:"free_project_limit"`
		}
		rec := listPlans(t, checkoutServer(t, Config{WorkspacePlan: plan}))
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		return resp.FreeProjectLimit
	}
	if got := limit(billing.PlanFree); assert.NotNil(t, got) {
		assert.Equal(t, billing.ProjectAbuseCap(billing.PlanFree), *got)
	}
	assert.Nil(t, limit(""), "a workspace has a trial or a subscription, and neither has a limit")
	assert.Nil(t, limit(billing.PlanEnterprise))
}

func TestListPlans_MarksCurrentPlan(t *testing.T) {
	s := checkoutServer(t, Config{StripeTeamPriceID: "price_team"})
	s.BillingStore = &mockBillingStore{
		sub: &billing.Subscription{WorkspaceID: "ws-1", Plan: billing.PlanTeam, Status: "active"},
	}

	plans := decodePlans(t, listPlans(t, s))

	assert.True(t, plans[billing.PlanTeam].Current)
	assert.False(t, plans[billing.PlanFree].Current)
}

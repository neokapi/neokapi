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

// checkoutServer builds a Server whose Stripe account has the prices of these plans.
func checkoutServer(t *testing.T, sold ...billing.Plan) *Server {
	t.Helper()
	account := stripetest.New()
	t.Cleanup(account.Close)
	for _, plan := range sold {
		account.AddPrice("price_"+string(plan), string(plan), int(plan.Spec().PriceCents))
	}
	authStore := newMockAuthStoreForBilling()
	authStore.workspaces["ws-1"] = &platauth.Workspace{ID: "ws-1", Plan: "free"}
	return &Server{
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
	if err := s.HandleCreateCheckout(c); err != nil {
		require.ErrorIs(t, err, errAnswered)
	}
	return rec
}

// The checkout endpoint used to forward any client-supplied price_id straight to
// Stripe: an authenticated owner could check out against *any* price in the
// Stripe account, including a $0 one, and get the plan attached to it. The field
// no longer exists — a body carrying only price_id names no plan and is rejected
// without Stripe ever being called.
func TestCreateCheckout_ClientSuppliedPriceIDIsRejected(t *testing.T) {
	s := checkoutServer(t, billing.PlanTeam)

	rec := checkoutRequest(t, s, `{"price_id":"price_attacker_chose_this","success_url":"https://x/ok"}`)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "unknown plan")
}

func TestCreateCheckout_UnknownPlanIsRejected(t *testing.T) {
	s := checkoutServer(t, billing.PlanTeam)

	for _, plan := range []string{"", "free", "enterprise", "starter", "TEAM"} {
		rec := checkoutRequest(t, s, `{"plan":"`+plan+`","success_url":"https://x/ok"}`)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "plan %q must not be self-serve purchasable", plan)
	}
}

// A plan without a price in the Stripe account is not purchasable.
func TestCreateCheckout_UnconfiguredPlanIsNotPurchasable(t *testing.T) {
	s := checkoutServer(t, billing.PlanTeam)

	rec := checkoutRequest(t, s, `{"plan":"pro","success_url":"https://x/ok"}`)

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, rec.Body.String(), "not purchasable")
}

func TestCreateCheckout_SuccessURLRequired(t *testing.T) {
	s := checkoutServer(t, billing.PlanTeam)

	rec := checkoutRequest(t, s, `{"plan":"team"}`)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "success_url")
}

// Only an owner may spend the workspace's money.
func TestCreateCheckout_RequiresOwner(t *testing.T) {
	s := checkoutServer(t, billing.PlanTeam)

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
// mean that the Stripe account has the price.
func TestListPlans_PurchasableFollowsThePrices(t *testing.T) {
	unsold := decodePlans(t, listPlans(t, checkoutServer(t)))
	assert.False(t, unsold[billing.PlanTeam].Purchasable, "the account has no price")

	plans := decodePlans(t, listPlans(t, checkoutServer(t, billing.PlanTeam)))

	assert.Len(t, plans, 3, "no plan is not on the list")
	assert.True(t, plans[billing.PlanTeam].Purchasable)
	assert.False(t, plans[billing.PlanPro].Purchasable, "the account has no price for Pro")
	assert.False(t, plans[billing.PlanEnterprise].Purchasable, "enterprise is sold by hand")

	assert.Equal(t, int64(billing.TeamMonthlyCredits), plans[billing.PlanTeam].MonthlyCredits)
	assert.Equal(t, billing.Unlimited, plans[billing.PlanTeam].MaxMembers)
	assert.Equal(t, 1, plans[billing.PlanPro].MaxMembers)
}

// With no Stripe at all (self-hosted, or prod before provisioning) nothing is
// purchasable — the UI shows no upgrade buttons rather than buttons that 503.
func TestListPlans_NoStripeMeansNothingPurchasable(t *testing.T) {
	s := &Server{
		BillingStore:   &mockBillingStore{},
		PlatformConfig: openedPayment(),
	}

	plans := decodePlans(t, listPlans(t, s))

	for _, p := range plans {
		assert.False(t, p.Purchasable, "plan %s must not be purchasable without a Stripe client", p.ID)
	}
}

func TestListPlans_MarksCurrentPlan(t *testing.T) {
	s := checkoutServer(t, billing.PlanTeam)
	s.BillingStore = &mockBillingStore{
		sub: &billing.Subscription{WorkspaceID: "ws-1", Plan: billing.PlanTeam, Status: "active"},
	}

	plans := decodePlans(t, listPlans(t, s))

	assert.True(t, plans[billing.PlanTeam].Current)
	assert.False(t, plans[billing.PlanNone].Current)
}

package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockBillingStore implements billing.BillingStore for handler tests.
type mockBillingStore struct {
	sub          *billing.Subscription
	alloc        *billing.CreditAllocation
	ledger       []billing.LedgerEntry
	overrides    []billing.FeatureOverride
	notes        []billing.WorkspaceNote
	upsells      []billing.UpsellOpportunity
	metrics      *billing.PlatformMetrics
	events       []billing.BillingEvent
	subs         []*billing.Subscription
	allOverrides []billing.FeatureOverride

	grantedAmount int64
	grantedSource string
	upsertedSub   *billing.Subscription
	// stripeCustomer is what SetStripeCustomer stored.
	stripeCustomer string
	addedNote      *billing.WorkspaceNote
	setOverride    *billing.FeatureOverride
	recordedEvts   []*billing.BillingEvent

	// spendable is what CheckCredits reports (the full multi-bucket balance).
	spendable int64
	// grantSetsAlloc makes a plan GrantCredits publish the allocation, like
	// the real store does.
	grantSetsAlloc bool
}

func (m *mockBillingStore) GetSubscription(_ context.Context, workspaceID string) (*billing.Subscription, error) {
	if m.sub != nil {
		return m.sub, nil
	}
	for _, sub := range m.subs {
		if sub.WorkspaceID == workspaceID {
			return sub, nil
		}
	}
	return nil, fmt.Errorf("get subscription: %w", sql.ErrNoRows)
}
func (m *mockBillingStore) UpsertSubscription(_ context.Context, sub *billing.Subscription) error {
	m.upsertedSub = sub
	return nil
}
func (m *mockBillingStore) StartTrial(_ context.Context, _ string, sub *billing.Subscription, _ int64) (bool, bool, error) {
	m.upsertedSub = sub
	return true, true, nil
}
func (m *mockBillingStore) OfferTrial(context.Context, string, string) (bool, error) {
	return false, nil
}
func (m *mockBillingStore) TakeTrialOffer(context.Context, string, string, int64) (bool, error) {
	return true, nil
}
func (m *mockBillingStore) TrialCredits(context.Context, string) (int64, error) { return 0, nil }
func (m *mockBillingStore) SetPlannedSeats(_ context.Context, _ string, seats int) error {
	m.sub.PlannedSeats = seats
	return nil
}
func (m *mockBillingStore) SetStripeCustomer(_ context.Context, _, customerID string) error {
	m.stripeCustomer = customerID
	return nil
}
func (m *mockBillingStore) LockBilling(context.Context, string) (func(), error) {
	return func() {}, nil
}
func (m *mockBillingStore) MarkStripeEventProcessed(_ context.Context, _, _ string) (bool, error) {
	return false, nil
}
func (m *mockBillingStore) UnmarkStripeEvent(_ context.Context, _ string) error {
	return nil
}
func (m *mockBillingStore) ListSubscriptions(_ context.Context, _, _ int) ([]*billing.Subscription, error) {
	return m.subs, nil
}
func (m *mockBillingStore) GetCurrentAllocation(_ context.Context, _ string) (*billing.CreditAllocation, error) {
	if m.alloc == nil {
		return nil, fmt.Errorf("get current allocation: %w", sql.ErrNoRows)
	}
	return m.alloc, nil
}
func (m *mockBillingStore) DeductCredits(context.Context, string, int64, string, string) error {
	return nil
}
func (m *mockBillingStore) CheckCredits(context.Context, string) (int64, error) {
	return m.spendable, nil
}
func (m *mockBillingStore) GrantCredits(_ context.Context, _ string, amount int64, source string) error {
	m.grantedAmount = amount
	m.grantedSource = source
	if m.grantSetsAlloc {
		// Mirror the real store: after a plan grant, the current allocation
		// exists (so EnsureMonthlyAllocation's re-read finds it).
		m.alloc = &billing.CreditAllocation{
			CreditsTotal: amount,
			PeriodStart:  billing.MonthStart(time.Now().UTC()),
			PeriodEnd:    billing.MonthEnd(time.Now().UTC()),
			Source:       billing.SourcePlan,
		}
	}
	return nil
}
func (m *mockBillingStore) GrantPaidCredits(context.Context, billing.PaidCredits) (bool, error) {
	return false, nil
}

func (m *mockBillingStore) GrantPurchasedCredits(_ context.Context, _ string, amount int64, _ string) (bool, error) {
	m.grantedAmount = amount
	m.grantedSource = billing.SourcePurchased
	return true, nil
}
func (m *mockBillingStore) HasTrialCredits(context.Context, string) (bool, error) {
	return true, nil
}
func (m *mockBillingStore) GrantTrialCredits(_ context.Context, _ string, amount int64) (bool, error) {
	m.grantedAmount = amount
	m.grantedSource = billing.SourceTrial
	return true, nil
}
func (m *mockBillingStore) GetLedger(_ context.Context, _ string, _, _ time.Time) ([]billing.LedgerEntry, error) {
	return m.ledger, nil
}

// GetLedgerPage filters and pages m.ledger the way the SQL does, so a handler
// test sees real paging rather than the whole slice.
func (m *mockBillingStore) GetLedgerPage(_ context.Context, _ string, q billing.LedgerQuery) (*billing.LedgerPage, error) {
	var matched []billing.LedgerEntry
	for _, e := range m.ledger {
		if q.Operation == "" || e.Operation == q.Operation {
			matched = append(matched, e)
		}
	}
	page := &billing.LedgerPage{Total: len(matched), Limit: q.Limit, Offset: q.Offset}
	if q.Offset < len(matched) {
		page.Entries = matched[q.Offset:min(q.Offset+q.Limit, len(matched))]
	}
	return page, nil
}

func (m *mockBillingStore) GetUsageByOperation(_ context.Context, _ string, _, _ time.Time) (map[string]int64, error) {
	byOp := make(map[string]int64)
	for _, e := range m.ledger {
		if e.Amount < 0 {
			byOp[e.Operation] += -e.Amount
		}
	}
	return byOp, nil
}

func (m *mockBillingStore) GetNetByOperation(_ context.Context, _ string, _, _ time.Time) (map[string]int64, error) {
	byOp := make(map[string]int64)
	for _, e := range m.ledger {
		byOp[e.Operation] += e.Amount
	}
	return byOp, nil
}
func (m *mockBillingStore) GetFeatureOverrides(_ context.Context, _ string) ([]billing.FeatureOverride, error) {
	return m.overrides, nil
}
func (m *mockBillingStore) ListAllFeatureOverrides(_ context.Context) ([]billing.FeatureOverride, error) {
	return m.allOverrides, nil
}
func (m *mockBillingStore) SetFeatureOverride(_ context.Context, o *billing.FeatureOverride) error {
	m.setOverride = o
	return nil
}
func (m *mockBillingStore) DeleteFeatureOverride(context.Context, string, billing.Feature) error {
	return nil
}
func (m *mockBillingStore) ListNotes(_ context.Context, _ string) ([]billing.WorkspaceNote, error) {
	return m.notes, nil
}
func (m *mockBillingStore) AddNote(_ context.Context, n *billing.WorkspaceNote) error {
	m.addedNote = n
	return nil
}
func (m *mockBillingStore) GetUpsellOpportunities(_ context.Context) ([]billing.UpsellOpportunity, error) {
	return m.upsells, nil
}
func (m *mockBillingStore) GetPlatformMetrics(_ context.Context) (*billing.PlatformMetrics, error) {
	if m.metrics == nil {
		return nil, assert.AnError
	}
	return m.metrics, nil
}
func (m *mockBillingStore) ListBillingEvents(_ context.Context, _, _ int, _ string) ([]billing.BillingEvent, error) {
	return m.events, nil
}
func (m *mockBillingStore) RecordBillingEvent(_ context.Context, evt *billing.BillingEvent) error {
	m.recordedEvts = append(m.recordedEvts, evt)
	return nil
}

func newBillingTestServer(store billing.BillingStore) *Server {
	return &Server{
		BillingStore: store,
	}
}

// MonthlyAllocationMiddleware routes each workspace to the right credit
// machinery: paid plans get the month's plan allocation; without one, and in a trial,
// it checks the one-time credits instead, which are the credits of the account.
func TestMonthlyAllocationMiddleware_Dispatch(t *testing.T) {
	var checked []string
	run := func(store *mockBillingStore, plan string) {
		checked = nil
		e := echo.New()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		c.Set("workspace_id", "ws-1")
		c.Set("workspace_plan", plan)
		handler := MonthlyAllocationMiddleware(store, func(_ context.Context, wsID, plan string) string {
			checked = append(checked, wsID)
			return plan
		})(func(c *echo.Context) error {
			return c.String(http.StatusOK, "ok")
		})
		require.NoError(t, handler(c))
	}

	t.Run("a workspace without a plan checks the one-time credits, never a plan allocation", func(t *testing.T) {
		store := &mockBillingStore{}
		run(store, string(billing.PlanNone))
		assert.Equal(t, []string{"ws-1"}, checked)
		assert.Empty(t, store.grantedSource)
	})

	t.Run("a plan without a payment gets the credits of each month", func(t *testing.T) {
		store := &mockBillingStore{
			sub:            &billing.Subscription{WorkspaceID: "ws-1", Plan: billing.PlanTeam, Status: "active"},
			grantSetsAlloc: true,
		}
		run(store, "team")
		assert.Equal(t, billing.SourcePlan, store.grantedSource)
		assert.Equal(t, int64(billing.TeamCreditsPerEditor), store.grantedAmount)
		assert.Empty(t, checked)
	})

	t.Run("trialing paid plan has the one-time credits, not the paid allowance", func(t *testing.T) {
		store := &mockBillingStore{
			sub: &billing.Subscription{WorkspaceID: "ws-1", Plan: billing.PlanTeam, Status: "trialing"},
		}
		run(store, "team")
		assert.Equal(t, []string{"ws-1"}, checked)
		assert.Empty(t, store.grantedSource, "a trialing subscription must not mint the paid monthly allocation")
	})

	t.Run("a subscription in Stripe gets no credits from a request", func(t *testing.T) {
		for _, status := range []string{"active", "past_due"} {
			store := &mockBillingStore{
				sub: &billing.Subscription{WorkspaceID: "ws-1", Plan: billing.PlanTeam, Status: status, StripeSubscriptionID: "sub_1"},
			}
			run(store, "team")
			assert.Empty(t, store.grantedSource, status)
		}
	})

	t.Run("existing allocation grants nothing", func(t *testing.T) {
		now := time.Now().UTC()
		store := &mockBillingStore{
			alloc: &billing.CreditAllocation{
				CreditsTotal: billing.TeamCreditsPerEditor,
				PeriodStart:  billing.MonthStart(now),
				PeriodEnd:    billing.MonthEnd(now),
				Source:       billing.SourcePlan,
			},
		}
		run(store, "team")
		assert.Empty(t, store.grantedSource, "an existing month allocation must not re-grant")
		assert.Empty(t, checked)
	})
}

func TestHandleGetBilling_NilStore(t *testing.T) {
	s := &Server{}
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/billing", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	setCallerPermissions(c, platauth.PermViewContent)
	err := s.HandleGetBilling(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestHandleGetBilling_FreePlan(t *testing.T) {
	store := &mockBillingStore{}
	s := newBillingTestServer(store)

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/billing", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("workspace_id", "ws-1")

	setCallerPermissions(c, platauth.PermViewContent)
	err := s.HandleGetBilling(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, "free", resp["plan"])
	assert.Equal(t, "active", resp["status"])
}

// unreadableSubscription is a store whose subscription cannot be read.
type unreadableSubscription struct{ *mockBillingStore }

func (unreadableSubscription) GetSubscription(context.Context, string) (*billing.Subscription, error) {
	return nil, errors.New("the database is away")
}

// A paid workspace must not show up as one without a plan when its plan cannot be read.
func TestHandleGetBilling_UnreadableSubscription(t *testing.T) {
	s := newBillingTestServer(unreadableSubscription{&mockBillingStore{}})
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/billing", nil), rec)
	c.Set("workspace_id", "ws-1")
	setCallerPermissions(c, platauth.PermViewContent)
	require.ErrorContains(t, s.HandleGetBilling(c), "the database is away")
	assert.Empty(t, rec.Body.String())
}

func TestHandleGetBilling_WithSubscription(t *testing.T) {
	now := time.Now().UTC()
	store := &mockBillingStore{
		sub: &billing.Subscription{
			WorkspaceID: "ws-1",
			Plan:        billing.PlanTeam,
			Status:      "active",
		},
		alloc: &billing.CreditAllocation{
			CreditsTotal: 500000,
			CreditsUsed:  123000,
			PeriodStart:  billing.MonthStart(now),
			PeriodEnd:    billing.MonthEnd(now),
		},
	}
	s := newBillingTestServer(store)

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/billing", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("workspace_id", "ws-1")

	setCallerPermissions(c, platauth.PermViewContent)
	err := s.HandleGetBilling(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, "team", resp["plan"])
	assert.Equal(t, float64(500000), resp["credits_total"])
	assert.Equal(t, float64(123000), resp["credits_used"])
	assert.Equal(t, float64(377000), resp["credits_remaining"])
	assertDate(t, billing.MonthStart(now), resp["credits_from"])
	assertDate(t, billing.MonthEnd(now), resp["next_credits_at"])
	assert.NotContains(t, resp, "credits_until")
}

func assertDate(t *testing.T, want time.Time, got any) {
	t.Helper()
	text, _ := got.(string)
	at, err := time.Parse(time.RFC3339, text)
	require.NoError(t, err)
	assert.True(t, want.Equal(at), "%s, and not %s", at, want)
}

// The credits of a subscription are for the period that is paid. The response has the
// date of the next ones only when it is known.
func TestHandleGetBilling_DatesOfAPaidPeriod(t *testing.T) {
	from := time.Now().UTC().Truncate(time.Second).AddDate(0, 0, -10)
	to := from.AddDate(0, 1, 0)
	for name, tc := range map[string]struct {
		status      string
		cancelAt    *time.Time
		next, until *time.Time
		old         time.Time // the date for desktop apps up to 1.6.0
	}{
		"paid":             {status: "active", next: &to, old: to},
		"cancelled":        {status: "active", cancelAt: &to, until: &to, old: to},
		"a payment is due": {status: "past_due", old: billing.MonthEnd(time.Now())},
	} {
		t.Run(name, func(t *testing.T) {
			s := newBillingTestServer(&mockBillingStore{
				sub:   &billing.Subscription{WorkspaceID: "ws-1", Plan: billing.PlanTeam, Status: tc.status, StripeSubscriptionID: "sub_1", CancelAt: tc.cancelAt},
				alloc: &billing.CreditAllocation{CreditsTotal: 3_000_000, PeriodStart: from, PeriodEnd: to, Source: billing.SourcePayment},
			})
			rec := httptest.NewRecorder()
			c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/billing", nil), rec)
			c.Set("workspace_id", "ws-1")
			setCallerPermissions(c, platauth.PermViewContent)
			require.NoError(t, s.HandleGetBilling(c))
			var resp map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
			assertDate(t, from, resp["credits_from"])
			for key, want := range map[string]*time.Time{"next_credits_at": tc.next, "credits_until": tc.until} {
				if want == nil {
					assert.NotContains(t, resp, key)
				} else {
					assertDate(t, *want, resp[key])
				}
			}
			assertDate(t, tc.old, resp["month_resets_at"])
		})
	}
}

// A workspace in a trial has no monthly credits. The response has the balance that it
// can spend, which is what is left of the one-time credits, for the Billing page.
func TestHandleGetBilling_ATrialShowsItsBalance(t *testing.T) {
	store := &mockBillingStore{spendable: 200_000}
	s := newBillingTestServer(store)

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/billing", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("workspace_id", "ws-1")

	setCallerPermissions(c, platauth.PermViewContent)
	err := s.HandleGetBilling(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, "free", resp["plan"])
	assert.Equal(t, float64(0), resp["credits_total"], "no recurring plan bucket on Free")
	assert.Equal(t, float64(200_000), resp["spendable_credits"], "the trial grant is the spendable balance")
}

func TestHandleGetBillingUsage_NilStore(t *testing.T) {
	s := &Server{}
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/billing/usage", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	setCallerPermissions(c, platauth.PermViewContent)
	err := s.HandleGetBillingUsage(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestHandleGetBillingUsage_WithEntries(t *testing.T) {
	store := &mockBillingStore{
		ledger: []billing.LedgerEntry{
			{Amount: -1000, Operation: "ai_translation"},
			{Amount: -500, Operation: "ai_translation"},
			{Amount: -200, Operation: "ai_flow_run"},
		},
	}
	s := newBillingTestServer(store)

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/billing/usage", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("workspace_id", "ws-1")

	setCallerPermissions(c, platauth.PermViewContent)
	err := s.HandleGetBillingUsage(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	usage := resp["usage_by_operation"].(map[string]any)
	assert.Equal(t, float64(1500), usage["ai_translation"])
	assert.Equal(t, float64(200), usage["ai_flow_run"])
}

// billingUsage drives HandleGetBillingUsage with the given query string.
func billingUsage(t *testing.T, s *Server, query string) map[string]any {
	t.Helper()
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/billing/usage"+query, nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("workspace_id", "ws-1")

	setCallerPermissions(c, platauth.PermViewContent)
	require.NoError(t, s.HandleGetBillingUsage(c))
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp
}

// The ledger view pages rather than downloading the workspace's whole credit
// history, and the usage breakdown stays whole-window whatever the page is.
func TestHandleGetBillingUsage_PagesAndFilters(t *testing.T) {
	store := &mockBillingStore{
		ledger: []billing.LedgerEntry{
			{ID: 1, Amount: -1000, Operation: "ai_translation"},
			{ID: 2, Amount: -500, Operation: "ai_translation"},
			{ID: 3, Amount: -200, Operation: "ai_flow_run"},
			{ID: 4, Amount: -100, Operation: "ai_flow_run"},
			{ID: 5, Amount: 50_000, Operation: "grant"},
		},
	}
	s := newBillingTestServer(store)

	t.Run("limit bounds the entries but not the total", func(t *testing.T) {
		resp := billingUsage(t, s, "?limit=2")
		assert.Len(t, resp["entries"], 2)
		assert.Equal(t, float64(5), resp["total"])
		assert.Equal(t, float64(2), resp["limit"])
		assert.Equal(t, float64(0), resp["offset"])
	})

	t.Run("offset moves the window", func(t *testing.T) {
		resp := billingUsage(t, s, "?limit=2&offset=4")
		require.Len(t, resp["entries"], 1)
		entry := resp["entries"].([]any)[0].(map[string]any)
		assert.Equal(t, "grant", entry["operation"])
	})

	t.Run("operation narrows entries and total", func(t *testing.T) {
		resp := billingUsage(t, s, "?operation=ai_flow_run")
		assert.Len(t, resp["entries"], 2)
		assert.Equal(t, float64(2), resp["total"])
	})

	t.Run("the breakdown covers the window, not the page", func(t *testing.T) {
		resp := billingUsage(t, s, "?limit=1&operation=ai_flow_run")
		require.Len(t, resp["entries"], 1)
		usage := resp["usage_by_operation"].(map[string]any)
		assert.Equal(t, float64(1500), usage["ai_translation"])
		assert.Equal(t, float64(300), usage["ai_flow_run"])
	})

	// The spend breakdown's key set is not the window's operation vocabulary:
	// summing debits only, it never names the grant, and a client deriving the
	// ledger's operation filter from it could not offer the operation the row
	// underneath displays.
	t.Run("the signed breakdown names every operation, spend names only spend", func(t *testing.T) {
		resp := billingUsage(t, s, "")
		usage := resp["usage_by_operation"].(map[string]any)
		net := resp["net_by_operation"].(map[string]any)

		assert.NotContains(t, usage, "grant")
		assert.Equal(t, float64(50_000), net["grant"], "a credit keeps its sign")
		assert.Equal(t, float64(-1500), net["ai_translation"], "a debit keeps its sign")
		assert.ElementsMatch(t,
			[]string{"ai_translation", "ai_flow_run", "grant"},
			slices.Collect(maps.Keys(net)))
	})

	t.Run("an over-large limit is clamped", func(t *testing.T) {
		resp := billingUsage(t, s, "?limit=100000")
		assert.Equal(t, float64(billing.MaxLedgerPageSize), resp["limit"])
	})

	t.Run("an empty page serializes as a list, not null", func(t *testing.T) {
		resp := billingUsage(t, s, "?offset=99")
		assert.Equal(t, []any{}, resp["entries"])
	})
}

func TestHandleCreateCheckout_NilStripe(t *testing.T) {
	s := &Server{}
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/billing/checkout", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	err := s.HandleCreateCheckout(c)
	require.ErrorIs(t, err, errAnswered)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestHandleCreatePortal_NilStripe(t *testing.T) {
	s := &Server{}
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/billing/portal", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	err := s.HandleCreatePortal(c)
	require.ErrorIs(t, err, errAnswered)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestHandleGetInvoices_NilStripe(t *testing.T) {
	s := &Server{}
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/billing/invoices", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set("workspace_role", platauth.RoleOwner)
	setCallerPermissions(c, platauth.PermAll)

	err := s.HandleGetInvoices(c)
	require.ErrorIs(t, err, errAnswered)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestHandleStripeWebhook_NilHandler(t *testing.T) {
	s := &Server{}
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/stripe", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	err := s.HandleStripeWebhook(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestHandleStripeWebhook_MissingSignature(t *testing.T) {
	store := &mockBillingStore{}
	s := &Server{
		WebhookHandler: billing.NewWebhookHandler(store, "whsec_test"),
	}

	e := echo.New()
	body := `{"type": "test"}`
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/stripe", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	err := s.HandleStripeWebhook(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

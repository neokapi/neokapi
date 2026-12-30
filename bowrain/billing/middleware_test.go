package billing

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/analytics"
)

func TestPlanGuard(t *testing.T) {
	tests := []struct {
		name       string
		plan       string
		feature    Feature
		overrides  map[Feature]bool
		wantStatus int
	}{
		{"team allowed git connectors", "team", FeatureConnectorsGit, nil, http.StatusOK},
		{"free blocked git connectors", "free", FeatureConnectorsGit, nil, http.StatusForbidden},
		{"enterprise allowed sso", "enterprise", FeatureSSOSAML, nil, http.StatusOK},
		{"team blocked sso", "team", FeatureSSOSAML, nil, http.StatusForbidden},
		{"free with override allowed", "free", FeatureConnectorsGit, map[Feature]bool{FeatureConnectorsGit: true}, http.StatusOK},
		{"team with override revoked", "team", FeatureConnectorsGit, map[Feature]bool{FeatureConnectorsGit: false}, http.StatusForbidden},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := echo.New()
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c.Set(contextKeyWorkspacePlan, tt.plan)
			if tt.overrides != nil {
				c.Set("feature_overrides", tt.overrides)
			}

			handler := PlanGuard(tt.feature)(func(c *echo.Context) error {
				return c.String(http.StatusOK, "ok")
			})

			err := handler(c)
			if tt.wantStatus == http.StatusOK {
				require.NoError(t, err)
				assert.Equal(t, http.StatusOK, rec.Code)
			} else {
				require.NoError(t, err) // JSON response, not echo error
				assert.Equal(t, http.StatusForbidden, rec.Code)
			}
		})
	}
}

// mockBillingStore implements enough of BillingStore for QuotaGuard testing.
type mockBillingStore struct {
	remaining int64
	err       error
	sub       *Subscription
	// alloc is the credits of the plan. Without it, they are of this month.
	alloc *CreditAllocation
}

func (m *mockBillingStore) GetSubscription(context.Context, string) (*Subscription, error) {
	return m.sub, nil
}
func (m *mockBillingStore) UpsertSubscription(context.Context, *Subscription) error { return nil }
func (m *mockBillingStore) SetStripeCustomer(context.Context, string, string) error { return nil }
func (m *mockBillingStore) SetPlannedSeats(context.Context, string, int) error      { return nil }
func (m *mockBillingStore) LockBilling(context.Context, string) (func(), error) {
	return func() {}, nil
}
func (m *mockBillingStore) ListSubscriptions(context.Context, int, int) ([]*Subscription, error) {
	return nil, nil
}
func (m *mockBillingStore) GetCurrentAllocation(_ context.Context, _ string) (*CreditAllocation, error) {
	if m.err != nil {
		return nil, m.err
	}
	if m.alloc != nil {
		return m.alloc, nil
	}
	now := time.Now().UTC()
	total := m.remaining + 1000
	used := total - m.remaining
	if m.remaining <= 0 {
		total = 50000
		used = 50000
	}
	return &CreditAllocation{
		CreditsTotal: total,
		CreditsUsed:  used,
		PeriodStart:  MonthStart(now),
		PeriodEnd:    MonthEnd(now),
	}, nil
}
func (m *mockBillingStore) DeductCredits(context.Context, string, int64, string, string) error {
	return nil
}
func (m *mockBillingStore) CheckCredits(_ context.Context, _ string) (int64, error) {
	return m.remaining, m.err
}
func (m *mockBillingStore) GrantCredits(context.Context, string, int64, string) error { return nil }
func (m *mockBillingStore) GrantPaidCredits(context.Context, PaidCredits) (bool, error) {
	return false, nil
}

func (m *mockBillingStore) GrantPurchasedCredits(context.Context, string, int64, string) (bool, error) {
	return true, nil
}
func (m *mockBillingStore) StartTrial(context.Context, string, *Subscription, int64) (bool, bool, error) {
	return false, false, nil
}
func (m *mockBillingStore) OfferTrial(context.Context, string, string) (bool, error) {
	return false, nil
}
func (m *mockBillingStore) TakeTrialOffer(context.Context, string, string, int64) (bool, error) {
	return true, nil
}
func (m *mockBillingStore) TrialCredits(context.Context, string) (int64, error) { return 0, nil }
func (m *mockBillingStore) HasTrialCredits(context.Context, string) (bool, error) {
	return true, nil
}
func (m *mockBillingStore) GrantTrialCredits(context.Context, string, int64) (bool, error) {
	return true, nil
}
func (m *mockBillingStore) GetLedger(context.Context, string, time.Time, time.Time) ([]LedgerEntry, error) {
	return nil, nil
}
func (m *mockBillingStore) GetLedgerPage(context.Context, string, LedgerQuery) (*LedgerPage, error) {
	return &LedgerPage{}, nil
}
func (m *mockBillingStore) GetUsageByOperation(context.Context, string, time.Time, time.Time) (map[string]int64, error) {
	return nil, nil
}
func (m *mockBillingStore) GetNetByOperation(context.Context, string, time.Time, time.Time) (map[string]int64, error) {
	return nil, nil
}
func (m *mockBillingStore) GetFeatureOverrides(context.Context, string) ([]FeatureOverride, error) {
	return nil, nil
}
func (m *mockBillingStore) ListAllFeatureOverrides(context.Context) ([]FeatureOverride, error) {
	return nil, nil
}
func (m *mockBillingStore) SetFeatureOverride(context.Context, *FeatureOverride) error { return nil }
func (m *mockBillingStore) DeleteFeatureOverride(context.Context, string, Feature) error {
	return nil
}
func (m *mockBillingStore) ListNotes(context.Context, string) ([]WorkspaceNote, error) {
	return nil, nil
}
func (m *mockBillingStore) AddNote(context.Context, *WorkspaceNote) error { return nil }
func (m *mockBillingStore) GetUpsellOpportunities(context.Context) ([]UpsellOpportunity, error) {
	return nil, nil
}
func (m *mockBillingStore) GetPlatformMetrics(context.Context) (*PlatformMetrics, error) {
	return nil, nil
}
func (m *mockBillingStore) ListBillingEvents(context.Context, int, int, string) ([]BillingEvent, error) {
	return nil, nil
}
func (m *mockBillingStore) RecordBillingEvent(context.Context, *BillingEvent) error { return nil }
func (m *mockBillingStore) MarkStripeEventProcessed(context.Context, string, string) (bool, error) {
	return false, nil
}
func (m *mockBillingStore) UnmarkStripeEvent(context.Context, string) error { return nil }

func TestQuotaGuard(t *testing.T) {
	tests := []struct {
		name       string
		plan       string
		remaining  int64
		storeErr   error
		wantStatus int
	}{
		{"credits remaining allows request", "team", 10000, nil, http.StatusOK},
		{"credits exhausted blocks request", "team", 0, nil, http.StatusTooManyRequests},
		{"negative credits blocks request", "free", -100, nil, http.StatusTooManyRequests},
		{"enterprise always allowed", "enterprise", 0, nil, http.StatusOK},
		{"store error allows request", "team", 0, assert.AnError, http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &mockBillingStore{remaining: tt.remaining, err: tt.storeErr}

			e := echo.New()
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)
			c.Set(contextKeyWorkspacePlan, tt.plan)
			c.Set("workspace_id", "ws-123")

			handler := QuotaGuard(store, nil)(func(c *echo.Context) error {
				return c.String(http.StatusOK, "ok")
			})

			err := handler(c)
			require.NoError(t, err)
			assert.Equal(t, tt.wantStatus, rec.Code)
		})
	}
}

func TestGuardSyncCredits(t *testing.T) {
	for name, tc := range map[string]struct {
		plan      string
		remaining int64
		storeErr  error
		byo       bool
		refused   bool
	}{
		"credits left":             {plan: "team", remaining: 1},
		"no credits":               {plan: "team", refused: true},
		"more used than there was": {plan: "team", remaining: -100, refused: true},
		"on the workspace's key":   {plan: "team", byo: true},
		"enterprise":               {plan: "enterprise"},
		"no plan":                  {},
		"unreadable balance":       {plan: "team", storeErr: assert.AnError},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), rec)
			c.Set(contextKeyWorkspacePlan, tc.plan)
			c.Set("workspace_id", "ws-123")

			refused, err := GuardSyncCredits(c, &mockBillingStore{remaining: tc.remaining, err: tc.storeErr}, nil, tc.byo)

			require.NoError(t, err)
			assert.Equal(t, tc.refused, refused)
			assert.Equal(t, tc.refused, rec.Code == http.StatusTooManyRequests)
			assert.Equal(t, tc.refused, rec.Body.Len() > 0)
		})
	}
}

func TestQuotaGuard_RetryAfterHeader(t *testing.T) {
	store := &mockBillingStore{remaining: 0}

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set(contextKeyWorkspacePlan, "free")
	c.Set("workspace_id", "ws-123")

	handler := QuotaGuard(store, nil)(func(c *echo.Context) error {
		return c.String(http.StatusOK, "ok")
	})

	err := handler(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.NotEmpty(t, rec.Header().Get("Retry-After"))
}

// The response has the time of the next credits only when it is known. A trial has the
// features of Team and its credits once, and a payment that is due has no date.
func TestQuotaGuard_NextCredits(t *testing.T) {
	to := time.Now().UTC().Truncate(time.Second).AddDate(0, 0, 9)
	paid := &CreditAllocation{Source: SourcePayment, PeriodStart: to.AddDate(0, -1, 0), PeriodEnd: to}
	for _, tc := range []struct {
		plan   Plan
		status string
		stripe string
		alloc  *CreditAllocation
		next   time.Time
	}{
		{PlanNone, "active", "", nil, time.Time{}},
		{PlanTeam, "active", "", nil, MonthEnd(time.Now())},
		{PlanTeam, "trialing", "", nil, time.Time{}},
		{PlanTeam, "active", "sub_1", paid, to},
		{PlanTeam, "past_due", "sub_1", paid, time.Time{}},
	} {
		plan, has := tc.plan, !tc.next.IsZero()
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/", nil), rec)
		c.Set(contextKeyWorkspacePlan, string(plan))
		c.Set("workspace_id", "ws-123")
		store := &mockBillingStore{remaining: 0, alloc: tc.alloc, sub: &Subscription{Plan: plan, Status: tc.status, StripeSubscriptionID: tc.stripe}}
		handler := QuotaGuard(store, nil)(func(c *echo.Context) error {
			return c.String(http.StatusOK, "ok")
		})
		require.NoError(t, handler(c))
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
		assert.Equal(t, has, strings.Contains(rec.Body.String(), `"resets_at"`), "%s %s: %s", plan, tc.status, rec.Body)
		if has {
			assert.Contains(t, rec.Body.String(), `"resets_at":"`+tc.next.Format(time.RFC3339)+`"`)
			assert.Equal(t, tc.next.Format(time.RFC1123), rec.Header().Get("Retry-After"))
		}
	}
}

// The response offers to buy credits only on a server that sells them.
func TestCreditsExhausted_OffersOnlyWhatIsSold(t *testing.T) {
	const buy = "The owner can get more on the Billing page."
	guards := map[string]func(c *echo.Context, sells func(*echo.Context) bool) error{
		"QuotaGuard": func(c *echo.Context, sells func(*echo.Context) bool) error {
			return QuotaGuard(&mockBillingStore{}, sells)(func(*echo.Context) error { return nil })(c)
		},
		"GuardSyncCredits": func(c *echo.Context, sells func(*echo.Context) bool) error {
			_, err := GuardSyncCredits(c, &mockBillingStore{}, sells, false)
			return err
		},
	}
	for name, guard := range guards {
		for _, sells := range []bool{true, false} {
			rec := httptest.NewRecorder()
			c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), rec)
			c.Set(contextKeyWorkspacePlan, string(PlanTeam))
			c.Set("workspace_id", "ws-123")
			require.NoError(t, guard(c, func(*echo.Context) bool { return sells }))
			require.Equal(t, http.StatusTooManyRequests, rec.Code)
			assert.Equal(t, sells, strings.Contains(rec.Body.String(), buy), "%s: %s", name, rec.Body)
			assert.Equal(t, sells, strings.Contains(rec.Body.String(), `"can_buy":true`), "%s: %s", name, rec.Body)
		}
	}
}

func TestQuotaGuard_OnBlockCallbackFired(t *testing.T) {
	store := &mockBillingStore{remaining: 0}

	var capturedEvent string
	var capturedWsID string
	var capturedProps map[string]any
	onBlock := func(event string, wsID string, props map[string]any) {
		capturedEvent = event
		capturedWsID = wsID
		capturedProps = props
	}

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/test-path", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set(contextKeyWorkspacePlan, "team")
	c.Set("workspace_id", "ws-456")

	handler := QuotaGuard(store, nil, onBlock)(func(c *echo.Context) error {
		return c.String(http.StatusOK, "ok")
	})

	err := handler(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Equal(t, analytics.EventCreditsExhausted, capturedEvent)
	assert.Equal(t, "ws-456", capturedWsID)
	assert.Equal(t, "team", capturedProps["plan"])
}

func TestQuotaGuard_OnBlockNotFiredWhenAllowed(t *testing.T) {
	store := &mockBillingStore{remaining: 10000}

	fired := false
	onBlock := func(event string, wsID string, props map[string]any) {
		fired = true
	}

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set(contextKeyWorkspacePlan, "team")
	c.Set("workspace_id", "ws-456")

	handler := QuotaGuard(store, nil, onBlock)(func(c *echo.Context) error {
		return c.String(http.StatusOK, "ok")
	})

	err := handler(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.False(t, fired)
}

func TestPlanGuard_OnBlockCallbackFired(t *testing.T) {
	var capturedEvent string
	var capturedWsID string
	onBlock := func(event string, wsID string, props map[string]any) {
		capturedEvent = event
		capturedWsID = wsID
	}

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set(contextKeyWorkspacePlan, "free")
	c.Set("workspace_id", "ws-789")

	handler := PlanGuard(FeatureConnectorsGit, onBlock)(func(c *echo.Context) error {
		return c.String(http.StatusOK, "ok")
	})

	err := handler(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, analytics.EventFeatureGateHit, capturedEvent)
	assert.Equal(t, "ws-789", capturedWsID)
}

func TestPlanGuard_OnBlockNotFiredWhenAllowed(t *testing.T) {
	fired := false
	onBlock := func(event string, wsID string, props map[string]any) {
		fired = true
	}

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set(contextKeyWorkspacePlan, "team")
	c.Set("workspace_id", "ws-789")

	handler := PlanGuard(FeatureConnectorsGit, onBlock)(func(c *echo.Context) error {
		return c.String(http.StatusOK, "ok")
	})

	err := handler(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.False(t, fired)
}

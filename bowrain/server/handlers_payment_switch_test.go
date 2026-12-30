package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
	"github.com/neokapi/neokapi/bowrain/platformconfig"
)

// withAdmin mounts the admin API for the session of any person.
func withAdmin(cfg *Config) { cfg.AllowInsecureAdminAuth = true }

// forDevelopment makes the server a development server, which sells with a test key.
func forDevelopment(cfg *Config) { cfg.DevMode = true }

// Payment opens on a server that could sell Team, and on no other. The page shows
// what is missing.
func TestPaymentSwitch_NeedsWhatASaleNeeds(t *testing.T) {
	empty := stripetest.New()
	t.Cleanup(empty.Close)
	other := stripetest.New()
	t.Cleanup(other.Close)
	other.AddPrice("price_team", "enterprise", 2000)

	for name, c := range map[string]struct {
		change func(*Config)
		why    string
	}{
		"no key":            {func(cfg *Config) { cfg.StripeSecretKey = "" }, "the server has no Stripe key"},
		"no price":          {func(cfg *Config) { cfg.StripeTeamPriceID = "" }, "the server has no Stripe price for Team"},
		"no webhook secret": {func(cfg *Config) { cfg.StripeWebhookSecret = "" }, "the server has no webhook secret"},
		"a plan for every workspace": {
			func(cfg *Config) { cfg.WorkspacePlan = billing.PlanEnterprise }, "BOWRAIN_WORKSPACE_PLAN puts every workspace",
		},
		"a price that Stripe does not have": {
			func(cfg *Config) { cfg.StripeOptions = []billing.StripeOption{billing.WithStripeAPI(empty.URL)} }, "the Stripe key cannot sell Team",
		},
		"the price of another plan": {
			func(cfg *Config) { cfg.StripeOptions = []billing.StripeOption{billing.WithStripeAPI(other.URL)} }, "the Stripe key cannot sell Team",
		},
		"a test key in production": {func(cfg *Config) { cfg.DevMode = false }, "the Stripe key is a test key"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSignUps(t, withStripe(t), withAdmin, forDevelopment, c.change)
			admin := s.person(t, "admin")
			code, got := callWithToken(t, s.Server, admin, http.MethodGet, "/api/admin/payment", "")
			require.Equal(t, http.StatusOK, code, "%v", got)
			assert.Equal(t, false, got["open"])
			assert.Contains(t, got["not_ready"], c.why)

			code, got = callWithToken(t, s.Server, admin, http.MethodPut, "/api/admin/payment", `{"open":true}`)
			assert.Equal(t, http.StatusConflict, code, "%v", got)
			assert.Contains(t, got["error"], c.why)
			require.NoError(t, s.PlatformConfig.Refresh(t.Context()))
			assert.False(t, s.PlatformConfig.Payment().Open)
		})
	}
}

// Somebody opens payment, and each workspace in a trial gets its days from then. The
// page shows how many there are before. A plan that was given stays.
func TestPaymentSwitch(t *testing.T) {
	s := newSignUps(t, withStripe(t), withAdmin, forDevelopment)
	admin := s.person(t, "admin")
	own := s.onboard(t, admin, "kari")
	further := s.create(t, admin, "fernwell")
	given := s.create(t, admin, "bowrain-hq")
	setAdminPlan(t, s, admin, given, "enterprise")
	call := func(method, body string) map[string]any {
		t.Helper()
		code, got := callWithToken(t, s.Server, admin, method, "/api/admin/payment", body)
		require.Equal(t, http.StatusOK, code, "%v", got)
		return got
	}

	before := call(http.MethodGet, "")
	assert.Equal(t, map[string]any{"open": false, "trials": 2.0, "trial_days": 14.0, "test_mode": true}, before)
	code, _ := callWithToken(t, s.Server, admin, http.MethodPut, "/api/admin/payment", `{}`)
	assert.Equal(t, http.StatusBadRequest, code, "a body without a value opens and closes nothing")

	opened := call(http.MethodPut, `{"open":true}`)
	assert.Equal(t, true, opened["open"])
	assert.NotEmpty(t, opened["opened_at"])
	assert.True(t, s.paymentOpen(), "this server has the setting at once")
	s.assertTrial(t, own)
	s.assertFurther(t, further)

	// A second person who presses the same button gives nobody more days.
	ends := *s.subscription(t, own).TrialEndsAt
	call(http.MethodPut, `{"open":true}`)
	assert.True(t, ends.Equal(*s.subscription(t, own).TrialEndsAt))

	s.endTrials(t)
	assert.Equal(t, billing.PlanNone, s.subscription(t, own).Plan)
	kept := s.subscription(t, given)
	assert.Equal(t, billing.PlanEnterprise, kept.Plan)
	assert.Equal(t, "active", kept.Status)
	assert.Nil(t, kept.TrialEndsAt)

	closed := call(http.MethodPut, `{"open":false}`)
	assert.Equal(t, false, closed["open"])
	assert.Equal(t, 2.0, closed["trials"])
	assert.Equal(t, billing.PlanTeam, s.subscription(t, own).Plan, "nobody could subscribe now")
}

// The setting records who changed it.
func TestPaymentSwitch_RecordsWho(t *testing.T) {
	s := newSignUps(t, withStripe(t), forDevelopment)
	set := func(by, body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/admin/payment", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		c.Set("admin_email", by)
		require.NoError(t, s.HandleAdminSetPayment(c))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var got string
		require.NoError(t, s.wsStores.pgDB.QueryRowContext(t.Context(),
			`SELECT updated_by FROM platform_config WHERE key = $1`, platformconfig.KeyPaymentOpen).Scan(&got))
		assert.Equal(t, by, got)
	}
	set("kari@bowrain.test", `{"open":true}`)
	set("ola@bowrain.test", `{"open":false}`)
}

func setAdminPlan(t *testing.T, s signUps, admin string, w map[string]any, plan string) map[string]any {
	t.Helper()
	code, got := callWithToken(t, s.Server, admin, http.MethodPut, "/api/admin/workspaces/"+w["id"].(string)+"/plan", `{"plan":"`+plan+`"}`)
	require.Equal(t, http.StatusOK, code, "%v", got)
	return got
}

// A plan that an administrator gives has no end, also when the workspace was in a
// trial. Taking it back starts a trial while nobody could subscribe, and makes the
// workspace read-only afterwards.
func TestAdminPlan(t *testing.T) {
	s := newSignUps(t, withStripe(t), withAdmin)
	admin := s.person(t, "admin")
	own := s.onboard(t, admin, "kari")
	id := own["id"].(string)

	got := setAdminPlan(t, s, admin, own, "enterprise")
	assert.Equal(t, "active", got["status"])
	assert.NotContains(t, got, "trial_ends_at")
	again := setAdminPlan(t, s, admin, own, "free")
	assert.Equal(t, "team", again["plan"], "payment is closed")
	assert.Equal(t, "trialing", again["status"])
	assert.NotContains(t, again, "trial_ends_at")
	setAdminPlan(t, s, admin, own, "enterprise")

	s.openPayment(t)
	s.endTrials(t)
	s.assertPlan(t, id, billing.PlanEnterprise)
	assert.Nil(t, s.readOnly(t.Context(), id))
	setAdminPlan(t, s, admin, own, "free")
	s.assertPlan(t, id, billing.PlanNone)
	assert.NotNil(t, s.readOnly(t.Context(), id))
	setAdminPlan(t, s, admin, own, "team")
	assert.Nil(t, s.readOnly(t.Context(), id))
}

// The plan of a trial is Team or Enterprise.
func TestPlatformSettings_NoTrialWithoutAPlan(t *testing.T) {
	s := newSignUps(t, withAdmin)
	admin := s.person(t, "admin")
	code, got := callWithToken(t, s.Server, admin, http.MethodPut, "/api/admin/platform", `{"ai":{"default_model":"m","enabled_models":["m"]},"workspace_defaults":{"plan":"free"}}`)
	assert.Equal(t, http.StatusBadRequest, code, "%v", got)
	assert.Contains(t, got["error"], "invalid workspace_defaults.plan")
}

// While payment is closed the server sells nothing, and the list of plans has no
// price to press. The owner of an existing subscription still manages it.
func TestPurchases_WhilePaymentIsClosed(t *testing.T) {
	w := newStripeWorkspace(t)
	purchases := map[string]string{
		"checkout":    `{"plan":"team","start_now":true,"success_url":"https://app.test/ok","cancel_url":"https://app.test/back"}`,
		"buy-credits": `{"start_now":true,"success_url":"https://app.test/ok","cancel_url":"https://app.test/back"}`,
		"preview":     `{"plan":"team","seats":1}`,
		"payments":    `{"kind":"plan","plan":"team","seats":1,"start_now":true,"return_url":"https://app.test/billing"}`,
	}
	plans := func() (bool, bool) {
		t.Helper()
		got := answerOf(t, w.call(t, http.MethodGet, "plans", ""))
		var sold bool
		for _, p := range got["plans"].([]any) {
			sold = sold || p.(map[string]any)["purchasable"] == true
		}
		return sold, got["credit_pack"].(map[string]any)["purchasable"] == true
	}
	team, credits := plans()
	assert.True(t, team)
	assert.True(t, credits)

	w.PlatformConfig = platformconfig.NewInMemoryService(platformconfig.Defaults{DefaultPlan: "team", TrialDays: 14}, nil)
	team, credits = plans()
	assert.False(t, team)
	assert.False(t, credits)
	for path, body := range purchases {
		rec := w.call(t, http.MethodPost, path, body)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "%s: %s", path, rec.Body.String())
		assert.Contains(t, rec.Body.String(), errPaymentClosed, path)
	}
	assert.Empty(t, w.stripe.All("checkout.session"))

	// Somebody who subscribed before payment was closed again.
	w.PlatformConfig = openedPayment()
	w.buy(t, "team", 1, stripetest.CardWorks)
	w.PlatformConfig = platformconfig.NewInMemoryService(platformconfig.Defaults{DefaultPlan: "team", TrialDays: 14}, nil)
	assert.Equal(t, http.StatusOK, w.call(t, http.MethodPost, "cancel", `{}`).Code)
	assert.Equal(t, http.StatusOK, w.call(t, http.MethodPost, "keep", `{}`).Code)
}

// The owner of a read-only workspace subscribes. Credits come after that, because a
// read-only workspace could not use them.
func TestPurchases_InAReadOnlyWorkspace(t *testing.T) {
	w := newReadOnlyWorkspace(t)
	w.Config.StripeCreditPriceID = "price_credits"
	for path, body := range map[string]string{
		"/billing/buy-credits": `{"start_now":true,"success_url":"https://app.test/ok","cancel_url":"https://app.test/back"}`,
		"/billing/payments":    `{"kind":"credit_pack","start_now":true,"return_url":"https://app.test/billing"}`,
	} {
		rec := w.send(t, http.MethodPost, path, body)
		assert.True(t, rejected(t, path, rec), "%s: %d %s", path, rec.Code, rec.Body.String())
	}
	rec := w.send(t, http.MethodPost, "/billing/checkout", `{"plan":"team","start_now":true,"success_url":"https://app.test/ok","cancel_url":"https://app.test/back"}`)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// The server starts again with workspaces that were on Free, one of them with a
// negative balance. Both are in a trial, with the balance they had.
func TestTrial_WorkspacesThatWereOnFree(t *testing.T) {
	s := newSignUps(t)
	kari := s.person(t, "kari")
	own := s.onboard(t, kari, "kari")
	id := own["id"].(string)
	require.NoError(t, s.BillingStore.DeductCredits(t.Context(), id, billing.FreeTrialGrantCredits+1200, "test", ""))
	require.NoError(t, s.planSyncer().SyncWorkspacePlan(t.Context(), id, "free", ""))
	execSQL(t, s.Server, `UPDATE subscriptions SET plan = 'free', status = 'canceled', trial_ends_at = NULL`)

	again := s.restart(t)
	again.assertInTrial(t, own)
	again.assertCredits(t, own, -1200)
}

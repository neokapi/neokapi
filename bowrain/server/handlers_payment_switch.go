package server

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/platformconfig"
)

// adminPaymentResponse is the payment setting of the platform and what a change of
// it does.
type adminPaymentResponse struct {
	platformconfig.PaymentSettings
	// Trials is how many workspaces get the days of a trial when payment opens.
	Trials    int64 `json:"trials"`
	TrialDays int   `json:"trial_days"`
	// NotReady is the reason why payment cannot open now, and empty when it can.
	NotReady string `json:"not_ready,omitempty"`
	// TestMode is true for a Stripe key of the test mode: no payment is real.
	TestMode bool `json:"test_mode"`
}

// HandleAdminGetPayment returns whether the server sells its plans, whether it could,
// and how many trials get their days when it starts to.
//
// GET /api/admin/payment
func (s *Server) HandleAdminGetPayment(c *echo.Context) error {
	store, err := s.paymentStore(c)
	if err != nil {
		return err
	}
	return s.paymentState(c, store)
}

// HandleAdminSetPayment opens or closes payment. Opening gives each trial its days
// from this moment. It needs a Stripe key that can sell the plan, and nothing else
// opens payment: not a key, and no other setting. A test key opens it only on a
// development server. Closing leaves the subscriptions as they are.
//
// PUT /api/admin/payment
func (s *Server) HandleAdminSetPayment(c *echo.Context) error {
	store, err := s.paymentStore(c)
	if err != nil {
		return err
	}
	var req struct {
		Open *bool `json:"open"`
	}
	if err := c.Bind(&req); err != nil || req.Open == nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "open is required: true or false"})
	}
	ctx := c.Request().Context()
	adminEmail, _ := c.Get("admin_email").(string)
	trial := billing.NewTrial(s.PlatformConfig.DefaultPlan(), s.PlatformConfig.TrialDays())
	set := store.ClosePayment
	if *req.Open {
		if _, err := s.canOpenPayment(c); err != nil {
			return refusedOr(c, http.StatusConflict, err)
		}
		set = store.OpenPayment
	}
	changed, trials, err := set(ctx, adminEmail, trial, time.Now())
	if err != nil {
		return serverErr(c, err)
	}
	if changed {
		slog.WarnContext(ctx, "payment was opened or closed", "open", *req.Open, "by", adminEmail, "trials", trials)
		s.announceSettings(adminEmail, platformconfig.KeyPaymentOpen)
	}
	return s.paymentState(c, store)
}

// paymentStore returns the store that opens payment, or writes the response for a
// server that has none. The caller returns the error.
func (s *Server) paymentStore(c *echo.Context) (*billing.PgBillingStore, error) {
	store, ok := s.BillingStore.(*billing.PgBillingStore)
	if !ok || !s.PlatformConfig.Persistent() {
		return nil, answered(c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "billing not configured"}))
	}
	return store, nil
}

func (s *Server) paymentState(c *echo.Context, store *billing.PgBillingStore) error {
	ctx := c.Request().Context()
	// The setting as it is stored: another server can have changed it.
	if err := s.PlatformConfig.Refresh(ctx); err != nil {
		return serverErr(c, err)
	}
	trials, err := store.TrialsToOpen(ctx)
	if err != nil {
		return serverErr(c, err)
	}
	out := adminPaymentResponse{
		PaymentSettings: s.PlatformConfig.Payment(),
		Trials:          trials,
		TrialDays:       s.PlatformConfig.TrialDays(),
	}
	test, err := s.canOpenPayment(c)
	if why, ok := errors.AsType[*refusal.Error](err); ok {
		out.NotReady = why.Error()
	} else if err != nil {
		return serverErr(c, err)
	}
	out.TestMode = test
	return c.JSON(http.StatusOK, out)
}

// canOpenPayment is canSell for the account that sells to everybody. With a test key a
// test card buys a plan and credits, so only a development server (Config.DevMode) opens
// payment with one. A workspace that tests payment uses the sandbox.
func (s *Server) canOpenPayment(c *echo.Context) (test bool, err error) {
	test, err = s.canSell(c, s.sellingAccount())
	if err == nil && test && !s.Config.DevMode {
		return test, refusal.New("the Stripe key is a test key, and only a development server opens payment with one")
	}
	return test, err
}

// canSell reports whether a person could subscribe in an account of Stripe. The error is
// a refusal with what is missing. test is true for a key of Stripe's test mode.
func (s *Server) canSell(c *echo.Context, account *stripeAccount) (test bool, err error) {
	price := account.priceFor(billing.PlanTeam)
	switch {
	case s.Config.WorkspacePlan != "":
		return false, refusal.New("BOWRAIN_WORKSPACE_PLAN puts every workspace of this server on a plan, so there is nothing to sell")
	case account == nil:
		return false, refusal.New("the server has no Stripe key")
	case price == "":
		return false, refusal.New("the server has no Stripe price for Team")
	case account.webhooks == nil || !account.webhooks.Verifies():
		return false, refusal.New("the server has no webhook secret, so it cannot accept what Stripe reports about a payment")
	}
	ctx := c.Request().Context()
	test, err = account.client.CanSell(ctx, billing.PlanTeam, price)
	if err != nil {
		slog.WarnContext(ctx, "Stripe does not sell the plan with this key", "error", err)
		return test, refusal.New("the Stripe key cannot sell Team: Stripe does not return an active price for it")
	}
	return test, nil
}

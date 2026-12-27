package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
)

// The routes in this file change the paid plan of a workspace inside Bowrain.
// Only the owner may use them. Stripe has the plan, and each route reads it there
// before a change and after it, so a late webhook event leaves nothing outdated.

// Error codes that the Billing page handles.
const (
	codeAddressNeeded   = "address_needed"
	codeCardDeclined    = "card_declined"
	codePreviewOutdated = "preview_outdated"
)

var (
	// errNoPaidPlan is returned for a change of a workspace that pays for no plan.
	errNoPaidPlan = refusal.New("the workspace has no paid plan")
	// errPaymentNotFinished is returned for a payment form that is open or
	// expired.
	errPaymentNotFinished = refusal.New("the payment is not complete")
)

// changeBilling runs do for the workspace's subscription in Stripe, one request
// after the other for a workspace, and then updates the workspace's plan.
func (s *Server) changeBilling(c *echo.Context, do func(ctx context.Context, wsID string, sub *billing.Subscription) (billing.PaymentOutcome, error)) (billing.PaymentOutcome, error) {
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	outcome, subscriptionID, err := func() (billing.PaymentOutcome, string, error) {
		unlock, err := s.BillingStore.LockBilling(ctx, wsID)
		if err != nil {
			return billing.PaymentOutcome{}, "", err
		}
		defer unlock()
		sub, err := s.paidSubscription(ctx, wsID)
		if err != nil {
			return billing.PaymentOutcome{}, "", err
		}
		outcome, err := do(ctx, wsID, sub)
		return outcome, sub.StripeSubscriptionID, err
	}()
	if subscriptionID == "" {
		return outcome, err
	}
	// After an error too: a declined payment can follow a change.
	s.syncSubscription(ctx, wsID, subscriptionID)
	return outcome, err
}

// paidSubscription returns the billing record of a workspace with its
// subscription in Stripe, or errNoPaidPlan.
func (s *Server) paidSubscription(ctx context.Context, wsID string) (*billing.Subscription, error) {
	sub, err := s.BillingStore.GetSubscription(ctx, wsID)
	if err != nil && !noSuch(err) {
		return nil, err
	}
	if err != nil || sub == nil || sub.StripeSubscriptionID == "" {
		return nil, errNoPaidPlan
	}
	return sub, nil
}

// syncSubscription updates the plan of a workspace from Stripe. The webhook
// event does the same later, so a failure is logged.
func (s *Server) syncSubscription(ctx context.Context, wsID, subscriptionID string) {
	if err := s.WebhookHandler.Sync(context.WithoutCancel(ctx), wsID, subscriptionID); err != nil {
		slog.WarnContext(ctx, "cannot update the plan from Stripe", "workspace", wsID, "subscription", subscriptionID, "error", err)
	}
}

// billingErr writes the response for a failed change.
func billingErr(c *echo.Context, err error) error {
	if declined, ok := errors.AsType[*billing.CardError](err); ok {
		return c.JSON(http.StatusPaymentRequired, ErrorResponse{Error: codeCardDeclined, Message: declined.Message})
	}
	if errors.Is(err, billing.ErrPreviewOutdated) {
		return apiErr(c, http.StatusConflict, codePreviewOutdated)
	}
	if errors.Is(err, billing.ErrAddressNeeded) {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: codeAddressNeeded, Message: "The VAT cannot be calculated without the company's address. Save the billing details first."})
	}
	if errors.Is(err, billing.ErrNoStripeSubscription) {
		err = errNoPaidPlan
	}
	return refusedOr(c, http.StatusConflict, err)
}

// billingReady writes the response for a caller who does not manage billing, and
// for a server without Stripe. The caller returns its error.
func (s *Server) billingReady(c *echo.Context) error {
	if err := s.requireBillingOwner(c); err != nil {
		return err
	}
	if s.StripeClient == nil || s.BillingStore == nil || s.WebhookHandler == nil {
		return answered(c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "stripe not configured"}))
	}
	return nil
}

// HandleGetBillingAccount returns the paid plan of a workspace as Stripe has it:
// its price, the next payment, the card, and a change or a cancellation that has
// a date. It updates the workspace's plan when Stripe has another one.
// GET /api/v1/:ws/billing/account
func (s *Server) HandleGetBillingAccount(c *echo.Context) error {
	if err := s.billingReady(c); err != nil {
		return err
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	custody, err := s.custodyIn(ctx, wsID)
	if err != nil {
		return serverErr(c, err)
	}
	var account billing.Account
	sub, err := s.BillingStore.GetSubscription(ctx, wsID)
	if err != nil && !noSuch(err) {
		return serverErr(c, err)
	}
	if err == nil && sub != nil && sub.StripeCustomerID != "" {
		var state billing.StripeSubscription
		account, state, err = s.StripeClient.AccountOf(ctx, sub.StripeCustomerID, sub.StripeSubscriptionID)
		if err != nil {
			return serverErr(c, err)
		}
		if state.ID != "" && !state.IsRecordedIn(sub) {
			s.syncSubscription(ctx, wsID, state.ID)
		}
	}
	account.Custodians = len(custody.billed())
	return c.JSON(http.StatusOK, account)
}

// planChange is the body of a preview and of a change.
type planChange struct {
	Plan          billing.Plan `json:"plan"`
	Seats         int          `json:"seats"`
	ProrationDate int64        `json:"proration_date"`
	DueNow        int64        `json:"due_now"`
}

// bindPlanChange reads the plan and the seats of a request. The owner may choose
// fewer seats than the workspace has custodians: those keep their permissions,
// and the next new one is refused.
func (s *Server) bindPlanChange(c *echo.Context) (planChange, string, error) {
	var req planChange
	if err := c.Bind(&req); err != nil {
		return req, "", answered(c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"}))
	}
	priceID, err := s.purchasablePlan(c, req.Plan)
	if err != nil {
		return req, "", err
	}
	req.Seats, err = planSeats(req.Plan, req.Seats)
	if err != nil {
		return req, "", answered(refusedOr(c, http.StatusBadRequest, err))
	}
	return req, priceID, nil
}

// purchasablePlan returns the price of a plan, or writes the response for one that
// this server does not sell.
func (s *Server) purchasablePlan(c *echo.Context, plan billing.Plan) (string, error) {
	if !slices.Contains(billing.SelfServePlans, plan) {
		return "", answered(c.JSON(http.StatusBadRequest, ErrorResponse{Error: "unknown plan: must be one of pro, team"}))
	}
	priceID := s.priceForPlan(plan)
	if priceID == "" {
		return "", answered(c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "plan " + string(plan) + " is not purchasable on this deployment"}))
	}
	return priceID, nil
}

// planSeats returns the seats to bill for a plan: one for a plan without a price
// per seat, and otherwise the wanted number, up to what the plan includes.
func planSeats(plan billing.Plan, wanted int) (int, error) {
	if !billing.PerSeatPlans[plan] {
		return 1, nil
	}
	if wanted < billing.MinSeats {
		return 0, refusal.Newf("seats must be %d or more", billing.MinSeats)
	}
	if limit := billing.GetLimit(plan, billing.LimitMaxCustodians); limit >= 0 && wanted > limit {
		return 0, refusal.Newf("seats (%d) is more than the %d custodians the plan includes. Contact sales", wanted, limit)
	}
	return wanted, nil
}

// HandlePreviewPlanChange returns what a plan with its seats costs, what is due
// at once, and when it starts. Nothing changes.
// POST /api/v1/:ws/billing/preview
func (s *Server) HandlePreviewPlanChange(c *echo.Context) error {
	if err := s.billingReady(c); err != nil {
		return err
	}
	req, priceID, err := s.bindPlanChange(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	sub, err := s.BillingStore.GetSubscription(ctx, wsID)
	if err != nil && !noSuch(err) {
		return serverErr(c, err)
	}
	if err != nil || sub == nil {
		sub = &billing.Subscription{}
	}
	change := billing.ChangeRequest{SubscriptionID: sub.StripeSubscriptionID, Plan: req.Plan, PriceID: priceID, Seats: req.Seats}
	var preview billing.ChangePreview
	if change.SubscriptionID == "" {
		preview, err = s.StripeClient.PreviewFirstPayment(ctx, sub.StripeCustomerID, change)
	} else {
		preview, err = s.StripeClient.PreviewChange(ctx, change)
	}
	if err != nil {
		return billingErr(c, err)
	}
	return c.JSON(http.StatusOK, preview)
}

// HandleChangePlan changes the plan or the seats of the workspace's subscription
// as the owner confirmed them. The status in the response is "confirm" when the card's
// bank asks the owner to confirm the payment, and the change starts after that.
// POST /api/v1/:ws/billing/change
func (s *Server) HandleChangePlan(c *echo.Context) error {
	if err := s.billingReady(c); err != nil {
		return err
	}
	req, priceID, err := s.bindPlanChange(c)
	if err != nil {
		return err
	}
	outcome, err := s.changeBilling(c, func(ctx context.Context, _ string, sub *billing.Subscription) (billing.PaymentOutcome, error) {
		return s.StripeClient.ChangePlan(ctx, billing.ChangeRequest{
			SubscriptionID: sub.StripeSubscriptionID, Plan: req.Plan, PriceID: priceID, Seats: req.Seats,
			ProrationDate: time.Unix(req.ProrationDate, 0), DueNow: req.DueNow,
		})
	})
	if err != nil {
		return billingErr(c, err)
	}
	return c.JSON(http.StatusOK, outcome)
}

// HandleCancelPlan ends the paid plan at the end of the paid period.
// POST /api/v1/:ws/billing/cancel
func (s *Server) HandleCancelPlan(c *echo.Context) error {
	return s.settlePlan(c, (*billing.StripeClient).CancelPlan)
}

// HandleKeepPlan keeps the plan and the seats of today: it undoes a cancellation
// and a change that has not started.
// POST /api/v1/:ws/billing/keep
func (s *Server) HandleKeepPlan(c *echo.Context) error {
	return s.settlePlan(c, (*billing.StripeClient).KeepPlan)
}

// settlePlan makes a change without a payment.
func (s *Server) settlePlan(c *echo.Context, change func(sc *billing.StripeClient, ctx context.Context, subscriptionID string) error) error {
	if err := s.billingReady(c); err != nil {
		return err
	}
	outcome, err := s.changeBilling(c, func(ctx context.Context, _ string, sub *billing.Subscription) (billing.PaymentOutcome, error) {
		return billing.PaymentOutcome{Status: billing.PaymentDone}, change(s.StripeClient, ctx, sub.StripeSubscriptionID)
	})
	if err != nil {
		return billingErr(c, err)
	}
	return c.JSON(http.StatusOK, outcome)
}

// HandlePayInvoice pays the open invoice of the workspace's subscription with
// its card.
// POST /api/v1/:ws/billing/pay
func (s *Server) HandlePayInvoice(c *echo.Context) error {
	if err := s.billingReady(c); err != nil {
		return err
	}
	outcome, err := s.changeBilling(c, func(ctx context.Context, _ string, sub *billing.Subscription) (billing.PaymentOutcome, error) {
		return s.StripeClient.PayOpenInvoice(ctx, sub.StripeSubscriptionID)
	})
	if err != nil {
		return billingErr(c, err)
	}
	return c.JSON(http.StatusOK, outcome)
}

// HandleSaveBillingDetails replaces the name, the address and the tax number of
// the company on the workspace's invoices.
// PUT /api/v1/:ws/billing/details
func (s *Server) HandleSaveBillingDetails(c *echo.Context) error {
	if err := s.billingReady(c); err != nil {
		return err
	}
	if !s.StripeClient.AddsTax() {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "this server adds no VAT"})
	}
	var details billing.BillingDetails
	if err := c.Bind(&details); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	unlock, err := s.BillingStore.LockBilling(ctx, wsID)
	if err != nil {
		return serverErr(c, err)
	}
	defer unlock()
	sub, err := s.BillingStore.GetSubscription(ctx, wsID)
	if err != nil && !noSuch(err) {
		return serverErr(c, err)
	}
	if err != nil || sub == nil {
		sub = &billing.Subscription{}
	}
	_, err = withStripeCustomer(s, c, wsID, sub.StripeCustomerID, func(customerID string) (struct{}, error) {
		return struct{}{}, s.StripeClient.SaveDetails(ctx, customerID, sub.StripeSubscriptionID, details)
	})
	if err != nil {
		return refusedOr(c, http.StatusBadRequest, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// HandleOpenPayment creates the payment form for a plan, a credit pack or a new
// card. The page shows it with Stripe.js, and the card's data goes from the
// browser to Stripe.
// POST /api/v1/:ws/billing/payments
func (s *Server) HandleOpenPayment(c *echo.Context) error {
	if err := s.billingReady(c); err != nil {
		return err
	}
	var body struct {
		Kind      billing.PaymentKind `json:"kind"`
		Plan      billing.Plan        `json:"plan"`
		Seats     int                 `json:"seats"`
		ReturnURL string              `json:"return_url"`
	}
	if err := c.Bind(&body); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}
	if body.ReturnURL == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "return_url is required"})
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	req := billing.PaymentRequest{Kind: body.Kind, WorkspaceID: wsID, ReturnURL: body.ReturnURL}
	switch body.Kind {
	case billing.PayPlan:
		priceID, err := s.purchasablePlan(c, body.Plan)
		if err != nil {
			return err
		}
		req.Plan, req.PriceID, req.Seats = body.Plan, priceID, 1
		if billing.PerSeatPlans[body.Plan] {
			if req.Seats, err = s.checkoutSeats(ctx, wsID, body.Plan, body.Seats); err != nil {
				return refusedOr(c, http.StatusBadRequest, err)
			}
		}
	case billing.PayCredits:
		if req.PriceID = s.Config.StripeCreditPriceID; req.PriceID == "" {
			return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "credit pack purchases not configured"})
		}
	case billing.PayCard:
	default:
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "unknown kind: must be one of plan, credit_pack, card"})
	}

	unlock, err := s.BillingStore.LockBilling(ctx, wsID)
	if err != nil {
		return serverErr(c, err)
	}
	defer unlock()
	sub, err := s.BillingStore.GetSubscription(ctx, wsID)
	if err != nil && !noSuch(err) {
		return serverErr(c, err)
	}
	if err == nil && sub != nil {
		req.CustomerID = sub.StripeCustomerID
	}
	form, err := withStripeCustomer(s, c, wsID, req.CustomerID, func(customerID string) (billing.PaymentForm, error) {
		req.CustomerID = customerID
		return s.StripeClient.OpenPaymentForm(ctx, req)
	})
	if err != nil {
		return refusedOr(c, http.StatusConflict, err)
	}
	if s.PostHogClient != nil && body.Kind == billing.PayPlan {
		userID, _ := c.Get("user_id").(string)
		s.PostHogClient.CaptureEvent(userID, analytics.EventCheckoutStarted, map[string]any{
			"workspace_id": wsID,
			"plan":         string(req.Plan),
			"seats":        req.Seats,
			"page":         "form",
		})
	}
	return c.JSON(http.StatusOK, form)
}

// HandleFinishPayment applies a payment form that the owner completed: the plan,
// the credits or the card. The webhook event for the form does the same, also
// when the owner closed the page. Each of them may come first, and more than
// once.
// POST /api/v1/:ws/billing/payments/finish
func (s *Server) HandleFinishPayment(c *echo.Context) error {
	if err := s.billingReady(c); err != nil {
		return err
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := c.Bind(&body); err != nil || body.ID == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "id is required"})
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	form, err := s.StripeClient.PaymentFormState(ctx, body.ID)
	switch {
	case errors.Is(err, billing.ErrNoPayment), err == nil && form.WorkspaceID != wsID:
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "payment not found"})
	case err != nil:
		return serverErr(c, err)
	case !form.Complete:
		return refusedOr(c, http.StatusConflict, errPaymentNotFinished)
	}
	outcome, err := s.WebhookHandler.FinishPayment(ctx, form)
	if err != nil {
		return billingErr(c, err)
	}
	return c.JSON(http.StatusOK, outcome)
}

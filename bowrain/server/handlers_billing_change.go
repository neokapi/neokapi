package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
)

// The routes in this file change the paid plan of a workspace inside Bowrain.
// Only the owner may use them. Stripe has the plan, and each route reads it there
// before a change and after it, so a late webhook event leaves nothing outdated.

// codeCardDeclined is an error code that the Billing page handles.
const codeCardDeclined = "card_declined"

var (
	// errNoPaidPlan is returned for a change of a workspace that pays for no plan.
	errNoPaidPlan = refusal.New("the workspace has no paid plan")
	// errPaymentNotFinished is returned for a payment form that is open or
	// expired.
	errPaymentNotFinished = refusal.New("the payment is not complete")
)

// changeBilling runs do for the workspace's subscription in Stripe, one request
// after the other for a workspace, and then updates the workspace's plan.
func (s *Server) changeBilling(c *echo.Context, account *stripeAccount, do func(ctx context.Context, sub *billing.Subscription) (billing.PaymentOutcome, error)) (billing.PaymentOutcome, error) {
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	outcome, subscriptionID, err := func() (billing.PaymentOutcome, string, error) {
		sub, unlock, err := s.lockAccount(ctx, wsID, account)
		if err != nil {
			return billing.PaymentOutcome{}, "", err
		}
		defer unlock()
		if !hasPaidPlan(sub) {
			return billing.PaymentOutcome{}, "", errNoPaidPlan
		}
		outcome, err := do(ctx, sub)
		return outcome, sub.StripeSubscriptionID, err
	}()
	if subscriptionID == "" {
		return outcome, err
	}
	// After an error too: a declined payment can follow a change.
	account.sync(ctx, wsID, subscriptionID)
	return outcome, err
}

// hasPaidPlan reports whether the workspace with this billing record has a subscription
// in Stripe.
func hasPaidPlan(sub *billing.Subscription) bool {
	return sub != nil && sub.StripeSubscriptionID != ""
}

// sync updates the plan of a workspace from Stripe. The webhook event does the same
// later, so a failure is logged.
func (a *stripeAccount) sync(ctx context.Context, wsID, subscriptionID string) {
	if err := a.webhooks.Sync(context.WithoutCancel(ctx), wsID, subscriptionID); err != nil {
		slog.WarnContext(ctx, "cannot update the plan from Stripe", "workspace", wsID, "subscription", subscriptionID, "error", err)
	}
}

// billingErr writes the response for a failed change.
func billingErr(c *echo.Context, err error) error {
	if declined, ok := errors.AsType[*billing.CardError](err); ok {
		return c.JSON(http.StatusPaymentRequired, ErrorResponse{Error: codeCardDeclined, Message: declined.Message})
	}
	if limit, ok := errors.AsType[*billing.MemberLimitError](err); ok {
		return writeMemberLimit(c, limit, false)
	}
	if errors.Is(err, billing.ErrPreviewOutdated) {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: codePreviewOutdated, Message: "The amount has changed since you opened this page. Look at the new one and confirm it."})
	}
	if errors.Is(err, billing.ErrNoStripeSubscription) {
		err = errNoPaidPlan
	}
	return refusedOr(c, http.StatusConflict, err)
}

// billingReady returns the account of Stripe that the workspace pays in, and its billing
// record, which is nil when it has none. It writes the response for a caller who does not
// manage billing, and for a server without Stripe. The caller returns its error.
func (s *Server) billingReady(c *echo.Context) (*stripeAccount, *billing.Subscription, error) {
	if err := s.requireBillingOwner(c); err != nil {
		return nil, nil, err
	}
	account, sub, err := s.accountOf(c)
	if err != nil {
		return nil, nil, err
	}
	if s.BillingStore == nil || account.webhooks == nil {
		return nil, nil, answered(c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "stripe not configured"}))
	}
	return account, sub, nil
}

// HandleGetBillingAccount returns the paid plan of a workspace as Stripe has it:
// its price, the next payment, the card, and the date of a cancellation. It updates the
// workspace's plan when Stripe has another one.
//
// The card is null when Stripe gives none, which it may do as the seller.
// GET /api/v1/:ws/billing/account
func (s *Server) HandleGetBillingAccount(c *echo.Context) error {
	stripeAccount, sub, err := s.billingReady(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	var account billing.Account
	if sub != nil && sub.StripeCustomerID != "" {
		var state billing.StripeSubscription
		account, state, err = stripeAccount.client.AccountOf(ctx, sub.StripeCustomerID, sub.StripeSubscriptionID)
		if err != nil {
			return serverErr(c, err)
		}
		if state.ID != "" && !state.IsRecordedIn(sub) {
			stripeAccount.sync(ctx, wsID, state.ID)
		}
	}
	return c.JSON(http.StatusOK, account)
}

// errUnknownPlan refuses a plan that nobody can buy.
func errUnknownPlan() string {
	var ids []string
	for _, p := range billing.SelfServePlans() {
		ids = append(ids, string(p.ID))
	}
	return "unknown plan: must be one of " + strings.Join(ids, ", ")
}

// purchasablePlan returns the price of a plan, or writes the response for one that
// this server does not sell in the account.
func purchasablePlan(c *echo.Context, account *stripeAccount, plan billing.Plan) (billing.Price, error) {
	if !plan.Spec().SelfServe() {
		return billing.Price{}, answered(c.JSON(http.StatusBadRequest, ErrorResponse{Error: errUnknownPlan()}))
	}
	price, err := account.client.PlanPrice(c.Request().Context(), plan)
	return price, noPriceOr(c, err, "plan "+string(plan)+" is not purchasable on this deployment")
}

// creditPackPrice is purchasablePlan for a credit pack.
func creditPackPrice(c *echo.Context, account *stripeAccount) (billing.Price, error) {
	price, err := account.client.CreditPackPrice(c.Request().Context())
	return price, noPriceOr(c, err, "credit pack purchases not configured")
}

func noPriceOr(c *echo.Context, err error, missing string) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, billing.ErrNoPrice):
		return answered(c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: missing}))
	default:
		return answered(serverErr(c, err))
	}
}

// planChange is the body of a preview and of a change.
type planChange struct {
	Plan     billing.Plan `json:"plan"`
	DueNow   int64        `json:"due_now"`
	StartNow bool         `json:"start_now"`
}

// bindPlan reads the plan that the owner wants. It writes the response for one that this
// server does not sell, and for one that is too small for the workspace.
func (s *Server) bindPlan(c *echo.Context, account *stripeAccount) (req planChange, err error) {
	if err := c.Bind(&req); err != nil {
		return req, answered(c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"}))
	}
	if _, err := purchasablePlan(c, account, req.Plan); err != nil {
		return req, err
	}
	wsID, _ := c.Get("workspace_id").(string)
	return req, s.fitsPlan(c, wsID, req.Plan)
}

// HandlePreviewPlan returns what a plan costs, what is due at once, and when it starts,
// for a workspace with another plan or with none. Nothing changes.
// POST /api/v1/:ws/billing/preview
func (s *Server) HandlePreviewPlan(c *echo.Context) error {
	account, sub, err := s.billingReady(c)
	if err != nil {
		return err
	}
	req, err := s.bindPlan(c, account)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	var preview billing.PlanPreview
	if hasPaidPlan(sub) {
		preview, err = account.client.PreviewChange(ctx, sub.StripeSubscriptionID, req.Plan)
	} else {
		if err := s.purchaseReady(c, wsID, sub, billing.PayPlan); err != nil {
			return err
		}
		preview, err = account.client.PreviewFirstPayment(ctx, req.Plan, s.trialDays(sub))
	}
	if err != nil {
		return billingErr(c, err)
	}
	return c.JSON(http.StatusOK, preview)
}

// codePreviewOutdated is the code of a change that costs more than the owner confirmed.
// The Billing page shows the new amount.
const codePreviewOutdated = "preview_outdated"

// HandleChangePlan moves the workspace to another plan, as the owner confirmed it. The
// status in the response is "confirm" when the card's bank asks the owner to confirm the
// payment, and the plan starts after that.
// POST /api/v1/:ws/billing/change
func (s *Server) HandleChangePlan(c *echo.Context) error {
	account, sub, err := s.billingReady(c)
	if err != nil {
		return err
	}
	req, err := s.bindPlan(c, account)
	if err != nil {
		return err
	}
	// A plan with a payment is a purchase.
	if hasPaidPlan(sub) && req.DueNow > 0 {
		if err := s.startNow(c, billing.PurchasePlan, req.StartNow); err != nil {
			return err
		}
	}
	outcome, err := s.changeBilling(c, account, func(ctx context.Context, sub *billing.Subscription) (billing.PaymentOutcome, error) {
		// Under the lock, which each person who joins takes too.
		if err := s.fits(ctx, sub.WorkspaceID, req.Plan); err != nil {
			return billing.PaymentOutcome{}, err
		}
		outcome, err := account.client.ChangePlan(ctx, sub.StripeSubscriptionID, req.Plan, req.DueNow)
		if err == nil && req.Plan.Spec().MaxMembers != billing.Unlimited {
			// The smaller plan counts for joining from now on. The update from Stripe comes
			// after the lock, and stores whether the plan has started or is planned.
			sub.PlannedPlan = req.Plan
			if err := s.BillingStore.UpsertSubscription(ctx, sub); err != nil {
				slog.WarnContext(ctx, "cannot store the planned plan", "workspace", sub.WorkspaceID, "error", err)
			}
		}
		return outcome, err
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

// HandleKeepPlan keeps the present plan: it undoes a cancellation, and a change that has
// not started.
// POST /api/v1/:ws/billing/keep
func (s *Server) HandleKeepPlan(c *echo.Context) error {
	return s.settlePlan(c, (*billing.StripeClient).KeepPlan)
}

// settlePlan makes a change without a payment.
func (s *Server) settlePlan(c *echo.Context, change func(sc *billing.StripeClient, ctx context.Context, subscriptionID string) error) error {
	account, _, err := s.billingReady(c)
	if err != nil {
		return err
	}
	outcome, err := s.changeBilling(c, account, func(ctx context.Context, sub *billing.Subscription) (billing.PaymentOutcome, error) {
		return billing.PaymentOutcome{Status: billing.PaymentDone}, change(account.client, ctx, sub.StripeSubscriptionID)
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
	account, _, err := s.billingReady(c)
	if err != nil {
		return err
	}
	outcome, err := s.changeBilling(c, account, func(ctx context.Context, sub *billing.Subscription) (billing.PaymentOutcome, error) {
		return account.client.PayOpenInvoice(ctx, sub.StripeSubscriptionID)
	})
	if err != nil {
		return billingErr(c, err)
	}
	return c.JSON(http.StatusOK, outcome)
}

// HandleOpenPayment creates the payment form for a plan, for a credit pack, or for
// a new card of a workspace with a paid plan. The page shows it with Stripe.js,
// and the card's data goes from the browser to Stripe.
// POST /api/v1/:ws/billing/payments
func (s *Server) HandleOpenPayment(c *echo.Context) error {
	account, sub, err := s.billingReady(c)
	if err != nil {
		return err
	}
	var body struct {
		Kind      billing.PaymentKind `json:"kind"`
		Plan      billing.Plan        `json:"plan"`
		ReturnURL string              `json:"return_url"`
		StartNow  bool                `json:"start_now"`
		Look      billing.FormLook    `json:"look"`
	}
	if err := c.Bind(&body); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}
	if body.ReturnURL == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "return_url is required"})
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	req := billing.PaymentRequest{Kind: body.Kind, WorkspaceID: wsID, ReturnURL: body.ReturnURL, Look: body.Look}
	switch body.Kind {
	case billing.PayPlan:
		price, err := purchasablePlan(c, account, body.Plan)
		if err != nil {
			return err
		}
		if err := s.fitsPlan(c, wsID, body.Plan); err != nil {
			return err
		}
		req.Plan, req.PriceID = body.Plan, price.ID
	case billing.PayCredits:
		price, err := creditPackPrice(c, account)
		if err != nil {
			return err
		}
		req.PriceID = price.ID
	case billing.PayCard:
		return openCardForm(c, account, sub, req)
	default:
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "unknown kind: must be one of plan, credit_pack, card"})
	}
	if err := s.purchaseReady(c, wsID, sub, body.Kind); err != nil {
		return err
	}
	bought := billing.PurchasePlan
	if body.Kind == billing.PayCredits {
		bought = billing.PurchaseCredits
	}
	if err := s.startNow(c, bought, body.StartNow); err != nil {
		return err
	}

	sub, unlock, err := s.lockAccount(ctx, wsID, account)
	if err != nil {
		return refusedOr(c, http.StatusConflict, err)
	}
	defer unlock()
	if sub != nil {
		req.CustomerID = sub.StripeCustomerID
	}
	if body.Kind == billing.PayPlan {
		req.TrialDays = s.trialDays(sub)
	}
	form, err := withStripeCustomer(s, c, account, wsID, req.CustomerID, func(customerID string) (billing.PaymentForm, error) {
		req.CustomerID = customerID
		return account.client.OpenPaymentForm(ctx, req)
	})
	if err != nil {
		return refusedOr(c, http.StatusConflict, err)
	}
	if body.Kind == billing.PayPlan && !account.sandbox {
		userID, _ := c.Get("user_id").(string)
		s.trackPersonEvent(ctx, userID, analytics.EventCheckoutStarted, map[string]any{
			"workspace_id": wsID,
			"plan":         string(req.Plan),
			"page":         "form",
		})
	}
	return c.JSON(http.StatusOK, form)
}

// openCardForm creates the form for a new card of the paid plan.
func openCardForm(c *echo.Context, account *stripeAccount, sub *billing.Subscription, req billing.PaymentRequest) error {
	if !hasPaidPlan(sub) {
		return billingErr(c, errNoPaidPlan)
	}
	req.CustomerID = sub.StripeCustomerID
	form, err := account.client.OpenPaymentForm(c.Request().Context(), req)
	if errors.Is(err, billing.ErrNoStripeCustomer) {
		return billingErr(c, errNoPaidPlan)
	}
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, form)
}

// HandleFinishPayment applies a payment form that the owner completed: the plan,
// the credits or the card. The webhook event for the form does the same, also when
// the owner closed the page. Each of them may come first, and more than
// once.
// POST /api/v1/:ws/billing/payments/finish
func (s *Server) HandleFinishPayment(c *echo.Context) error {
	account, _, err := s.billingReady(c)
	if err != nil {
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
	form, err := account.client.PaymentFormState(ctx, body.ID)
	switch {
	case errors.Is(err, billing.ErrNoPayment), err == nil && form.WorkspaceID != wsID:
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "payment not found"})
	case err != nil:
		return serverErr(c, err)
	case !form.Complete:
		return refusedOr(c, http.StatusConflict, errPaymentNotFinished)
	}
	outcome, err := account.webhooks.FinishPayment(ctx, form)
	if err != nil {
		return billingErr(c, err)
	}
	return c.JSON(http.StatusOK, outcome)
}

package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/jobs"
)

// HandleGetBilling returns the current plan, subscription status, credit balance,
// and the dates of the credits for a workspace.
//
// The credits of the plan are credits_total, credits_used and credits_remaining. They are
// zero for a workspace that has none (a trial, or no plan). Their period starts at
// credits_from. The response has next_credits_at when the time of the next ones is known,
// and credits_until when they end after a cancellation (billing.CreditDates). The full
// balance across every bucket (plan, trial grant and purchased packs) is
// spendable_credits. QuotaGuard enforces that number, and the client shows a trial its
// remaining credits from it.
//
// A workspace can subscribe while payment_open is true. While it is false, a trial has no
// end, and subscription.trial_ends_at is left out. For a workspace that pays with test
// cards, subscription.sandbox is true. A read-only workspace has read_only, with the
// reason and the sentence for the person. A workspace in a trial has trial_credits, the
// one-time credits that it got. They are 0 with a card that started another trial before,
// and with a payment method that is not a card.
//
// GET /api/v1/:ws/billing
func (s *Server) HandleGetBilling(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.BillingStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "billing not configured"})
	}

	wsID, _ := c.Get("workspace_id").(string)

	ctx := c.Request().Context()
	sub, err := s.BillingStore.GetSubscription(ctx, wsID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return serverErr(c, err)
		}
		// Without a subscription there is no plan.
		sub = &billing.Subscription{
			WorkspaceID: wsID,
			Plan:        billing.PlanNone,
			Status:      "active",
		}
	}

	// The credits of the plan, or nil for a workspace that has none.
	alloc, _ := billing.EnsureMonthlyAllocation(ctx, s.BillingStore, wsID, sub.Plan)
	var creditsTotal, creditsUsed, creditsRemaining int64
	if alloc != nil {
		creditsTotal = alloc.CreditsTotal
		creditsUsed = alloc.CreditsUsed
		creditsRemaining = max(creditsTotal-creditsUsed, 0)
	}
	dates := billing.CreditDatesOf(sub, alloc, time.Now())

	// Full spendable balance across all buckets. Degrades to the plan remainder
	// when unreadable (e.g. a workspace with no credit rows yet).
	spendable := creditsRemaining
	if bal, err := s.BillingStore.CheckCredits(ctx, wsID); err == nil {
		spendable = max(bal, 0)
	}

	resp := map[string]any{
		"plan":              sub.Plan,
		"status":            sub.Status,
		"credits_total":     creditsTotal,
		"credits_used":      creditsUsed,
		"credits_remaining": creditsRemaining,
		"spendable_credits": spendable,
		"credits_from":      dates.From,
		"subscription":      s.shownSubscription(sub),
		"payment_open":      s.paymentOpenFor(sub),
		"read_only":         s.readOnlyState(ctx, wsID),
	}
	if sub.Status == "trialing" {
		if credits, err := s.BillingStore.TrialCredits(ctx, wsID); err == nil {
			resp["trial_credits"] = credits
		}
	}
	// Desktop apps up to 1.6.0 read only month_resets_at, and always show it as a date.
	resp["month_resets_at"] = billing.MonthEnd(time.Now())
	if dates.Until != nil {
		resp["credits_until"], resp["month_resets_at"] = *dates.Until, *dates.Until
	}
	if dates.Next != nil {
		resp["next_credits_at"], resp["month_resets_at"] = *dates.Next, *dates.Next
	}
	return c.JSON(http.StatusOK, resp)
}

// usageStart is the start of the period that the usage of a workspace is shown for
// (billing.CreditDates). When it cannot be read, it is the start of the month.
func (s *Server) usageStart(ctx context.Context, wsID string, now time.Time) time.Time {
	if s.BillingStore == nil {
		return billing.MonthStart(now)
	}
	dates, err := billing.ReadCreditDates(ctx, s.BillingStore, wsID, billing.PlanNone, now)
	if err != nil {
		slog.WarnContext(ctx, "cannot read the period of the credits", "workspace", wsID, "error", err)
	}
	return dates.From
}

// BillingUsageResponse is the credit-usage answer: the per-operation spend
// summed over the whole window, and one page of the ledger behind it.
//
// The two halves are narrowed differently on purpose. UsageByOperation covers
// the window whatever ?operation and ?limit say, and Entries is the page those
// narrow. They are named rather than left to an anonymous map a reader has to
// infer the contract of.
//
// UsageByOperation and NetByOperation answer different questions and a client
// needs both. Usage is spend: debits only, summed positive, which is what a
// "where did the credits go" breakdown means. Net is every movement, signed,
// including the purchases, grants, expiries and plan resets that spend
// excludes. A client deriving the ledger's operation filter from the spend
// breakdown could not offer the operations the ledger table beside it was
// already showing.
type BillingUsageResponse struct {
	UsageByOperation map[string]int64      `json:"usage_by_operation"`
	NetByOperation   map[string]int64      `json:"net_by_operation"`
	From             time.Time             `json:"from"`
	To               time.Time             `json:"to"`
	Entries          []billing.LedgerEntry `json:"entries"`
	Total            int                   `json:"total"`
	Limit            int                   `json:"limit"`
	Offset           int                   `json:"offset"`
}

// HandleGetBillingUsage returns the credit usage breakdown by operation type
// plus one page of the ledger behind it.
//
// usage_by_operation is summed in SQL over the whole window, so it stays
// correct however small the page is; entries is the ?limit/?offset page,
// narrowed by ?operation. total counts the entries the same filter matches.
// GET /api/v1/:ws/billing/usage
func (s *Server) HandleGetBillingUsage(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.BillingStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "billing not configured"})
	}

	wsID, _ := c.Get("workspace_id").(string)

	now := time.Now().UTC()
	from := s.usageStart(c.Request().Context(), wsID, now)
	to := now

	if v := c.QueryParam("from"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			from = t
		}
	}
	if v := c.QueryParam("to"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			to = t
		}
	}

	ctx := c.Request().Context()
	byOp, err := s.BillingStore.GetUsageByOperation(ctx, wsID, from, to)
	if err != nil {
		return serverErr(c, err)
	}
	netByOp, err := s.BillingStore.GetNetByOperation(ctx, wsID, from, to)
	if err != nil {
		return serverErr(c, err)
	}

	limit, offset := pageParams(c, 50, billing.MaxLedgerPageSize)
	page, err := s.BillingStore.GetLedgerPage(ctx, wsID, billing.LedgerQuery{
		From:      from,
		To:        to,
		Operation: c.QueryParam("operation"),
		Limit:     limit,
		Offset:    offset,
	})
	if err != nil {
		return serverErr(c, err)
	}
	if page.Entries == nil {
		page.Entries = []billing.LedgerEntry{}
	}

	return c.JSON(http.StatusOK, BillingUsageResponse{
		UsageByOperation: byOp,
		NetByOperation:   netByOp,
		From:             from,
		To:               to,
		Entries:          page.Entries,
		Total:            page.Total,
		Limit:            page.Limit,
		Offset:           page.Offset,
	})
}

// HandleGetBillingModelUsage returns token usage grouped by model and operation.
// GET /api/v1/workspaces/:ws/billing/model-usage
func (s *Server) HandleGetBillingModelUsage(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.QuotaStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "usage tracking not configured"})
	}

	ws := c.Param("ws")
	// The usage is matched by the workspace's id, which the route resolved
	// from its slug.
	wsID, _ := c.Get("workspace_id").(string)
	now := time.Now().UTC()
	from := s.usageStart(c.Request().Context(), wsID, now)
	to := now

	if v := c.QueryParam("from"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			from = t
		}
	}
	if v := c.QueryParam("to"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			to = t
		}
	}

	pgStore, ok := s.QuotaStore.(*jobs.QuotaStoreDB)
	if !ok {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "model usage not available"})
	}

	ctx := c.Request().Context()
	usage, err := pgStore.GetUsageByModel(ctx, wsID, from, to)
	if err != nil {
		return serverErr(c, err)
	}

	// Also fetch runner/container time usage.
	// Use workspace_id from context (more reliable than slug for runner_usage table).
	runnerKey := wsID
	if runnerKey == "" {
		runnerKey = ws
	}
	runnerUsage, _ := pgStore.GetRunnerUsage(ctx, runnerKey, from, to)

	return c.JSON(http.StatusOK, map[string]any{
		"model_usage":  usage,
		"runner_usage": runnerUsage,
		"from":         from,
		"to":           to,
	})
}

// HandleListPlans returns the plans this deployment can sell, so the client can
// render exactly the upgrade paths that are actually purchasable here.
//
// The amounts are read from Stripe, where the prices are (DECISIONS L4). A plan
// is purchasable only when its Stripe price is configured and payment is open in the
// settings of the platform. On a self-hosted or
// not-yet-provisioned deployment every plan comes back purchasable=false and the
// UI shows no upgrade buttons rather than buttons that 503.
//
// trial is what a workspace with the status trial_offered starts with.
//
// publishable_key is for the payment form in the Billing page. It is empty on a
// server without one, and the page then opens Stripe's own pages. The prices are
// without VAT, which Stripe adds.
// GET /api/v1/:ws/billing/plans
func (s *Server) HandleListPlans(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	wsID, _ := c.Get("workspace_id").(string)

	current := billing.PlanNone
	sub, err := s.billingRecord(c.Request().Context(), wsID)
	if err != nil {
		return serverErr(c, err)
	}
	if sub != nil {
		current = sub.Plan
	}
	account := s.accountFor(sub)
	open := account != nil && s.paymentOpenFor(sub)

	ctx, cancel := context.WithTimeout(c.Request().Context(), planPriceTimeout)
	defer cancel()
	plans := make([]billing.PlanInfo, 0, len(billing.Plans))
	for _, p := range billing.Plans {
		purchasable := open && account.priceFor(p) != ""
		info := billing.DescribePlan(p, purchasable, p == current)
		if purchasable {
			info.Price = account.price(ctx, account.priceFor(p))
		}
		plans = append(plans, info)
	}
	pack := map[string]any{"credits": billing.CreditPackCredits, "purchasable": false, "price": nil}
	if open && account.creditPriceID != "" {
		pack["purchasable"], pack["price"] = true, account.price(ctx, account.creditPriceID)
	}
	publishableKey := ""
	if account != nil && account.webhooks != nil {
		publishableKey = account.publishableKey
	}

	return c.JSON(http.StatusOK, map[string]any{
		"plans":           plans,
		"credit_pack":     pack,
		"publishable_key": publishableKey,
		"trial":           map[string]any{"days": s.trial().Days, "credits": billing.FreeTrialGrantCredits},
	})
}

// planPriceTimeout is how long the list of plans waits for the amounts. The
// plans can be bought without them.
const planPriceTimeout = 3 * time.Second

// price returns the amount of a price, or nil when it cannot be read.
func (a *stripeAccount) price(ctx context.Context, id string) *billing.Price {
	price, err := a.client.Price(ctx, id)
	if err != nil {
		slog.WarnContext(ctx, "cannot read a price from Stripe", "price", id, "error", err)
		return nil
	}
	return &price
}

// requireBillingOwner refuses anyone but the owner, who manages billing. An
// owner's API token manages it when its scopes hold what managing the workspace
// takes.
func (s *Server) requireBillingOwner(c *echo.Context) error {
	if err := s.requireRole(c, platauth.RoleOwner); err != nil {
		return err
	}
	return s.requirePermission(c, platauth.PermManageProject)
}

// HandleCreateCheckout creates a Stripe Checkout session and returns the URL.
//
// The client asks for a *plan*, never a price. The price is resolved here from
// the deployment's configuration, the server-side pattern HandleBuyCredits uses
// for the credit pack. (Accepting a client-supplied price_id let any
// authenticated owner check out against any price in the Stripe account,
// including a $0 one.)
// POST /api/v1/:ws/billing/checkout
func (s *Server) HandleCreateCheckout(c *echo.Context) error {
	account, sub, err := s.accountOf(c)
	if err != nil {
		return err
	}

	if err := s.requireBillingOwner(c); err != nil {
		return err
	}

	wsID, _ := c.Get("workspace_id").(string)

	var req struct {
		Plan       string `json:"plan"`
		Seats      int    `json:"seats"`
		SuccessURL string `json:"success_url"`
		CancelURL  string `json:"cancel_url"`
		StartNow   bool   `json:"start_now"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}
	if req.SuccessURL == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "success_url is required"})
	}

	plan := billing.Plan(req.Plan)
	if !slices.Contains(billing.SelfServePlans, plan) {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: errUnknownPlan})
	}
	priceID := account.priceFor(plan)
	if priceID == "" {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "plan " + req.Plan + " is not purchasable on this deployment"})
	}
	if err := s.purchaseReady(c, wsID, sub, billing.PayPlan); err != nil {
		return err
	}
	if err := s.startNow(c, billing.PurchasePlan, req.StartNow); err != nil {
		return err
	}

	ctx := c.Request().Context()

	seats, err := s.checkoutSeats(ctx, wsID, req.Seats)
	if err != nil {
		return refusedOr(c, http.StatusBadRequest, err)
	}

	// Two requests at the same time could each find no subscription and open a
	// page for a new one, so they run one after the other.
	sub, unlock, err := s.lockAccount(ctx, wsID, account)
	if err != nil {
		return refusedOr(c, http.StatusConflict, err)
	}
	defer unlock()

	page, err := s.openPlanPage(c, account, sub, billing.PlanRequest{
		WorkspaceID: wsID,
		Plan:        plan,
		PriceID:     priceID,
		Seats:       seats,
		TrialDays:   s.trialDays(sub),
		SuccessURL:  req.SuccessURL,
		CancelURL:   req.CancelURL,
	})
	if err != nil {
		return billingErr(c, err)
	}

	// Track checkout started event.
	if s.PostHogClient != nil && !account.sandbox {
		userID, _ := c.Get("user_id").(string)
		s.PostHogClient.CapturePersonEvent(c.Request().Context(), userID, analytics.EventCheckoutStarted, map[string]any{
			"workspace_id": wsID,
			"plan":         string(plan),
			"seats":        seats,
			"page":         string(page.Kind),
		})
	}

	// The apps open checkout_url for every kind of page.
	return c.JSON(http.StatusOK, map[string]string{
		"checkout_url": page.URL,
		"kind":         string(page.Kind),
	})
}

// openPlanPage opens the page for a plan request of the workspace's customer in
// Stripe. The caller has the billing lock of the workspace.
func (s *Server) openPlanPage(c *echo.Context, account *stripeAccount, sub *billing.Subscription, req billing.PlanRequest) (billing.PlanPage, error) {
	if sub != nil {
		req.CustomerID = sub.StripeCustomerID
	}
	return withStripeCustomer(s, c, account, req.WorkspaceID, req.CustomerID, func(customerID string) (billing.PlanPage, error) {
		req.CustomerID = customerID
		return account.client.OpenPlanPage(c.Request().Context(), req)
	})
}

// withStripeCustomer runs do for the workspace's customer in Stripe. It creates
// the customer when the workspace has none, or when Stripe does not have the
// stored one, and stores it before do runs. So a later request finds what the
// customer already bought. The caller has the billing lock of the workspace.
func withStripeCustomer[T any](s *Server, c *echo.Context, account *stripeAccount, wsID, customerID string, do func(customerID string) (T, error)) (T, error) {
	var none T
	if customerID != "" {
		got, err := do(customerID)
		if !errors.Is(err, billing.ErrNoStripeCustomer) {
			return got, err
		}
	}
	ctx := c.Request().Context()
	email, _ := c.Get("email").(string)
	customerID, err := account.client.CreateCustomer(ctx, wsID, email, c.Param("ws"))
	if err != nil {
		return none, fmt.Errorf("failed to create stripe customer: %w", err)
	}
	if err := s.BillingStore.SetStripeCustomer(ctx, wsID, customerID); err != nil {
		return none, err
	}
	return do(customerID)
}

// checkoutSeats returns the number of seats to pay for: one for each editor of the
// workspace (principal.Editors), the owner among them. A request may be for more,
// and one for fewer is rejected.
func (s *Server) checkoutSeats(ctx context.Context, wsID string, requested int) (int, error) {
	editors, err := s.editorsOf(ctx, wsID)
	if err != nil {
		return 0, fmt.Errorf("count the workspace's editors: %w", err)
	}
	if requested == 0 {
		requested = max(len(editors), billing.MinSeats)
	}
	if requested < len(editors) {
		return 0, refusal.Newf("the workspace has %d editors, so it needs at least %d seats", len(editors), len(editors))
	}
	return planSeats(requested)
}

// errPaymentClosed rejects a purchase on a server where nobody has opened payment.
const errPaymentClosed = "payment is not open yet"

// purchaseReady writes the response for a purchase that is not possible, and the
// caller returns its error. While payment is closed the server sells nothing. The
// owner of an existing subscription still manages it. Credits are for a workspace
// that can use them, so a read-only one has to subscribe first.
func (s *Server) purchaseReady(c *echo.Context, wsID string, sub *billing.Subscription, kind billing.PaymentKind) error {
	if !s.paymentOpenFor(sub) {
		return answered(c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errPaymentClosed}))
	}
	if kind == billing.PayCredits {
		if why := s.readOnly(c.Request().Context(), wsID); why != nil {
			return answered(rejectReadOnly(c, why))
		}
	}
	return nil
}

// startNow stores that the customer asked for a start before the days for a withdrawal
// are over, and rejects a purchase without it. Only after such a request can Bowrain take
// the price of used credits off a refund. The customer sees both before they agree. A
// purchase also needs a customer who has accepted the terms of service.
func (s *Server) startNow(c *echo.Context, kind billing.PurchaseKind, asked bool) error {
	if !asked {
		return answered(apiErr(c, http.StatusBadRequest, "start_now is required"))
	}
	userID, _ := c.Get("user_id").(string)
	if err := s.termsAccepted(c, userID); err != nil {
		return err
	}
	store, ok := s.BillingStore.(billing.PurchaseStore)
	if !ok {
		return nil
	}
	wsID, _ := c.Get("workspace_id").(string)
	if err := store.RequestStart(c.Request().Context(), wsID, kind, userID, time.Now()); err != nil {
		return answered(serverErr(c, err))
	}
	return nil
}

// shownSubscription is a billing record as the API returns it. While payment is
// closed a trial without a card has no end, so the stored date is left out.
func (s *Server) shownSubscription(sub *billing.Subscription) *billing.Subscription {
	if sub == nil || sub.TrialEndsAt == nil || hasPaidPlan(sub) || s.paymentOpenFor(sub) {
		return sub
	}
	shown := *sub
	shown.TrialEndsAt = nil
	return &shown
}

// readOnlyState is why a workspace is read-only, as the API returns it beside what a
// person may do.
type readOnlyState struct {
	Reason  billing.ReadOnlyReason `json:"reason"`
	Message string                 `json:"message"`
	// Editors and Seats are there for a workspace with more editors than paid seats.
	Editors int `json:"editors,omitempty"`
	Seats   int `json:"seats,omitempty"`
}

// readOnlyState returns nil for a workspace that may be changed.
func (s *Server) readOnlyState(ctx context.Context, wsID string) *readOnlyState {
	why := s.readOnly(ctx, wsID)
	if why == nil {
		return nil
	}
	return &readOnlyState{Reason: why.Reason, Message: why.Error(), Editors: why.Editors, Seats: why.Seats}
}

// HandleCreatePortal creates a Stripe Customer Portal session and returns the URL.
// POST /api/v1/:ws/billing/portal
func (s *Server) HandleCreatePortal(c *echo.Context) error {
	account, sub, err := s.accountOf(c)
	if err != nil {
		return err
	}

	if err := s.requireBillingOwner(c); err != nil {
		return err
	}

	if sub == nil || sub.StripeCustomerID == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "no active subscription"})
	}

	var req struct {
		ReturnURL string `json:"return_url"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}

	url, err := account.client.CreatePortalSession(c.Request().Context(), sub.StripeCustomerID, req.ReturnURL)
	if errors.Is(err, billing.ErrNoStripeCustomer) {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "no active subscription"})
	}
	if err != nil {
		return serverErr(c, err)
	}

	return c.JSON(http.StatusOK, map[string]string{
		"portal_url": url,
	})
}

// HandleGetInvoices returns invoice history from Stripe, to the owner, who
// manages billing.
// GET /api/v1/:ws/billing/invoices
func (s *Server) HandleGetInvoices(c *echo.Context) error {
	if err := s.requireBillingOwner(c); err != nil {
		return err
	}
	account, sub, err := s.accountOf(c)
	if err != nil {
		return err
	}
	if sub == nil || sub.StripeCustomerID == "" {
		return c.JSON(http.StatusOK, map[string]any{"invoices": []any{}})
	}

	invoices, err := account.client.GetInvoices(c.Request().Context(), sub.StripeCustomerID, 25)
	if err != nil {
		return serverErr(c, err)
	}

	return c.JSON(http.StatusOK, map[string]any{
		"invoices": invoices,
	})
}

// HandleBuyCredits creates a one-time Stripe Checkout session for purchasing credit packs.
// POST /api/v1/:ws/billing/buy-credits
func (s *Server) HandleBuyCredits(c *echo.Context) error {
	account, sub, err := s.accountOf(c)
	if err != nil {
		return err
	}
	if account.creditPriceID == "" {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "credit pack purchases not configured"})
	}

	if err := s.requireBillingOwner(c); err != nil {
		return err
	}

	wsID, _ := c.Get("workspace_id").(string)
	ctx := c.Request().Context()
	if err := s.purchaseReady(c, wsID, sub, billing.PayCredits); err != nil {
		return err
	}

	var req struct {
		SuccessURL string `json:"success_url"`
		CancelURL  string `json:"cancel_url"`
		StartNow   bool   `json:"start_now"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}
	if req.SuccessURL == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "success_url is required"})
	}
	if err := s.startNow(c, billing.PurchaseCredits, req.StartNow); err != nil {
		return err
	}

	sub, unlock, err := s.lockAccount(ctx, wsID, account)
	if err != nil {
		return refusedOr(c, http.StatusConflict, err)
	}
	defer unlock()
	var customerID string
	if sub != nil {
		customerID = sub.StripeCustomerID
	}
	url, err := withStripeCustomer(s, c, account, wsID, customerID, func(customerID string) (string, error) {
		return account.client.CreatePaymentCheckout(ctx, customerID, account.creditPriceID, req.SuccessURL, req.CancelURL, map[string]string{
			"workspace_id": wsID,
			"type":         "credit_pack",
		})
	})
	if err != nil {
		return serverErr(c, err)
	}

	return c.JSON(http.StatusOK, map[string]string{
		"checkout_url": url,
	})
}

// HandleStripeWebhook processes the events of the Stripe account that sells.
// POST /api/webhooks/stripe
func (s *Server) HandleStripeWebhook(c *echo.Context) error {
	return handleStripeEvent(c, s.WebhookHandler)
}

// HandleStripeSandboxWebhook processes the events of the Stripe sandbox.
// POST /api/webhooks/stripe/sandbox
func (s *Server) HandleStripeSandboxWebhook(c *echo.Context) error {
	if s.sandboxAccount == nil {
		return handleStripeEvent(c, nil)
	}
	return handleStripeEvent(c, s.sandboxAccount.webhooks)
}

func handleStripeEvent(c *echo.Context, handler *billing.WebhookHandler) error {
	if handler == nil || !handler.Verifies() {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "stripe webhooks not configured"})
	}

	// Cap the webhook body before the signature check: a Stripe event is small,
	// and an unauthenticated caller must not be able to make the server buffer an
	// arbitrarily large body ahead of verification.
	body, err := io.ReadAll(io.LimitReader(c.Request().Body, 1<<20))
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "failed to read body"})
	}

	sig := c.Request().Header.Get("Stripe-Signature")
	if sig == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "missing stripe signature"})
	}

	if err := handler.HandleWebhook(body, sig); err != nil {
		return refusedOr(c, http.StatusBadRequest, err)
	}

	return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
}

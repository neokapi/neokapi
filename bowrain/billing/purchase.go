package billing

import (
	"context"
	"errors"
	"fmt"

	"github.com/stripe/stripe-go/v87"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
)

// PlanRequest is a plan that the owner of a workspace wants, with its seats.
type PlanRequest struct {
	WorkspaceID string
	CustomerID  string
	// CurrentSubscriptionID is the subscription Bowrain has for the workspace,
	// or "".
	CurrentSubscriptionID string
	Plan                  Plan
	PriceID               string
	Seats                 int
	// TrialDays starts a new subscription with a trial.
	TrialDays int
	// SuccessURL is where the person returns after the change, and CancelURL
	// without one.
	SuccessURL string
	CancelURL  string
}

// PlanPageKind is what the page behind a plan request does.
type PlanPageKind string

const (
	// PlanPageCheckout takes the payment for a new subscription.
	PlanPageCheckout PlanPageKind = "checkout"
	// PlanPageChange confirms the wanted plan and seats of the subscription the
	// workspace has.
	PlanPageChange PlanPageKind = "change"
	// PlanPageManage shows the subscription, which something else must be done
	// for first: an open invoice, a pause, a cancellation or a scheduled change.
	PlanPageManage PlanPageKind = "manage"
)

// PlanPage is the page at Stripe on which the person completes the request.
type PlanPage struct {
	Kind PlanPageKind
	URL  string
}

// errPaymentInProgress is returned while a first payment is being processed.
var errPaymentInProgress = refusal.New("a payment for this workspace is in progress. Try again in a few minutes")

// OpenPlanPage returns the page for a plan request. A workspace gets a new
// subscription only when it has none that is open, so it never pays for two:
//
//   - active and trialing: the page confirms the change of the subscription.
//   - past_due, unpaid and paused: the page shows the subscription, because
//     Stripe changes it only after the open invoice is paid or it is resumed.
//     The same applies to a subscription with a cancellation or a scheduled
//     change, and to one that has the wanted plan and seats.
//   - incomplete: a first payment is being processed, and the request is
//     rejected.
//   - canceled and incomplete_expired: the subscription has ended, and the page
//     takes the payment for a new one.
//
// The caller has the billing lock of the workspace (BillingStore.LockBilling).
func (c *StripeClient) OpenPlanPage(ctx context.Context, req PlanRequest) (PlanPage, error) {
	// A payment page that is still open in another tab could start a second
	// subscription, so it ends here. Stripe also ends its unpaid subscription.
	if err := c.expireSubscriptionCheckouts(ctx, req.CustomerID); err != nil {
		return PlanPage{}, err
	}
	subs, err := c.UnfinishedSubscriptions(ctx, req.CustomerID)
	if err != nil {
		return PlanPage{}, err
	}
	if current, ok := currentOf(subs, req.CurrentSubscriptionID); ok {
		return c.changePage(ctx, req, current)
	}
	if len(subs) > 0 {
		return PlanPage{}, errPaymentInProgress
	}
	url, err := c.CreateCheckoutSessionWithOptions(ctx, req.CustomerID, req.PriceID, req.SuccessURL, req.CancelURL, CheckoutOptions{
		Quantity:  int64(req.Seats),
		TrialDays: req.TrialDays,
		Metadata:  planMetadata(req.WorkspaceID, req.Plan, req.Seats),
	})
	if err != nil {
		return PlanPage{}, err
	}
	return PlanPage{Kind: PlanPageCheckout, URL: url}, nil
}

// currentOf returns the open subscription a change applies to: the one Bowrain
// has for the workspace, else the newest. subs is sorted from the newest.
func currentOf(subs []StripeSubscription, currentID string) (StripeSubscription, bool) {
	var newest StripeSubscription
	for _, s := range subs {
		if !s.Open() {
			continue
		}
		if s.ID == currentID {
			return s, true
		}
		if newest.ID == "" {
			newest = s
		}
	}
	return newest, newest.ID != ""
}

// changePage returns the portal page for a change of the subscription.
func (c *StripeClient) changePage(ctx context.Context, req PlanRequest, current StripeSubscription) (PlanPage, error) {
	back := req.CancelURL
	if back == "" {
		back = req.SuccessURL
	}
	changeable := current.Status == stripe.SubscriptionStatusActive || current.Status == stripe.SubscriptionStatusTrialing
	same := current.PriceID == req.PriceID && current.Seats == req.Seats
	if !changeable || same || current.CancelAt != nil || current.ScheduleID != "" {
		url, err := c.createPortalSession(ctx, req.CustomerID, back, nil)
		return PlanPage{Kind: PlanPageManage, URL: url}, err
	}
	url, err := c.createPortalSession(ctx, req.CustomerID, back, &stripe.BillingPortalSessionCreateFlowDataParams{
		Type: stripe.String(string(stripe.BillingPortalSessionFlowTypeSubscriptionUpdateConfirm)),
		SubscriptionUpdateConfirm: &stripe.BillingPortalSessionCreateFlowDataSubscriptionUpdateConfirmParams{
			Subscription: stripe.String(current.ID),
			Items: []*stripe.BillingPortalSessionCreateFlowDataSubscriptionUpdateConfirmItemParams{{
				ID:       stripe.String(current.ItemID),
				Price:    stripe.String(req.PriceID),
				Quantity: new(int64(req.Seats)),
			}},
		},
		AfterCompletion: &stripe.BillingPortalSessionCreateFlowDataAfterCompletionParams{
			Type:     stripe.String(string(stripe.BillingPortalSessionFlowAfterCompletionTypeRedirect)),
			Redirect: &stripe.BillingPortalSessionCreateFlowDataAfterCompletionRedirectParams{ReturnURL: stripe.String(req.SuccessURL)},
		},
	})
	return PlanPage{Kind: PlanPageChange, URL: url}, err
}

// expireSubscriptionCheckouts ends the customer's open Checkout sessions for a
// subscription. Those for a credit pack stay.
func (c *StripeClient) expireSubscriptionCheckouts(ctx context.Context, customerID string) error {
	return c.expireCheckouts(ctx, customerID, func(sess *stripe.CheckoutSession) bool {
		return sess.Mode == stripe.CheckoutSessionModeSubscription
	})
}

// expireCheckouts ends the customer's open Checkout sessions that ends returns
// true for.
func (c *StripeClient) expireCheckouts(ctx context.Context, customerID string, ends func(*stripe.CheckoutSession) bool) error {
	params := &stripe.CheckoutSessionListParams{
		Customer: stripe.String(customerID),
		Status:   stripe.String(string(stripe.CheckoutSessionStatusOpen)),
	}
	params.Limit = stripe.Int64(100)
	var open []string
	for sess, err := range c.sc.V1CheckoutSessions.List(ctx, params).All(ctx) {
		if noCustomerInStripe(err) {
			return ErrNoStripeCustomer
		}
		if err != nil {
			return fmt.Errorf("list checkout sessions: %w", err)
		}
		if ends(sess) {
			open = append(open, sess.ID)
		}
	}
	for _, id := range open {
		_, err := c.sc.V1CheckoutSessions.Expire(ctx, id, nil)
		if err == nil {
			continue
		}
		// Stripe rejects this for a session that was paid in the meantime, and
		// the list of subscriptions that follows has the result of that payment.
		// A session that is still open could be paid beside the next one.
		sess, rerr := c.sc.V1CheckoutSessions.Retrieve(ctx, id, nil)
		if rerr != nil || sess.Status == stripe.CheckoutSessionStatusOpen {
			return fmt.Errorf("end checkout session %s: %w", id, errors.Join(err, rerr))
		}
	}
	return nil
}

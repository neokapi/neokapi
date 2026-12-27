package billing

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/stripe/stripe-go/v87"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
)

// PaymentKind is what the owner pays for in the payment form.
type PaymentKind string

const (
	// PayPlan is the first payment of a plan.
	PayPlan PaymentKind = "plan"
	// PayCredits is a credit pack.
	PayCredits PaymentKind = "credit_pack"
)

// PaymentRequest is a payment form that the owner of a workspace opens.
type PaymentRequest struct {
	Kind        PaymentKind
	WorkspaceID string
	CustomerID  string
	// Plan, PriceID and Seats are for PayPlan, and PriceID for
	// PayCredits too.
	Plan    Plan
	PriceID string
	Seats   int
	// ReturnURL is where the owner returns from the page of a bank.
	ReturnURL string
}

// PaymentForm is what the page needs to show the payment form.
type PaymentForm struct {
	ID           string `json:"id"`
	ClientSecret string `json:"client_secret"`
}

// errHasPlan is returned for the first payment of a plan when the workspace
// pays for one.
var errHasPlan = refusal.New("the workspace has a paid plan. Change that plan instead")

// OpenPaymentForm creates the Checkout session of a payment form.
//
// The caller has the billing lock of the workspace (BillingStore.LockBilling).
func (c *StripeClient) OpenPaymentForm(ctx context.Context, req PaymentRequest) (PaymentForm, error) {
	var params *stripe.CheckoutSessionCreateParams
	metadata := map[string]string{"workspace_id": req.WorkspaceID}
	switch req.Kind {
	case PayPlan:
		if err := c.expireSubscriptionCheckouts(ctx, req.CustomerID); err != nil {
			return PaymentForm{}, err
		}
		subs, err := c.UnfinishedSubscriptions(ctx, req.CustomerID)
		if err != nil {
			return PaymentForm{}, err
		}
		if _, ok := currentOf(subs, ""); ok {
			return PaymentForm{}, errHasPlan
		}
		if len(subs) > 0 {
			return PaymentForm{}, errPaymentInProgress
		}
		metadata = planMetadata(req.WorkspaceID, req.Plan, req.Seats)
		params = subscriptionSession(req.PriceID, int64(req.Seats), metadata)
	case PayCredits:
		metadata["type"] = string(PayCredits)
		params = paymentSession(req.PriceID)
	default:
		return PaymentForm{}, fmt.Errorf("unknown payment %q", req.Kind)
	}
	sess, err := c.createSession(ctx, params, req.CustomerID, metadata, inForm(req.ReturnURL))
	if err != nil {
		return PaymentForm{}, err
	}
	return PaymentForm{ID: sess.ID, ClientSecret: sess.ClientSecret}, nil
}

// planMetadata is on the Checkout session of a plan and on its subscription. The
// checkout.session.completed webhook applies the plan and the seats from it when
// it cannot read the subscription.
func planMetadata(workspaceID string, plan Plan, seats int) map[string]string {
	return map[string]string{
		"workspace_id": workspaceID,
		"plan":         string(plan),
		"seats":        strconv.Itoa(seats),
	}
}

// FormState is the state of a payment form.
type FormState struct {
	ID             string
	Kind           PaymentKind
	WorkspaceID    string
	SubscriptionID string
	// Complete is false for a form that is open or expired.
	Complete bool
	// Paid is false while the money is on its way.
	Paid bool
}

// ErrNoPayment is returned for a payment form that Stripe does not have.
var ErrNoPayment = errors.New("no such payment")

// PaymentFormState returns the state of a payment form, or ErrNoPayment.
func (c *StripeClient) PaymentFormState(ctx context.Context, id string) (FormState, error) {
	sess, err := c.sc.V1CheckoutSessions.Retrieve(ctx, id, nil)
	if missingInStripe(err) {
		return FormState{}, ErrNoPayment
	}
	if err != nil {
		return FormState{}, fmt.Errorf("read checkout session: %w", err)
	}
	return formState(sess), nil
}

func formState(sess *stripe.CheckoutSession) FormState {
	f := FormState{
		ID:          sess.ID,
		Kind:        PayPlan,
		WorkspaceID: sess.Metadata["workspace_id"],
		Complete:    sess.Status == stripe.CheckoutSessionStatusComplete,
		Paid:        sess.PaymentStatus != stripe.CheckoutSessionPaymentStatusUnpaid,
	}
	if kind := sess.Metadata["type"]; kind != "" {
		f.Kind = PaymentKind(kind)
	}
	if sess.Subscription != nil {
		f.SubscriptionID = sess.Subscription.ID
	}
	return f
}

// CardPage returns the page at Stripe on which the owner changes the card that
// pays the next invoices. Stripe is the seller, and only its own page can change
// the payment method of such a subscription.
func (c *StripeClient) CardPage(ctx context.Context, customerID, returnURL string) (string, error) {
	return c.createPortalSession(ctx, customerID, returnURL, &stripe.BillingPortalSessionCreateFlowDataParams{
		Type: stripe.String(string(stripe.BillingPortalSessionFlowTypePaymentMethodUpdate)),
		AfterCompletion: &stripe.BillingPortalSessionCreateFlowDataAfterCompletionParams{
			Type:     stripe.String(string(stripe.BillingPortalSessionFlowAfterCompletionTypeRedirect)),
			Redirect: &stripe.BillingPortalSessionCreateFlowDataAfterCompletionRedirectParams{ReturnURL: stripe.String(returnURL)},
		},
	})
}

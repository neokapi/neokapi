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
	// PayCard is a new card for the next payments. The form takes no money.
	PayCard PaymentKind = "card"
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
	// TrialDays starts the plan with a trial. The form states its length and the first
	// payment after it.
	TrialDays int
	// ReturnURL is where the owner returns from the page of a bank.
	ReturnURL string
	Look      FormLook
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
// Stripe is the seller in each payment (createSession). It does not offer that for
// a form that only stores a card, so that form has no seller: nobody buys in it.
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
		params = subscriptionSession(req.PriceID, int64(req.Seats), req.TrialDays, metadata)
	case PayCredits:
		metadata["type"] = string(PayCredits)
		params = paymentSession(req.PriceID)
	case PayCard:
		metadata["type"] = string(PayCard)
		sess, err := c.openSession(ctx, cardSession(), req.CustomerID, metadata, inForm(req.ReturnURL, req.Look))
		if err != nil {
			return PaymentForm{}, err
		}
		return PaymentForm{ID: sess.ID, ClientSecret: sess.ClientSecret}, nil
	default:
		return PaymentForm{}, fmt.Errorf("unknown payment %q", req.Kind)
	}
	sess, err := c.createSession(ctx, params, req.CustomerID, metadata, inForm(req.ReturnURL, req.Look))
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

// UseCard makes the card of a completed form pay the workspace's invoices, and
// pays an invoice that is open. A second time changes nothing.
//
// Stripe is the seller of the subscription and rejects a change of its card. It
// charges that card until the customer no longer has it, and then the default card
// of the customer. So the new card becomes the default first, and only then is the
// card from before detached.
//
// A card that the customer has added after this one stays.
//
// The caller has the billing lock of the workspace (BillingStore.LockBilling).
func (c *StripeClient) UseCard(ctx context.Context, sessionID, subscriptionID string) (PaymentOutcome, error) {
	done := PaymentOutcome{Status: PaymentDone}
	params := &stripe.CheckoutSessionRetrieveParams{}
	params.AddExpand("setup_intent.payment_method")
	params.AddExpand("customer.invoice_settings.default_payment_method")
	sess, err := c.sc.V1CheckoutSessions.Retrieve(ctx, sessionID, params)
	if err != nil {
		return PaymentOutcome{}, fmt.Errorf("read checkout session: %w", err)
	}
	if sess.SetupIntent == nil || sess.SetupIntent.PaymentMethod == nil || sess.Customer == nil {
		return PaymentOutcome{}, fmt.Errorf("checkout session %s has no card", sessionID)
	}
	card := sess.SetupIntent.PaymentMethod
	if card.Customer == nil {
		// A later card has replaced this one.
		return done, nil
	}
	var before *stripe.PaymentMethod
	if sess.Customer.InvoiceSettings != nil {
		before = sess.Customer.InvoiceSettings.DefaultPaymentMethod
	}
	if before != nil && before.Created > card.Created {
		return done, nil
	}
	sub, err := c.subscriptionWithDetails(ctx, subscriptionID)
	if errors.Is(err, ErrNoStripeSubscription) || err == nil && !stripeSubscription(sub).Open() {
		return done, nil
	}
	if err != nil {
		return PaymentOutcome{}, err
	}
	if before == nil || before.ID != card.ID {
		_, err = c.sc.V1Customers.Update(ctx, sess.Customer.ID, &stripe.CustomerUpdateParams{
			InvoiceSettings: &stripe.CustomerUpdateInvoiceSettingsParams{DefaultPaymentMethod: stripe.String(card.ID)},
		})
		if err != nil {
			return PaymentOutcome{}, fmt.Errorf("set the customer's card: %w", err)
		}
	}
	for _, old := range []*stripe.PaymentMethod{before, sub.DefaultPaymentMethod} {
		if err := c.detachOther(ctx, old, card); err != nil {
			return PaymentOutcome{}, err
		}
	}
	// The invoice of a waiting change is paid when the owner asks for the change
	// again, never by a new card.
	if sub.PendingUpdate != nil {
		return done, nil
	}
	return c.payLatest(ctx, sub)
}

// detachOther detaches a card from its customer, unless it is the card to keep or
// is detached already.
func (c *StripeClient) detachOther(ctx context.Context, old, keep *stripe.PaymentMethod) error {
	if old == nil || old.Customer == nil || old.ID == keep.ID {
		return nil
	}
	if _, err := c.sc.V1PaymentMethods.Detach(ctx, old.ID, nil); err != nil {
		return fmt.Errorf("detach the card from before: %w", err)
	}
	return nil
}

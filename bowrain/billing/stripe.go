package billing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strconv"

	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/stripe/stripe-go/v87"
)

// StripeClient wraps the Stripe SDK for billing operations.
type StripeClient struct {
	sc     *stripe.Client
	prices prices
}

// StripeOption configures a StripeClient.
type StripeOption func(*stripeOptions)

type stripeOptions struct {
	apiURL string
}

// WithStripeAPI sends the requests to the server at url instead of Stripe. The
// tests point it at a server of their own.
func WithStripeAPI(url string) StripeOption {
	return func(o *stripeOptions) { o.apiURL = url }
}

// NewStripeClient creates a StripeClient with the given secret key.
func NewStripeClient(secretKey string, opts ...StripeOption) *StripeClient {
	var o stripeOptions
	for _, opt := range opts {
		opt(&o)
	}
	var clientOpts []stripe.ClientOption
	if o.apiURL != "" {
		clientOpts = append(clientOpts, stripe.WithBackends(stripe.NewBackendsWithConfig(&stripe.BackendConfig{
			URL:               stripe.String(o.apiURL),
			MaxNetworkRetries: stripe.Int64(0),
		})))
	}
	return &StripeClient{sc: stripe.NewClient(secretKey, clientOpts...)}
}

// CreateCustomer creates a Stripe customer for a workspace.
func (c *StripeClient) CreateCustomer(ctx context.Context, workspaceID, email, name string) (string, error) {
	params := &stripe.CustomerCreateParams{
		Email: stripe.String(email),
		Name:  stripe.String(name),
	}
	params.AddMetadata("workspace_id", workspaceID)

	cust, err := c.sc.V1Customers.Create(ctx, params)
	if err != nil {
		return "", fmt.Errorf("create stripe customer: %w", err)
	}
	return cust.ID, nil
}

// CheckoutOptions configures optional checkout behavior.
type CheckoutOptions struct {
	Metadata map[string]string
	// Quantity is the subscription quantity, for a per-seat plan (Team) this is
	// the seat count Stripe multiplies the per-seat price by. Zero means 1.
	Quantity int64
	// TrialDays starts the subscription with a trial (OfferTrial). Zero means none.
	TrialDays int
}

// CreateCheckoutSessionWithOptions creates a Stripe Checkout session for a
// subscription and returns the address of its page.
func (c *StripeClient) CreateCheckoutSessionWithOptions(ctx context.Context, customerID, priceID, successURL, cancelURL string, opts CheckoutOptions) (string, error) {
	params := subscriptionSession(priceID, max(opts.Quantity, 1), opts.TrialDays, opts.Metadata)
	sess, err := c.createSession(ctx, params, customerID, opts.Metadata, onStripePage(successURL, cancelURL))
	if err != nil {
		return "", err
	}
	return sess.URL, nil
}

// CreatePaymentCheckout creates a one-time payment checkout session (e.g. credit packs).
func (c *StripeClient) CreatePaymentCheckout(ctx context.Context, customerID, priceID, successURL, cancelURL string, metadata map[string]string) (string, error) {
	sess, err := c.createSession(ctx, paymentSession(priceID), customerID, metadata, onStripePage(successURL, cancelURL))
	if err != nil {
		return "", err
	}
	return sess.URL, nil
}

// subscriptionSession has the parameters of a session for a new subscription. With
// trialDays the form takes a card, and the first payment is due after them.
func subscriptionSession(priceID string, quantity int64, trialDays int, metadata map[string]string) *stripe.CheckoutSessionCreateParams {
	params := &stripe.CheckoutSessionCreateParams{
		Mode:      stripe.String(string(stripe.CheckoutSessionModeSubscription)),
		LineItems: sessionItem(priceID, quantity),
		// The metadata is on the subscription too, so that webhooks can route its
		// events.
		SubscriptionData: &stripe.CheckoutSessionCreateSubscriptionDataParams{Metadata: metadata},
	}
	if trialDays > 0 {
		params.SubscriptionData.TrialPeriodDays = new(int64(trialDays))
	}
	return params
}

// paymentSession has the parameters of a session for one payment.
func paymentSession(priceID string) *stripe.CheckoutSessionCreateParams {
	return &stripe.CheckoutSessionCreateParams{
		Mode:      stripe.String(string(stripe.CheckoutSessionModePayment)),
		LineItems: sessionItem(priceID, 1),
	}
}

// cardSession has the parameters of a session that stores a card and takes no
// money.
func cardSession() *stripe.CheckoutSessionCreateParams {
	return &stripe.CheckoutSessionCreateParams{
		Mode:                      stripe.String(string(stripe.CheckoutSessionModeSetup)),
		AllowedPaymentMethodTypes: stripe.StringSlice([]string{"card"}),
	}
}

func sessionItem(priceID string, quantity int64) []*stripe.CheckoutSessionCreateLineItemParams {
	return []*stripe.CheckoutSessionCreateLineItemParams{{Price: stripe.String(priceID), Quantity: new(quantity)}}
}

// sessionPlace sets where the person completes a Checkout session.
type sessionPlace func(*stripe.CheckoutSessionCreateParams)

// onStripePage is the page of the session at Stripe.
func onStripePage(successURL, cancelURL string) sessionPlace {
	return func(params *stripe.CheckoutSessionCreateParams) {
		params.SuccessURL = stripe.String(successURL)
		if cancelURL != "" {
			params.CancelURL = stripe.String(cancelURL)
		}
	}
}

// inForm is the payment form in Bowrain's own page. The person returns to
// returnURL only from a payment method that has a page of its own, such as a bank.
func inForm(returnURL string) sessionPlace {
	return func(params *stripe.CheckoutSessionCreateParams) {
		params.UIMode = stripe.String(string(stripe.CheckoutSessionUIModeEmbeddedPage))
		params.RedirectOnCompletion = stripe.String(string(stripe.CheckoutSessionRedirectOnCompletionIfRequired))
		params.ReturnURL = stripe.String(returnURL)
	}
}

// createSession creates the Checkout session of a payment.
//
// Stripe is the seller (Managed Payments): its form asks for the address and the
// VAT number, adds the VAT to the price and sends the receipt. Stripe rejects a
// session that sets any of that itself, or that limits the payment methods.
func (c *StripeClient) createSession(ctx context.Context, params *stripe.CheckoutSessionCreateParams, customerID string, metadata map[string]string, place sessionPlace) (*stripe.CheckoutSession, error) {
	params.ManagedPayments = &stripe.CheckoutSessionCreateManagedPaymentsParams{Enabled: new(true)}
	return c.openSession(ctx, params, customerID, metadata, place)
}

// openSession creates a Checkout session of a customer.
func (c *StripeClient) openSession(ctx context.Context, params *stripe.CheckoutSessionCreateParams, customerID string, metadata map[string]string, place sessionPlace) (*stripe.CheckoutSession, error) {
	params.Customer = stripe.String(customerID)
	params.Metadata = metadata
	place(params)

	sess, err := c.sc.V1CheckoutSessions.Create(ctx, params)
	if noCustomerInStripe(err) {
		return nil, ErrNoStripeCustomer
	}
	if err != nil {
		return nil, fmt.Errorf("create %s checkout session: %w", stripe.StringValue(params.Mode), err)
	}
	return sess, nil
}

// CreatePortalSession creates a Stripe Customer Portal session for managing subscriptions.
func (c *StripeClient) CreatePortalSession(ctx context.Context, customerID, returnURL string) (string, error) {
	return c.createPortalSession(ctx, customerID, returnURL, nil)
}

// createPortalSession creates a session of the customer portal. Without a flow
// it opens the portal's first page.
func (c *StripeClient) createPortalSession(ctx context.Context, customerID, returnURL string, flow *stripe.BillingPortalSessionCreateFlowDataParams) (string, error) {
	params := &stripe.BillingPortalSessionCreateParams{
		Customer: stripe.String(customerID),
		FlowData: flow,
	}
	if returnURL != "" {
		params.ReturnURL = stripe.String(returnURL)
	}
	sess, err := c.sc.V1BillingPortalSessions.Create(ctx, params)
	if noCustomerInStripe(err) {
		return "", ErrNoStripeCustomer
	}
	if err != nil {
		return "", fmt.Errorf("create portal session: %w", err)
	}
	return sess.URL, nil
}

// missingInStripe reports whether err is Stripe's answer for an object that it
// does not have.
func missingInStripe(err error) bool {
	var serr *stripe.Error
	return errors.As(err, &serr) && serr.Code == stripe.ErrorCodeResourceMissing
}

// noCustomerInStripe reports whether Stripe rejected a request because it does
// not have the customer in it.
func noCustomerInStripe(err error) bool {
	serr, ok := errors.AsType[*stripe.Error](err)
	return ok && serr.Code == stripe.ErrorCodeResourceMissing && serr.Param == "customer"
}

// ReportMeterEvent sends a meter event to Stripe for usage-based billing.
// This is called asynchronously and errors are logged, not returned.
// An idempotency key is derived from the dimensions to prevent duplicate billing.
func (c *StripeClient) ReportMeterEvent(ctx context.Context, customerID, eventName string, value int64, dimensions map[string]string) {
	params := &stripe.V2BillingMeterEventCreateParams{
		EventName: stripe.String(eventName),
		Payload: map[string]string{
			"value":              strconv.FormatInt(value, 10),
			"stripe_customer_id": customerID,
		},
	}
	maps.Copy(params.Payload, dimensions)

	// Idempotency key prevents duplicate meter events on retries. It is derived
	// deterministically from the correlation reference id (job/chunk/message),
	// NOT a wall-clock bucket: a retry of the same deduction reuses the exact key
	// (Stripe de-duplicates it), and two distinct deductions never collide the
	// way a per-second timestamp bucket did (Epic 004).
	wsID := dimensions["workspace_id"]
	op := dimensions["operation_type"]
	refID := dimensions["reference_id"]
	if wsID != "" || refID != "" {
		params.Identifier = stripe.String(meterEventIdentifier(wsID, eventName, op, refID))
	}

	// Detached from the caller's cancellation (a best-effort meter event should
	// still record if the request goes away) but keeps its trace/values.
	if _, err := c.sc.V2BillingMeterEvents.Create(context.WithoutCancel(ctx), params); err != nil {
		slog.Info("stripe meter event error", "error", err)
	}
}

// meterEventIdentifier derives a deterministic Stripe meter-event idempotency
// key from the billing dimensions. The same (workspace, event, operation,
// reference) always maps to the same identifier, so a retried report is
// de-duplicated by Stripe rather than double-counted, and distinct references
// never collide. Callers must pass a reference id that is unique per logical
// deduction and stable across retries (e.g. "<jobID>:<chunkOffset>"). Hashing
// keeps the identifier a fixed, charset-safe length regardless of input.
func meterEventIdentifier(workspaceID, eventName, op, refID string) string {
	sum := sha256.Sum256([]byte(partjoin.Join('|', partjoin.NULEscape, workspaceID, eventName, op, refID)))
	return hex.EncodeToString(sum[:])
}

// StripeInvoice represents a simplified invoice for API responses.
type StripeInvoice struct {
	ID         string `json:"id"`
	Number     string `json:"number"`
	Status     string `json:"status"`
	Total      int64  `json:"total"`
	AmountDue  int64  `json:"amount_due"`
	AmountPaid int64  `json:"amount_paid"`
	Currency   string `json:"currency"`
	Created    int64  `json:"created"`
	InvoicePDF string `json:"invoice_pdf"`
	HostedURL  string `json:"hosted_url"`
}

// GetInvoices returns the newest invoices of a customer, at most limit. A draft
// and a void invoice need no payment, so they are left out.
func (c *StripeClient) GetInvoices(ctx context.Context, customerID string, limit int) ([]StripeInvoice, error) {
	params := &stripe.InvoiceListParams{Customer: stripe.String(customerID)}
	params.Limit = new(int64(limit))
	params.Single = true

	invoices := []StripeInvoice{}
	for inv, err := range c.sc.V1Invoices.List(ctx, params).All(ctx) {
		if err != nil {
			return nil, fmt.Errorf("list invoices: %w", err)
		}
		if inv.Status == stripe.InvoiceStatusDraft || inv.Status == stripe.InvoiceStatusVoid {
			continue
		}
		invoices = append(invoices, StripeInvoice{
			ID:         inv.ID,
			Number:     inv.Number,
			Status:     string(inv.Status),
			Total:      inv.Total,
			AmountDue:  inv.AmountDue,
			AmountPaid: inv.AmountPaid,
			Currency:   string(inv.Currency),
			Created:    inv.Created,
			InvoicePDF: inv.InvoicePDF,
			HostedURL:  inv.HostedInvoiceURL,
		})
	}
	return invoices, nil
}

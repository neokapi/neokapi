package billing

import (
	"context"
	"errors"
	"fmt"

	"github.com/stripe/stripe-go/v87"
)

// This file has every setting for VAT that Bowrain sends to Stripe, and no other
// file sends one. Stripe Tax calculates the VAT: the prices are without VAT, and
// Stripe adds it for the address of the customer. Without WithTax, no request has
// a setting for VAT and every amount is the price.

// WithTax adds VAT to everything a workspace pays for. The Stripe account needs
// an active Stripe Tax.
func WithTax() StripeOption {
	return func(o *stripeOptions) { o.tax = true }
}

// AddsTax reports whether VAT is added to the prices.
func (c *StripeClient) AddsTax() bool { return c != nil && c.tax }

// ErrAddressNeeded is returned when Stripe cannot calculate the VAT, because the
// customer has no address or one that Stripe does not recognize.
var ErrAddressNeeded = errors.New("the billing address is missing or not complete")

// taxError returns ErrAddressNeeded for a request that Stripe rejected because of
// the customer's address, and any other error unchanged.
func taxError(err error) error {
	if serr, ok := errors.AsType[*stripe.Error](err); ok && serr.Code == stripe.ErrorCodeCustomerTaxLocationInvalid {
		return ErrAddressNeeded
	}
	return err
}

// taxSession adds VAT to a Checkout session. The session then also takes the
// address, the name and the tax number of the company, and saves them for the
// customer. A session for a new card has no amount, so it has no VAT.
func (c *StripeClient) taxSession(params *stripe.CheckoutSessionCreateParams) {
	mode := stripe.CheckoutSessionMode(stripe.StringValue(params.Mode))
	if !c.tax || mode == stripe.CheckoutSessionModeSetup {
		return
	}
	params.AutomaticTax = &stripe.CheckoutSessionCreateAutomaticTaxParams{Enabled: new(true)}
	params.BillingAddressCollection = stripe.String(string(stripe.CheckoutSessionBillingAddressCollectionRequired))
	params.TaxIDCollection = &stripe.CheckoutSessionCreateTaxIDCollectionParams{Enabled: new(true)}
	params.CustomerUpdate = &stripe.CheckoutSessionCreateCustomerUpdateParams{
		Address: stripe.String("auto"),
		Name:    stripe.String("auto"),
	}
	if mode == stripe.CheckoutSessionModePayment {
		// A subscription always has invoices. A single payment has one only on
		// request, and the company needs it for the VAT.
		params.InvoiceCreation = &stripe.CheckoutSessionCreateInvoiceCreationParams{Enabled: new(true)}
	}
}

// taxSchedule adds VAT to every phase of a schedule.
func (c *StripeClient) taxSchedule(params *stripe.SubscriptionScheduleUpdateParams) {
	if !c.tax {
		return
	}
	if params.DefaultSettings == nil {
		params.DefaultSettings = &stripe.SubscriptionScheduleUpdateDefaultSettingsParams{}
	}
	params.DefaultSettings.AutomaticTax = &stripe.SubscriptionAutomaticTaxParams{Enabled: new(true)}
	for _, phase := range params.Phases {
		phase.AutomaticTax = &stripe.SubscriptionScheduleUpdatePhaseAutomaticTaxParams{Enabled: new(true)}
	}
}

// taxSubscription makes Stripe add VAT to the invoices of a subscription that has
// none: one that started before WithTax, or one that was renewed without a usable
// address, for which Stripe ends the calculation. It creates no invoice. A change
// of the plan calls it first, because Stripe takes no setting for VAT together
// with a change that waits for its payment.
func (c *StripeClient) taxSubscription(ctx context.Context, sub StripeSubscription) error {
	if !c.tax || sub.Taxed {
		return nil
	}
	_, err := c.sc.V1Subscriptions.Update(ctx, sub.ID, &stripe.SubscriptionUpdateParams{
		AutomaticTax: &stripe.SubscriptionUpdateAutomaticTaxParams{Enabled: new(true)},
	})
	if err != nil {
		return fmt.Errorf("add VAT to the subscription: %w", taxError(err))
	}
	return nil
}

// previewInvoice returns an invoice as Stripe would create it, with VAT when
// taxed is true. Nothing changes in Stripe.
func (c *StripeClient) previewInvoice(ctx context.Context, params *stripe.InvoiceCreatePreviewParams, taxed bool) (*stripe.Invoice, error) {
	if c.tax {
		params.AutomaticTax = &stripe.InvoiceCreatePreviewAutomaticTaxParams{Enabled: new(taxed)}
	}
	inv, err := c.sc.V1Invoices.CreatePreview(ctx, params)
	if err != nil {
		return nil, taxError(err)
	}
	if c.tax && taxed && inv.AutomaticTax != nil {
		switch inv.AutomaticTax.Status {
		case stripe.InvoiceAutomaticTaxStatusRequiresLocationInputs:
			return nil, ErrAddressNeeded
		case stripe.InvoiceAutomaticTaxStatusFailed:
			return nil, errors.New("the VAT could not be calculated by Stripe")
		}
	}
	return inv, nil
}

// taxOf returns the VAT in the total of an invoice.
func taxOf(inv *stripe.Invoice) int64 {
	var tax int64
	for _, t := range inv.TotalTaxes {
		tax += t.Amount
	}
	return tax
}

// monthlyTax returns the VAT per month for a price and a number of seats: that of
// the first invoice of a new subscription. It is ErrAddressNeeded for a customer
// without a usable address.
func (c *StripeClient) monthlyTax(ctx context.Context, customerID, priceID string, seats int) (int64, error) {
	inv, err := c.previewInvoice(ctx, &stripe.InvoiceCreatePreviewParams{
		Customer: stripe.String(customerID),
		SubscriptionDetails: &stripe.InvoiceCreatePreviewSubscriptionDetailsParams{
			Items: []*stripe.InvoiceCreatePreviewSubscriptionDetailsItemParams{{
				Price: stripe.String(priceID), Quantity: new(int64(seats)),
			}},
		},
	}, true)
	if noCustomerInStripe(err) {
		return 0, ErrNoStripeCustomer
	}
	if err != nil {
		return 0, fmt.Errorf("preview the VAT per month: %w", err)
	}
	return taxOf(inv), nil
}

// ChangeTax is the VAT for a change of the plan.
type ChangeTax struct {
	// Known is false before the first payment of a workspace without an address.
	// The payment form then shows the VAT, and the amounts of the change are
	// without it.
	Known bool `json:"known"`
	// Due is the VAT in ChangePreview.DueNow and ChangePreview.CreditUsed.
	Due int64 `json:"due"`
	// Monthly is the VAT per month after the change, beside ChangePreview.Amount.
	Monthly int64 `json:"monthly"`
}

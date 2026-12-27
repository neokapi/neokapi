package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/stripe/stripe-go/v87"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
)

// BillingDetails are the details of the company on its invoices.
type BillingDetails struct {
	Name    string         `json:"name"`
	Address BillingAddress `json:"address"`
	// TaxNumber is the company's number for VAT, or "".
	TaxNumber string `json:"tax_number"`
	// AddressNeeded is true when the VAT cannot be calculated for the address.
	AddressNeeded bool `json:"address_needed"`
}

// BillingAddress is the address of the company. Country is an ISO 3166 code of
// two letters.
type BillingAddress struct {
	Line1      string `json:"line1"`
	Line2      string `json:"line2"`
	PostalCode string `json:"postal_code"`
	City       string `json:"city"`
	State      string `json:"state"`
	Country    string `json:"country"`
}

// Reasons the details of a company cannot be saved.
var (
	errDetailsIncomplete = refusal.New("the company name, the address and the country are required")
	errAddressUnknown    = refusal.New("the address is not complete or not correct. Check the country, the postal code and the state")
	errNoTaxNumberType   = refusal.New("a tax number cannot be saved for this country. Leave the field empty")
)

// detailsOf returns the details of a customer that was read with its tax and its
// tax numbers.
func detailsOf(cust *stripe.Customer) *BillingDetails {
	d := &BillingDetails{Name: cust.Name, AddressNeeded: true}
	if a := cust.Address; a != nil {
		d.Address = BillingAddress{Line1: a.Line1, Line2: a.Line2, PostalCode: a.PostalCode, City: a.City, State: a.State, Country: a.Country}
	}
	if cust.Tax != nil {
		d.AddressNeeded = cust.Tax.AutomaticTax == stripe.CustomerTaxAutomaticTaxUnrecognizedLocation
	}
	if number := taxNumberOf(cust); number != nil {
		d.TaxNumber = number.Value
	}
	return d
}

func taxNumberOf(cust *stripe.Customer) *stripe.TaxID {
	if cust.TaxIDs == nil || len(cust.TaxIDs.Data) == 0 {
		return nil
	}
	return cust.TaxIDs.Data[0]
}

// customerWithDetails reads a customer with its card and its details, or returns
// ErrNoStripeCustomer.
func (c *StripeClient) customerWithDetails(ctx context.Context, customerID string) (*stripe.Customer, error) {
	params := &stripe.CustomerRetrieveParams{}
	params.AddExpand("invoice_settings.default_payment_method")
	params.AddExpand("tax")
	params.AddExpand("tax_ids")
	cust, err := c.sc.V1Customers.Retrieve(ctx, customerID, params)
	if missingInStripe(err) || err == nil && cust.Deleted {
		return nil, ErrNoStripeCustomer
	}
	if err != nil {
		return nil, fmt.Errorf("read stripe customer: %w", err)
	}
	return cust, nil
}

// SaveDetails replaces the details of a customer. Nothing is saved when Stripe
// rejects the address or the tax number. After it, Stripe adds VAT to the
// invoices of the customer's subscription, also when it had stopped because the
// address was missing. subscriptionID is "" for a workspace without a paid plan.
//
// The caller has the billing lock of the workspace (BillingStore.LockBilling).
func (c *StripeClient) SaveDetails(ctx context.Context, customerID, subscriptionID string, d BillingDetails) error {
	if d.Name == "" || d.Address.Line1 == "" || d.Address.Country == "" {
		return errDetailsIncomplete
	}
	cust, err := c.customerWithDetails(ctx, customerID)
	if err != nil {
		return err
	}
	added, outdated, err := c.addTaxNumber(ctx, cust, d.Address.Country, d.TaxNumber)
	if err != nil {
		return err
	}
	_, err = c.sc.V1Customers.Update(ctx, customerID, &stripe.CustomerUpdateParams{
		Name: stripe.String(d.Name),
		Address: &stripe.AddressParams{
			Line1: stripe.String(d.Address.Line1), Line2: stripe.String(d.Address.Line2),
			PostalCode: stripe.String(d.Address.PostalCode), City: stripe.String(d.Address.City),
			State: stripe.String(d.Address.State), Country: stripe.String(d.Address.Country),
		},
		Tax: &stripe.CustomerUpdateTaxParams{ValidateLocation: stripe.String("immediately")},
	})
	if err != nil {
		if errors.Is(taxError(err), ErrAddressNeeded) {
			err = errAddressUnknown
		}
		return errors.Join(fmt.Errorf("save the billing details: %w", err), c.deleteTaxNumbers(ctx, customerID, added))
	}
	if err := c.deleteTaxNumbers(ctx, customerID, outdated); err != nil {
		return err
	}
	return c.taxCurrent(ctx, subscriptionID)
}

// addTaxNumber adds the tax number of a customer. It returns the ids of the one it
// added and of those that the new details replace.
func (c *StripeClient) addTaxNumber(ctx context.Context, cust *stripe.Customer, country, number string) (added, outdated []string, err error) {
	kind, known := taxNumberTypes[country]
	if !strings.Contains(kind.example, " ") {
		number = strings.ReplaceAll(number, " ", "")
	}
	if number != "" && !known {
		return nil, nil, errNoTaxNumberType
	}
	kept := false
	if cust.TaxIDs != nil {
		for _, old := range cust.TaxIDs.Data {
			// The country of a number from the payment form can have more types
			// than the one in taxNumberTypes.
			if !kept && number != "" && old.Value == number && (string(old.Type) == kind.kind || cust.Address != nil && cust.Address.Country == country) {
				kept = true
				continue
			}
			outdated = append(outdated, old.ID)
		}
	}
	if number == "" || kept {
		return nil, outdated, nil
	}
	id, err := c.sc.V1TaxIDs.Create(ctx, &stripe.TaxIDCreateParams{
		Customer: stripe.String(cust.ID), Type: stripe.String(kind.kind), Value: stripe.String(number),
	})
	if serr, ok := errors.AsType[*stripe.Error](err); ok && serr.Code == stripe.ErrorCodeTaxIDInvalid {
		return nil, nil, refusal.Newf("the tax number is not correct. A number in this country is like %s", kind.example)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("save the tax number: %w", err)
	}
	return []string{id.ID}, outdated, nil
}

func (c *StripeClient) deleteTaxNumbers(ctx context.Context, customerID string, ids []string) error {
	for _, id := range ids {
		if _, err := c.sc.V1TaxIDs.Delete(ctx, id, &stripe.TaxIDDeleteParams{Customer: stripe.String(customerID)}); err != nil {
			return fmt.Errorf("delete the tax number: %w", err)
		}
	}
	return nil
}

// taxCurrent makes Stripe add VAT to the invoices of the subscription and of a
// change that is planned for it.
func (c *StripeClient) taxCurrent(ctx context.Context, subscriptionID string) error {
	if !c.tax || subscriptionID == "" {
		return nil
	}
	sub, err := c.Subscription(ctx, subscriptionID)
	if errors.Is(err, ErrNoStripeSubscription) || err == nil && !sub.Open() {
		return nil
	}
	if err != nil {
		return err
	}
	if sub.Taxed {
		return nil
	}
	if err := c.taxSubscription(ctx, sub); err != nil {
		return err
	}
	if sub.ScheduleID == "" {
		return nil
	}
	params := &stripe.SubscriptionScheduleUpdateParams{}
	c.taxSchedule(params)
	if _, err := c.sc.V1SubscriptionSchedules.Update(ctx, sub.ScheduleID, params); err != nil {
		return fmt.Errorf("add VAT to the planned change: %w", err)
	}
	return nil
}

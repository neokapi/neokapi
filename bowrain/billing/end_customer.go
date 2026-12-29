package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/stripe/stripe-go/v87"
)

// EndCustomer ends what a customer pays for in Stripe, at once: an open payment
// page can no longer be paid, the subscriptions end, and the cards are removed.
// The customer and the invoices stay, for the bookkeeping. A customer that Stripe
// does not have has nothing to end.
//
// It can run again: it ends what a payment started in the meantime.
func (c *StripeClient) EndCustomer(ctx context.Context, customerID string) error {
	// The payment pages go first, so that none of them starts a subscription
	// after the list was read.
	err := c.expireCheckouts(ctx, customerID, func(*stripe.CheckoutSession) bool { return true })
	if errors.Is(err, ErrNoStripeCustomer) {
		return nil
	}
	if err != nil {
		return err
	}
	subs, err := c.UnfinishedSubscriptions(ctx, customerID)
	if errors.Is(err, ErrNoStripeCustomer) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, sub := range subs {
		// A change that is planned for the end of the period goes first, as in
		// CancelPlan.
		if sub.ScheduleID != "" {
			if err := c.release(ctx, sub.ScheduleID); err != nil {
				return err
			}
		}
		if _, err := c.sc.V1Subscriptions.Cancel(ctx, sub.ID, nil); err != nil && !missingInStripe(err) {
			return fmt.Errorf("end the subscription %s: %w", sub.ID, err)
		}
	}
	return c.detachCards(ctx, customerID)
}

// detachCards removes the payment methods of a customer.
func (c *StripeClient) detachCards(ctx context.Context, customerID string) error {
	params := &stripe.PaymentMethodListParams{Customer: stripe.String(customerID)}
	params.Limit = stripe.Int64(100)
	var cards []string
	for card, err := range c.sc.V1PaymentMethods.List(ctx, params).All(ctx) {
		if err != nil {
			return fmt.Errorf("list the payment methods: %w", err)
		}
		cards = append(cards, card.ID)
	}
	for _, id := range cards {
		if _, err := c.sc.V1PaymentMethods.Detach(ctx, id, nil); err != nil {
			return fmt.Errorf("remove a payment method: %w", err)
		}
	}
	return nil
}

// hasCustomer reports whether the account has a customer that was not deleted.
func (c *StripeClient) hasCustomer(ctx context.Context, customerID string) (bool, error) {
	customer, err := c.sc.V1Customers.Retrieve(ctx, customerID, nil)
	if missingInStripe(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the customer: %w", err)
	}
	return !customer.Deleted, nil
}

// ReplaceEmail gives a customer in Stripe another email address when it has the
// former one. Invoices go to that address.
func (c *StripeClient) ReplaceEmail(ctx context.Context, customerID, former, email string) error {
	customer, err := c.sc.V1Customers.Retrieve(ctx, customerID, nil)
	if missingInStripe(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the customer: %w", err)
	}
	if customer.Deleted || !strings.EqualFold(customer.Email, former) {
		return nil
	}
	if _, err := c.sc.V1Customers.Update(ctx, customerID, &stripe.CustomerUpdateParams{Email: stripe.String(email)}); err != nil {
		return fmt.Errorf("change the email address of the customer: %w", err)
	}
	return nil
}

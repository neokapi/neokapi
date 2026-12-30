package billing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// ErrNoStripeSubscription is returned for a subscription that Stripe does not
// have.
var ErrNoStripeSubscription = errors.New("no such subscription in Stripe")

// ErrNoStripeCustomer is returned for a customer that Stripe does not have, such
// as one that was created with the key of another Stripe account.
var ErrNoStripeCustomer = errors.New("no such customer in Stripe")

// StripeSubscription is what Stripe has for one subscription.
type StripeSubscription struct {
	ID          string
	CustomerID  string
	WorkspaceID string // from the metadata; empty when Bowrain did not create it
	Status      stripe.SubscriptionStatus
	Plan        Plan // from the price
	PriceID     string
	ItemID      string
	Seats       int
	PeriodStart time.Time
	PeriodEnd   time.Time
	CancelAt    *time.Time
	// TrialEnd is the end of the trial, and nil when there is none any more.
	TrialEnd *time.Time
	Created  time.Time
	// ScheduleID is the subscription schedule with a change for the end of the
	// period, if there is one.
	ScheduleID string
	// PlannedSeats is the number of seats of that change, and 0 without one.
	PlannedSeats int
	// LatestInvoiceID is the invoice of the last payment or change.
	LatestInvoiceID string
}

// Finished reports whether the subscription has ended for good. Stripe never
// starts it again: a later purchase is a new subscription.
func (s StripeSubscription) Finished() bool {
	return s.Status == stripe.SubscriptionStatusCanceled ||
		s.Status == stripe.SubscriptionStatusIncompleteExpired
}

// Pending reports whether the first payment is not complete. Such a
// subscription gives no plan, and Stripe ends it after 23 hours without a
// payment.
func (s StripeSubscription) Pending() bool {
	return s.Status == stripe.SubscriptionStatusIncomplete
}

// Open reports whether the subscription has started and has not ended. A
// workspace has at most one, and a purchase changes it.
func (s StripeSubscription) Open() bool {
	return s.ID != "" && !s.Finished() && !s.Pending()
}

// GivesPlan reports whether the workspace has the plan of the subscription.
//
// While Stripe tries a failed payment again (past_due), the plan stays. After
// the last try (unpaid), and while no invoices are created (paused), the
// workspace has no plan and is read-only (WriteGate). The subscription stays the
// workspace's own, and the plan returns when it is paid or resumed.
func (s StripeSubscription) GivesPlan() bool {
	switch s.Status {
	case stripe.SubscriptionStatusActive, stripe.SubscriptionStatusTrialing, stripe.SubscriptionStatusPastDue:
		return true
	default:
		return false
	}
}

// IsRecordedIn reports whether a billing record has the state of the
// subscription.
func (s StripeSubscription) IsRecordedIn(sub *Subscription) bool {
	want := recordOf(sub.WorkspaceID, s)
	return want.StripeSubscriptionID == sub.StripeSubscriptionID && want.Plan == sub.Plan &&
		want.Status == sub.Status && want.SeatCount == sub.SeatCount && want.PlannedSeats == sub.PlannedSeats &&
		want.CurrentPeriodEnd.Equal(sub.CurrentPeriodEnd) &&
		sameTime(want.CancelAt, sub.CancelAt) && sameTime(want.TrialEndsAt, sub.TrialEndsAt)
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// stripeSubscription reads the fields Bowrain uses from Stripe's object. The
// object of a webhook event may be of another API version, so an absent part
// leaves its fields empty.
func stripeSubscription(sub *stripe.Subscription) StripeSubscription {
	s := StripeSubscription{
		ID:          sub.ID,
		WorkspaceID: sub.Metadata["workspace_id"],
		Status:      sub.Status,
		Plan:        PlanNone,
		Seats:       1,
	}
	if sub.Created > 0 {
		s.Created = time.Unix(sub.Created, 0).UTC()
	}
	if sub.Status == stripe.SubscriptionStatusTrialing && sub.TrialEnd > 0 {
		s.TrialEnd = new(time.Unix(sub.TrialEnd, 0).UTC())
	}
	if sub.Customer != nil {
		s.CustomerID = sub.Customer.ID
	}
	if sub.LatestInvoice != nil {
		s.LatestInvoiceID = sub.LatestInvoice.ID
	}
	if sub.Schedule != nil {
		s.ScheduleID = sub.Schedule.ID
		if phase := nextPhase(sub.Schedule); phase != nil {
			s.PlannedSeats = max(int(phase.Items[0].Quantity), 1)
		}
	}
	if sub.Items != nil && len(sub.Items.Data) > 0 {
		item := sub.Items.Data[0]
		s.Plan = planFromSubscription(sub)
		s.ItemID = item.ID
		s.Seats = max(int(item.Quantity), 1)
		if item.Price != nil {
			s.PriceID = item.Price.ID
		}
		if item.CurrentPeriodStart > 0 {
			s.PeriodStart = time.Unix(item.CurrentPeriodStart, 0).UTC()
		}
		if item.CurrentPeriodEnd > 0 {
			s.PeriodEnd = time.Unix(item.CurrentPeriodEnd, 0).UTC()
		}
	}
	switch {
	case sub.CancelAt > 0:
		t := time.Unix(sub.CancelAt, 0).UTC()
		s.CancelAt = &t
	case sub.CancelAtPeriodEnd && !s.PeriodEnd.IsZero():
		t := s.PeriodEnd
		s.CancelAt = &t
	}
	return s
}

// Subscription returns the subscription with this id as Stripe has it now.
func (c *StripeClient) Subscription(ctx context.Context, id string) (StripeSubscription, error) {
	params := &stripe.SubscriptionRetrieveParams{}
	params.AddExpand("schedule")
	sub, err := c.sc.V1Subscriptions.Retrieve(ctx, id, params)
	if missingInStripe(err) {
		return StripeSubscription{}, ErrNoStripeSubscription
	}
	if err != nil {
		return StripeSubscription{}, fmt.Errorf("read stripe subscription: %w", err)
	}
	return stripeSubscription(sub), nil
}

// UnfinishedSubscriptions returns the customer's subscriptions that have not
// ended, the newest first.
func (c *StripeClient) UnfinishedSubscriptions(ctx context.Context, customerID string) ([]StripeSubscription, error) {
	// Without a status Stripe returns every subscription that is not canceled.
	params := &stripe.SubscriptionListParams{Customer: stripe.String(customerID)}
	params.Limit = stripe.Int64(100)
	params.AddExpand("data.schedule")
	var subs []StripeSubscription
	for sub, err := range c.sc.V1Subscriptions.List(ctx, params).All(ctx) {
		if noCustomerInStripe(err) {
			return nil, ErrNoStripeCustomer
		}
		if err != nil {
			return nil, fmt.Errorf("list stripe subscriptions: %w", err)
		}
		if s := stripeSubscription(sub); !s.Finished() {
			subs = append(subs, s)
		}
	}
	return subs, nil
}

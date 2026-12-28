package billing

import (
	"context"
	"fmt"
	"time"

	"github.com/stripe/stripe-go/v87"
)

// SeatPayment is an invoice for seats that were added in the middle of a paid
// period, with the AI credits it adds.
type SeatPayment struct {
	InvoiceID   string
	WorkspaceID string
	// Credits is 0 for an invoice that is not paid, and for one that adds no
	// seat, such as the first payment and a renewal: the monthly allowance has
	// the credits of those.
	Credits int64
}

// SeatPayment reads an invoice from Stripe.
func (c *StripeClient) SeatPayment(ctx context.Context, invoiceID string) (SeatPayment, error) {
	params := &stripe.InvoiceRetrieveParams{}
	params.AddExpand("parent.subscription_details.subscription")
	inv, err := c.sc.V1Invoices.Retrieve(ctx, invoiceID, params)
	if err != nil {
		return SeatPayment{}, fmt.Errorf("read the invoice of the seats: %w", err)
	}
	return seatPaymentOf(inv), nil
}

func seatPaymentOf(inv *stripe.Invoice) SeatPayment {
	p := SeatPayment{InvoiceID: inv.ID, WorkspaceID: inv.Metadata["workspace_id"]}
	var paid StripeSubscription
	if inv.Parent != nil && inv.Parent.SubscriptionDetails != nil {
		details := inv.Parent.SubscriptionDetails
		if p.WorkspaceID == "" {
			p.WorkspaceID = details.Metadata["workspace_id"]
		}
		if details.Subscription != nil {
			paid = stripeSubscription(details.Subscription)
		}
	}
	if inv.Status == stripe.InvoiceStatusPaid {
		p.Credits = seatCredits(inv, paid.PeriodStart, paid.PeriodEnd)
	}
	return p
}

// seatCredits returns the credits for the seats that an invoice adds: the monthly
// credits of each seat, in proportion to the part of the paid period that is left.
// The seats added for 15 of 30 days give half of their monthly credits.
//
// The invoice of such a change has a line that takes back the unused time of the
// seats from before, and a line for the same time with the new seats. from and to
// are the paid period of the subscription. When the lines are for another period,
// which is the case after a renewal, its length is one month.
//
// A line without an amount is for time that costs nothing, such as a trial, and gives
// no credits. The total does not matter: a discount can make it 0, and the lines keep
// their amounts.
func seatCredits(inv *stripe.Invoice, from, to time.Time) int64 {
	if inv.Lines == nil {
		return 0
	}
	var credits int64
	for _, line := range inv.Lines.Data {
		if line.Amount == 0 || line.Period == nil || line.Parent == nil || line.Parent.SubscriptionItemDetails == nil || !line.Parent.SubscriptionItemDetails.Proration {
			continue
		}
		start, end := time.Unix(line.Period.Start, 0).UTC(), time.Unix(line.Period.End, 0).UTC()
		first := from
		if !end.Equal(to) {
			first = end.AddDate(0, -1, 0)
		}
		period := end.Unix() - first.Unix()
		left := min(end.Unix()-start.Unix(), period)
		if period <= 0 || left <= 0 {
			continue
		}
		part := TeamCreditsPerEditor * line.Quantity * left / period
		if line.Amount < 0 {
			part = -part
		}
		credits += part
	}
	return max(credits, 0)
}

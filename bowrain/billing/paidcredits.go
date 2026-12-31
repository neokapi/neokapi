package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/stripe/stripe-go/v87"

	"github.com/neokapi/neokapi/core/id"
)

// PaidCredits is the AI credits that one paid invoice of a subscription gives, and
// the period it pays for. The credits last until the next payment.
type PaidCredits struct {
	InvoiceID      string
	WorkspaceID    string
	SubscriptionID string
	Plan           Plan
	// First is true for the first payment of the subscription, and AfterTrial when it
	// follows a trial with a card.
	First, AfterTrial bool
	// PaidAt is the time of the payment.
	PaidAt time.Time
	// From and Until are the period.
	From, Until time.Time
	// Period is the credits of the whole period, for each seat that the invoice pays:
	// the first payment and each renewal. Seats is the credits of the seats that were
	// added in the middle of a period, for the days that are left. Both are 0 for an
	// invoice that is not paid.
	Period, Seats int64
}

// PaidCredits reads an invoice from Stripe.
func (c *StripeClient) PaidCredits(ctx context.Context, invoiceID string) (PaidCredits, error) {
	params := &stripe.InvoiceRetrieveParams{}
	params.AddExpand("parent.subscription_details.subscription")
	inv, err := c.sc.V1Invoices.Retrieve(ctx, invoiceID, params)
	if err != nil {
		return PaidCredits{}, fmt.Errorf("read an invoice: %w", err)
	}
	if inv.Lines != nil && inv.Lines.HasMore {
		if inv.Lines, err = c.allLines(ctx, invoiceID); err != nil {
			return PaidCredits{}, err
		}
	}
	return paidCreditsOf(inv)
}

// allLines reads the lines of an invoice. Stripe returns only the first ones with the
// invoice.
func (c *StripeClient) allLines(ctx context.Context, invoiceID string) (*stripe.InvoiceLineItemList, error) {
	params := &stripe.InvoiceListLinesParams{Invoice: &invoiceID}
	params.Limit = new(int64(100))
	lines := &stripe.InvoiceLineItemList{}
	for line, err := range c.sc.V1Invoices.ListLines(ctx, params).All(ctx) {
		if err != nil {
			return nil, fmt.Errorf("read the lines of an invoice: %w", err)
		}
		lines.Data = append(lines.Data, line)
	}
	return lines, nil
}

// paidCreditsOf returns the credits of an invoice with all of its lines. It is an error
// when some are missing, because the credits would be too few.
func paidCreditsOf(inv *stripe.Invoice) (PaidCredits, error) {
	if inv.Lines != nil && inv.Lines.HasMore {
		return PaidCredits{}, fmt.Errorf("invoice %s has more lines than the ones that were read", inv.ID)
	}
	p := PaidCredits{InvoiceID: inv.ID, WorkspaceID: inv.Metadata["workspace_id"]}
	var sub StripeSubscription
	var trialEnd int64
	if inv.Parent != nil && inv.Parent.SubscriptionDetails != nil {
		details := inv.Parent.SubscriptionDetails
		if p.WorkspaceID == "" {
			p.WorkspaceID = details.Metadata["workspace_id"]
		}
		if details.Subscription != nil {
			sub = stripeSubscription(details.Subscription)
			trialEnd = details.Subscription.TrialEnd
		}
	}
	p.SubscriptionID, p.Plan = sub.ID, sub.Plan
	if inv.Status == stripe.InvoiceStatusPaid {
		lines := creditsOfLines(inv.Lines, sub)
		p.From, p.Until, p.Period, p.Seats = lines.From, lines.Until, lines.Period, lines.Seats
		p.AfterTrial = p.Period > 0 && trialEnd > 0 && startsAfter(p.From, time.Unix(trialEnd, 0))
		p.First = p.AfterTrial || (p.Period > 0 && inv.BillingReason == stripe.InvoiceBillingReasonSubscriptionCreate)
		if inv.StatusTransitions != nil && inv.StatusTransitions.PaidAt > 0 {
			p.PaidAt = time.Unix(inv.StatusTransitions.PaidAt, 0).UTC()
		}
	}
	return p, nil
}

// startsAfter reports whether a period is the first one after a trial. It starts at the end
// of the trial, and a second later when somebody ended the trial early in Stripe.
func startsAfter(period, trialEnd time.Time) bool {
	gap := period.Sub(trialEnd)
	return gap >= 0 && gap < time.Minute
}

// longestMonth is more than a month has with a change of the clocks.
const longestMonth = 32 * 24 * time.Hour

// creditsOfLines returns the credits that the lines of an invoice give when it is paid,
// and their period.
//
// A line for a whole period gives the credits of a month for each seat. A change of
// the seats in the middle of a period has two lines for the days that are left: one
// takes back the seats from before, and one has the new number. Each counts in
// proportion to those days, so a seat added for 15 of 30 days gives half of its
// credits.
//
// A line without an amount is for time that costs nothing, such as a trial, and gives
// no credits. The total of the invoice does not matter: a discount can make it 0, and
// the lines keep their amounts.
//
// All credits of an invoice are for its latest period. sub is the subscription as
// Stripe has it now, which can be in a later period already.
func creditsOfLines(lines *stripe.InvoiceLineItemList, sub StripeSubscription) PaidCredits {
	var p PaidCredits
	if lines == nil || CreditsForPlan(sub.Plan) < 0 { // or the plan has no limit on credits
		return p
	}
	for _, line := range lines.Data {
		if line.Amount == 0 || line.Period == nil || line.Parent == nil || line.Parent.SubscriptionItemDetails == nil {
			continue
		}
		start, end := time.Unix(line.Period.Start, 0).UTC(), time.Unix(line.Period.End, 0).UTC()
		if !end.After(start) {
			continue
		}
		from := start
		if line.Parent.SubscriptionItemDetails.Proration {
			from = periodStartOf(end, sub)
			period := end.Unix() - from.Unix()
			left := min(end.Unix()-start.Unix(), period)
			part := TeamCreditsPerEditor * line.Quantity * left / period
			if line.Amount < 0 {
				part = -part
			}
			p.Seats += part
		} else if line.Amount > 0 {
			if end.Sub(start) > longestMonth {
				// Bowrain sells no such price. The credits of a year would need a row for
				// each of its months.
				slog.Error("an invoice pays for more than one month, and it gives the credits of one",
					"subscription", sub.ID, "from", start, "until", end)
			}
			p.Period += TeamCreditsPerEditor * line.Quantity
		}
		if end.After(p.Until) || (end.Equal(p.Until) && from.Before(p.From)) {
			p.From, p.Until = from, end
		}
	}
	p.Seats = max(p.Seats, 0)
	return p
}

// periodStartOf returns the start of the paid period with this end.
//
// It can be a period before the present one of the subscription. Stripe renews on the
// same day of each month, and on the last day of a month that is too short. One of two
// renewals in a row always has the day itself: 28 February and 31 March are of the 31st.
func periodStartOf(end time.Time, sub StripeSubscription) time.Time {
	if end.Equal(sub.PeriodEnd) && sub.PeriodStart.Before(end) {
		return sub.PeriodStart
	}
	day := max(end.Day(), sub.PeriodStart.Day(), sub.PeriodEnd.Day())
	lastOfMonth := end.AddDate(0, 0, -end.Day())
	return lastOfMonth.AddDate(0, 0, min(day, lastOfMonth.Day())-lastOfMonth.Day())
}

// paysByInvoice reports whether the credits of a workspace come with its payments
// (GrantPaidCredits). Otherwise a plan with credits was given by hand or by the
// server's settings, and its credits come with each calendar month. A trial, and a
// workspace without a plan, have neither.
//
// currentPlanCredits has the same rule in SQL.
func (s *Subscription) paysByInvoice() bool {
	return s != nil && PerSeatPlans[s.Plan] && s.StripeSubscriptionID != ""
}

// CreditDates are the dates of the credits that a workspace gets with its plan.
type CreditDates struct {
	// From is the start of the period that the present credits are for. The usage of a
	// workspace is counted from it.
	From time.Time
	// Next is when the next credits come. It is nil in a trial and without a plan, after
	// a cancellation, and while a payment is due, when it is not known.
	Next *time.Time
	// Until is when the present credits end after a cancellation.
	Until *time.Time
}

// CreditDatesOf returns the dates for a billing record and the credits of its plan
// (GetCurrentAllocation). Either can be nil. Without a record, the credits of a calendar
// month are followed by those of the next.
func CreditDatesOf(sub *Subscription, alloc *CreditAllocation, now time.Time) CreditDates {
	dates := CreditDates{From: MonthStart(now)}
	if alloc != nil {
		dates.From = alloc.PeriodStart
	}
	switch {
	case !sub.paysByInvoice():
		monthly := sub == nil && alloc != nil
		if sub != nil {
			monthly = CreditsForPlan(sub.Plan) != 0 && sub.Status != "trialing"
		}
		if monthly {
			next := MonthEnd(now)
			dates.Next = &next
		}
	case sub.CancelAt != nil:
		if alloc != nil {
			dates.Until = sub.CancelAt
		}
	case sub.Status == string(stripe.SubscriptionStatusPastDue):
	case alloc != nil:
		// The next payment is at the end of the period. Stripe takes it about an hour
		// later, and the credits last until then.
		dates.Next = &alloc.PeriodEnd
	case !sub.CurrentPeriodEnd.IsZero() && sub.Status == string(stripe.SubscriptionStatusTrialing):
		dates.Next = &sub.CurrentPeriodEnd
	}
	return dates
}

// ReadCreditDates returns the dates for a workspace. plan is its plan when it has no
// billing record.
func ReadCreditDates(ctx context.Context, store BillingStore, workspaceID string, plan Plan, now time.Time) (CreditDates, error) {
	sub, err := store.GetSubscription(ctx, workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		sub, err = &Subscription{WorkspaceID: workspaceID, Plan: plan, Status: "active"}, nil
	}
	if err != nil {
		return CreditDatesOf(nil, nil, now), err
	}
	alloc, err := store.GetCurrentAllocation(ctx, workspaceID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return CreditDatesOf(nil, nil, now), err
	}
	if err != nil {
		alloc = nil
	}
	return CreditDatesOf(sub, alloc, now), nil
}

// The ledger operations of the credits of an invoice. The invoice is the reference.
const (
	opPayment = "payment"
	opSeats   = "seats"
)

// GrantPaidCredits implements BillingStore. The credits, their ledger entries, their
// billing events and the purchase are one transaction.
//
// Each paid period of a subscription has one allocation, which its first invoice
// creates. So the invoices of a period can come in every order, and one of an earlier
// period changes nothing in the present one. The lock on the allocation puts two
// deliveries at the same time one after the other.
//
// A workspace has one allocation for a start and a source. So it is an error when
// two subscriptions of a workspace start in the same second.
func (s *PgBillingStore) GrantPaidCredits(ctx context.Context, paid PaidCredits) (bool, error) {
	if paid.InvoiceID == "" || paid.SubscriptionID == "" {
		return false, errors.New("grant the credits of a payment: an invoice and a subscription are required")
	}
	if !paid.Until.After(paid.From) {
		return false, fmt.Errorf("grant the credits of the invoice %s: it has no period", paid.InvoiceID)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback is a no-op after commit

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO credit_allocations
			(id, workspace_id, credits_total, credits_used, week_start, week_end, source, stripe_subscription_id)
		 VALUES ($1, $2, 0, 0, $3, $4, $5, $6)
		 ON CONFLICT DO NOTHING`,
		id.New(), paid.WorkspaceID, paid.From, paid.Until, SourcePayment, paid.SubscriptionID); err != nil {
		return false, fmt.Errorf("create the allocation of a paid period: %w", err)
	}
	var allocID string
	var total, used int64
	if err := tx.QueryRowContext(ctx,
		`SELECT id, credits_total, credits_used FROM credit_allocations
		 WHERE workspace_id = $1 AND source = $2 AND stripe_subscription_id = $3 AND week_end = $4 FOR UPDATE`,
		paid.WorkspaceID, SourcePayment, paid.SubscriptionID, paid.Until).Scan(&allocID, &total, &used); err != nil {
		return false, fmt.Errorf("read the allocation of a paid period: %w", err)
	}

	granted := false
	add := func(credits int64, op, event, what string) error {
		total, granted = total+credits, true
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO credit_ledger (workspace_id, allocation_id, amount, balance_after, operation, reference_id)
			 VALUES ($1, $2, $3, $4, $5, $6)`,
			paid.WorkspaceID, allocID, credits, total-used, op, paid.InvoiceID); err != nil {
			return fmt.Errorf("record the ledger entry of a payment: %w", err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO billing_events (workspace_id, event_type, detail) VALUES ($1, $2, $3)`,
			paid.WorkspaceID, event, fmt.Sprintf("%s, +%d credits", what, credits)); err != nil {
			return fmt.Errorf("record the event of a payment: %w", err)
		}
		return nil
	}

	bought := func(kind PurchaseKind) error {
		return recordPurchase(ctx, tx, Purchase{
			WorkspaceID: paid.WorkspaceID, ID: paid.InvoiceID, Kind: kind,
			SubscriptionID: paid.SubscriptionID, BoughtAt: paid.PaidAt,
		})
	}
	if paid.Period > 0 {
		// The credits of a period come once, whatever invoice has them.
		var already bool
		if err := tx.QueryRowContext(ctx, periodGrantedQuery, allocID).Scan(&already); err != nil {
			return false, fmt.Errorf("check existing grant: %w", err)
		}
		if !already {
			if err := add(paid.Period, opPayment, "credits_paid", "Paid until "+paid.Until.UTC().Format(time.DateOnly)); err != nil {
				return false, err
			}
			// An invoice for added seats may have come first, without the exact start.
			if _, err := tx.ExecContext(ctx,
				`UPDATE credit_allocations SET week_start = $1 WHERE id = $2`, paid.From, allocID); err != nil {
				return false, fmt.Errorf("set the start of a paid period: %w", err)
			}
			if paid.First {
				if err := bought(PurchasePlan); err != nil {
					return false, err
				}
			}
		}
	}
	if paid.Seats > 0 {
		var already bool
		if err := tx.QueryRowContext(ctx, seatsGrantedQuery, paid.WorkspaceID, paid.InvoiceID).Scan(&already); err != nil {
			return false, fmt.Errorf("check existing grant: %w", err)
		}
		if !already {
			if err := add(paid.Seats, opSeats, "seats_added", "Seats added"); err != nil {
				return false, err
			}
			if err := bought(PurchaseSeats); err != nil {
				return false, err
			}
		}
	}
	if !granted {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE credit_allocations SET credits_total = $1 WHERE id = $2`, total, allocID); err != nil {
		return false, fmt.Errorf("add the credits of a payment: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit the credits of a payment: %w", err)
	}
	return true, nil
}

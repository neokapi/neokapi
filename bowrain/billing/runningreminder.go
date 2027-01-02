package billing

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// runningReminderMonths is how many months are between two emails that a subscription
// runs, and between the first payment and the first email. The law in Norway requires one
// at least every six months, with how to cancel (digitalytelsesloven § 33). Without it, a
// consumer can cancel with no notice. The sixth month is for a payment that failed, and
// for a mail server that is away.
const runningReminderMonths = 5

// RunningSubscription is a paid subscription whose owner gets the email that it runs.
type RunningSubscription struct {
	WorkspaceID    string
	CustomerID     string
	SubscriptionID string
	Plan           Plan
	Sandbox        bool
	// Due is the day of the email, as billing_notices has it.
	Due string
}

// RunningStore is the part of the store that finds the subscriptions for the email that
// they run.
type RunningStore interface {
	// RunningSubscriptions returns the paid subscriptions whose email is due and was not
	// sent. After a long outage, only the last email that was due is left.
	RunningSubscriptions(ctx context.Context, now time.Time) ([]RunningSubscription, error)
}

// RunningSubscriptions implements RunningStore. The months are from the first payment of
// the subscription, which a change of the plan does not replace. A subscription that is
// canceled, in its trial or waits for a payment is not in the result.
func (s *PgBillingStore) RunningSubscriptions(ctx context.Context, now time.Time) ([]RunningSubscription, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT s.workspace_id, s.stripe_customer_id, s.stripe_subscription_id, s.plan, s.stripe_sandbox, d.due
		   FROM subscriptions s
		  CROSS JOIN LATERAL (
			SELECT to_char(MAX(at), 'YYYY-MM-DD') AS due
			  FROM (SELECT MIN(p.bought_at) AT TIME ZONE 'UTC' AS paid
			          FROM billing_purchases p
			         WHERE p.workspace_id = s.workspace_id AND p.kind = $2
			           AND p.stripe_subscription_id = s.stripe_subscription_id) first
			 CROSS JOIN generate_series(first.paid + make_interval(months => $3),
			                            $1::timestamptz AT TIME ZONE 'UTC', make_interval(months => $3)) at) d
		  WHERE s.status = 'active' AND s.cancel_at IS NULL AND s.stripe_subscription_id <> ''
		    AND d.due IS NOT NULL
		    AND NOT EXISTS (SELECT 1 FROM billing_notices n
		                     WHERE n.workspace_id = s.workspace_id AND n.notice = $4 AND n.occasion = d.due)
		  ORDER BY d.due, s.workspace_id`,
		now.UTC(), string(PurchasePlan), runningReminderMonths, string(NoticeRunning))
	if err != nil {
		return nil, fmt.Errorf("read the subscriptions that run: %w", err)
	}
	defer rows.Close()
	var out []RunningSubscription
	for rows.Next() {
		var r RunningSubscription
		if err := rows.Scan(&r.WorkspaceID, &r.CustomerID, &r.SubscriptionID, &r.Plan, &r.Sandbox, &r.Due); err != nil {
			return nil, fmt.Errorf("scan a subscription that runs: %w", err)
		}
		// A plan that is sold by hand has an agreement of its own.
		if r.Plan.Spec().SelfServe() {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

// NotifyRunning sends each email that a subscription runs, when it is due.
func (n *BillingNotifier) NotifyRunning(ctx context.Context, now time.Time) {
	if n == nil {
		return
	}
	store, ok := n.Store.(RunningStore)
	if !ok {
		return
	}
	due, err := store.RunningSubscriptions(ctx, now)
	if err != nil {
		slog.WarnContext(ctx, "cannot read the subscriptions that run", "error", err)
		return
	}
	for _, r := range due {
		n.once(ctx, r.WorkspaceID, NoticeRunning, r.Due, now, func() error { return n.Mailer.SendRunning(ctx, r) })
	}
}

package billing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/core/id"
)

// A server can have two accounts of Stripe: the one that sells, and a sandbox. Every
// workspace pays in the first one. An administrator of the platform can put a
// workspace into the sandbox in ctrl, to test payment on the server that customers
// use.
//
// A workspace in the sandbox pays with the test cards of Stripe, and no money moves.
// For it, payment is always open: it can subscribe, its trial ends at its date, and it
// is read-only without a plan. What it buys is real in Bowrain, credits included.
// That is why only an administrator has the setting.
//
// The two accounts never mix. Each has its own webhook address and signing secret,
// and a WebhookHandler ignores an event about a workspace of the other account.

// SetSandbox puts a workspace into the sandbox, or takes it out. The caller has the
// billing lock of the workspace.
//
// The record has the ids of one account, so a change removes them, with a plan that
// was paid for in it. A plan that an administrator gave stays, and so does a trial. A
// trial that enters the sandbox gets its days from now, as every trial does when
// payment opens.
func (s *PgBillingStore) SetSandbox(ctx context.Context, workspaceID string, sandbox bool, trial Trial, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback is a no-op after commit

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subscriptions AS s
			(id, workspace_id, stripe_customer_id, stripe_subscription_id, plan, status, seat_count,
			 current_period_start, current_period_end, stripe_sandbox, created_at, updated_at)
		 SELECT $2, w.id, '', '', w.plan, 'active', 1, $3, $3, $4, $5, $5 FROM workspaces w WHERE w.id = $1
		 ON CONFLICT (workspace_id) DO UPDATE SET
			stripe_sandbox = $4,
			stripe_customer_id = '',
			stripe_subscription_id = '',
			plan = CASE WHEN COALESCE(s.stripe_subscription_id, '') <> '' THEN $6 ELSE s.plan END,
			status = CASE WHEN COALESCE(s.stripe_subscription_id, '') = '' AND s.status = 'trialing' THEN s.status ELSE 'active' END,
			trial_ends_at = CASE WHEN COALESCE(s.stripe_subscription_id, '') <> '' OR s.status <> 'trialing' THEN NULL
			                     WHEN $4 THEN $7 ELSE s.trial_ends_at END,
			seat_count = 1,
			planned_seats = 0,
			current_period_start = $3,
			current_period_end = $3,
			cancel_at = NULL,
			updated_at = $5
		  WHERE s.stripe_sandbox <> $4`,
		workspaceID, id.New(), time.Time{}, sandbox, now.UTC(), string(PlanNone), trial.ends(now)); err != nil {
		return fmt.Errorf("change the Stripe account of a workspace: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE workspaces w SET plan = s.plan, stripe_customer_id = s.stripe_customer_id
		   FROM subscriptions s WHERE s.workspace_id = w.id AND w.id = $1`, workspaceID); err != nil {
		return fmt.Errorf("write the plan of a workspace: %w", err)
	}
	return tx.Commit()
}

// Customers ends and changes customers in every account of the server. A customer is
// in one of them, and an account that does not have it changes nothing.
type Customers []*StripeClient

// Customers returns the accounts that the hooks report to.
func (h *UsageHooks) Customers() Customers {
	if h == nil {
		return nil
	}
	var accounts Customers
	for _, account := range []*StripeClient{h.Stripe, h.SandboxStripe} {
		if account != nil {
			accounts = append(accounts, account)
		}
	}
	return accounts
}

// EndCustomer is StripeClient.EndCustomer.
func (c Customers) EndCustomer(ctx context.Context, customerID string) error {
	var failed []error
	for _, account := range c {
		failed = append(failed, account.EndCustomer(ctx, customerID))
	}
	return errors.Join(failed...)
}

// ReplaceEmail is StripeClient.ReplaceEmail.
func (c Customers) ReplaceEmail(ctx context.Context, customerID, former, email string) error {
	var failed []error
	for _, account := range c {
		failed = append(failed, account.ReplaceEmail(ctx, customerID, former, email))
	}
	return errors.Join(failed...)
}

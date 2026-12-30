package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/core/id"
)

// A server can have two accounts of Stripe: the one that sells, and a sandbox. Every
// workspace pays in the first one. An administrator of the platform can put a
// workspace into the sandbox in ctrl, to test payment on the server that customers
// use.

// A workspace in the sandbox pays with the test cards of Stripe, and no money moves.
// For it, payment is always open: it can subscribe, and it is read-only without a plan.
// It starts as a new workspace does, with a trial that needs a card (StatusTrialOffered).
// What it buys is real in Bowrain, credits included.
// That is why only an administrator has the setting.

// The two accounts never mix. Each has its own webhook address and signing secret,
// and a WebhookHandler ignores an event about a workspace of the other account.

// SetSandbox puts a workspace into the sandbox, or takes it out. The caller has the
// billing lock of the workspace.
//
// The record has the ids of one account, so a change removes them, with a plan that
// was paid for in it. A plan that an administrator gave stays. Any other workspace
// starts again: in the sandbox as a new one, which starts its trial with a card, and
// outside it as one from before payment opened, in a trial without a card. A workspace
// that has the trial of its account reserved can still start that one.
func (s *PgBillingStore) SetSandbox(ctx context.Context, workspaceID string, sandbox bool, trial Trial, now time.Time) error {
	err := inTx(ctx, s.db.DB, func(tx *sql.Tx) error {
		var plan string
		var given, offered, already bool
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(s.plan, w.plan),
			        COALESCE(s.plan, w.plan) <> $2 AND COALESCE(s.status, '') <> 'trialing' AND COALESCE(s.stripe_subscription_id, '') = '',
			        EXISTS (SELECT 1 FROM account_trials WHERE offered_workspace_id = w.id),
			        COALESCE(s.stripe_sandbox, FALSE)
			   FROM workspaces w LEFT JOIN subscriptions s ON s.workspace_id = w.id
			  WHERE w.id = $1 FOR UPDATE OF w`, workspaceID, string(PlanNone)).Scan(&plan, &given, &offered, &already); err != nil {
			return err
		}
		if already == sandbox {
			return nil
		}
		status := "active"
		var ends *time.Time
		switch {
		case given:
		case sandbox || offered:
			plan, status = string(PlanNone), StatusTrialOffered
		default:
			plan, status, ends = string(trial.Plan), "trialing", new(trial.ends(now))
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO subscriptions
				(id, workspace_id, stripe_customer_id, stripe_subscription_id, plan, status, seat_count, planned_seats,
				 current_period_start, current_period_end, trial_ends_at, stripe_sandbox, created_at, updated_at)
			 VALUES ($1, $2, '', '', $3, $4, 1, 0, $5, $5, $6, $7, $8, $8)
			 ON CONFLICT (workspace_id) DO UPDATE SET
				stripe_customer_id = '', stripe_subscription_id = '',
				plan = EXCLUDED.plan, status = EXCLUDED.status, seat_count = 1, planned_seats = 0,
				current_period_start = EXCLUDED.current_period_start, current_period_end = EXCLUDED.current_period_end,
				cancel_at = NULL, trial_ends_at = EXCLUDED.trial_ends_at, editors_over_seats = FALSE,
				stripe_sandbox = EXCLUDED.stripe_sandbox, updated_at = EXCLUDED.updated_at`,
			id.New(), workspaceID, plan, status, time.Time{}, ends, sandbox, now.UTC()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`UPDATE workspaces SET plan = $2, stripe_customer_id = '' WHERE id = $1`, workspaceID, plan)
		return err
	})
	if err != nil {
		return fmt.Errorf("change the Stripe account of a workspace: %w", err)
	}
	return nil
}

// Customers ends and changes customers in the account that has them: the one that sells,
// or the sandbox. The id of a customer does not tell which one it is.
type Customers struct {
	live, sandbox *StripeClient
}

// Customers returns the accounts that the hooks report to. ok is false without any.
func (h *UsageHooks) Customers() (customers Customers, ok bool) {
	if h == nil {
		return Customers{}, false
	}
	return Customers{live: h.Stripe, sandbox: h.SandboxStripe}, h.Stripe != nil || h.SandboxStripe != nil
}

// errNoSellingAccount is returned for a customer that only the account that sells can
// have, when its key is missing. Its subscription could go on.
var errNoSellingAccount = errors.New("the sandbox does not have the customer, and there is no key for the account that sells")

// EndCustomer is StripeClient.EndCustomer.
func (c Customers) EndCustomer(ctx context.Context, customerID string) error {
	account, err := c.of(ctx, customerID)
	if err != nil || account == nil {
		return err
	}
	return account.EndCustomer(ctx, customerID)
}

// ReplaceEmail is StripeClient.ReplaceEmail.
func (c Customers) ReplaceEmail(ctx context.Context, customerID, former, email string) error {
	account, err := c.of(ctx, customerID)
	if err != nil || account == nil {
		return err
	}
	return account.ReplaceEmail(ctx, customerID, former, email)
}

// of returns the account that has a customer, or nil for one that no longer exists. It
// looks in the sandbox only for a customer that the account that sells does not have, so
// a failure of the sandbox changes nothing for the others.
func (c Customers) of(ctx context.Context, customerID string) (*StripeClient, error) {
	for _, account := range []*StripeClient{c.live, c.sandbox} {
		if account == nil {
			continue
		}
		if has, err := account.hasCustomer(ctx, customerID); err != nil {
			return nil, err
		} else if has {
			return account, nil
		}
	}
	if c.live == nil {
		return nil, errNoSellingAccount
	}
	return nil, nil
}

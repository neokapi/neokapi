package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/core/id"
)

// StatusTrialOffered is the status of a workspace that can start the trial of its
// account with a card. It has no plan until then. Stripe has no such status: the
// subscription is created when the owner completes the payment form.
const StatusTrialOffered = "trial_offered"

// StartTrial implements BillingStore. Of two workspaces that one account creates at
// the same time, the key of account_trials gives one the credits. The account stays in
// that table when the workspace is deleted.
func (s *PgBillingStore) StartTrial(ctx context.Context, userID string, sub *Subscription, credits int64) (started, credited bool, err error) {
	err = inTx(ctx, s.db.DB, func(tx *sql.Tx) error {
		if userID != "" {
			if credited, err = changes(ctx, tx,
				`INSERT INTO account_trials (user_id) VALUES ($1) ON CONFLICT DO NOTHING`, userID); err != nil {
				return err
			}
		}
		if !credited {
			credits = 0
		}
		return startRecord(ctx, tx, sub, credits)
	})
	if errors.Is(err, errHasRecord) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("start trial: %w", err)
	}
	return true, credited, nil
}

// OfferTrial implements BillingStore. An account whose reserved workspace was deleted
// before the trial started has it for the next one.
func (s *PgBillingStore) OfferTrial(ctx context.Context, userID, workspaceID string) (offered bool, err error) {
	if userID == "" {
		return false, nil
	}
	err = inTx(ctx, s.db.DB, func(tx *sql.Tx) error {
		if offered, err = changes(ctx, tx,
			`INSERT INTO account_trials AS a (user_id, offered_workspace_id) VALUES ($1, $2)
			 ON CONFLICT (user_id) DO UPDATE SET offered_workspace_id = $2
			  WHERE a.offered_workspace_id <> ''
			    AND NOT EXISTS (SELECT 1 FROM workspaces w WHERE w.id = a.offered_workspace_id)`,
			userID, workspaceID); err != nil || !offered {
			return err
		}
		return startRecord(ctx, tx, &Subscription{
			WorkspaceID: workspaceID, Plan: PlanNone, Status: StatusTrialOffered, SeatCount: MinSeats,
		}, 0)
	})
	if errors.Is(err, errHasRecord) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("offer the trial: %w", err)
	}
	return offered, nil
}

// TakeTrialOffer implements BillingStore. The credits go to a workspace that has none
// from a trial. In the Stripe sandbox a trial is a test, so the account keeps its own
// and a test card gives the credits each time.
func (s *PgBillingStore) TakeTrialOffer(ctx context.Context, workspaceID, card string, credits int64) (credited bool, err error) {
	err = inTx(ctx, s.db.DB, func(tx *sql.Tx) error {
		var sandbox bool
		if err := tx.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM subscriptions WHERE workspace_id = $1 AND stripe_sandbox)`,
			workspaceID).Scan(&sandbox); err != nil {
			return err
		}
		credited = true
		if !sandbox {
			if _, err := tx.ExecContext(ctx,
				`UPDATE account_trials SET offered_workspace_id = '' WHERE offered_workspace_id = $1`, workspaceID); err != nil {
				return err
			}
			if credited, err = takeTrialCard(ctx, tx, workspaceID, card); err != nil {
				return err
			}
		}
		if !credited {
			_, err := grantTrialCredits(ctx, tx, workspaceID, 0)
			return err
		}
		// An allocation with 0 credits stands for a workspace that got none yet.
		var allocID string
		var used int64
		err := tx.QueryRowContext(ctx,
			`UPDATE credit_allocations SET credits_total = $3
			  WHERE workspace_id = $1 AND source = $2 AND credits_total = 0 RETURNING id, credits_used`,
			workspaceID, SourceTrial, credits).Scan(&allocID, &used)
		if errors.Is(err, sql.ErrNoRows) {
			_, err = grantTrialCredits(ctx, tx, workspaceID, credits)
			return err
		}
		if err != nil {
			return err
		}
		return recordTrialCredits(ctx, tx, workspaceID, allocID, credits, credits-used)
	})
	if err != nil {
		return false, fmt.Errorf("take the offered trial: %w", err)
	}
	return credited, nil
}

// errHasRecord ends the transaction of a trial for a workspace that has a billing
// record already.
var errHasRecord = errors.New("the workspace has a billing record")

// startRecord creates the first billing record of a workspace, with its one-time
// credits.
func startRecord(ctx context.Context, tx *sql.Tx, sub *Subscription, credits int64) error {
	created, err := changes(ctx, tx,
		`INSERT INTO subscriptions
			(id, workspace_id, stripe_customer_id, stripe_subscription_id, plan, status, seat_count,
			 current_period_start, current_period_end, trial_ends_at, created_at, updated_at)
		 VALUES ($1, $2, '', '', $3, $4, $5, $6, $6, $7, $8, $8) ON CONFLICT DO NOTHING`,
		id.New(), sub.WorkspaceID, string(sub.Plan), sub.Status, sub.SeatCount, time.Time{}, sub.TrialEndsAt, time.Now().UTC())
	if err != nil {
		return err
	}
	if !created {
		return errHasRecord
	}
	_, err = grantTrialCredits(ctx, tx, sub.WorkspaceID, credits)
	return err
}

// inTx runs do in a transaction, which an error of do rolls back.
func inTx(ctx context.Context, db *sql.DB, do func(tx *sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback is a no-op after commit
	if err := do(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// changes runs a statement and reports whether it changed a row.
func changes(ctx context.Context, tx *sql.Tx, query string, args ...any) (bool, error) {
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

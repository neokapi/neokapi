package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/bowrain/platformconfig"
)

// Payment is open or closed for a whole installation. An administrator of the
// platform opens it in ctrl, and the setting is platformconfig.KeyPaymentOpen. A
// Stripe key alone opens nothing.
//
// While payment is closed nobody can subscribe, so every workspace without another
// plan is in a trial, and the end of a trial has no effect. A plan is then `free`
// only between two steps, such as the creation of a workspace and the start of its
// trial, and OpenTrials repairs what stays.
//
// While payment is open, a trial ends at its date, and a workspace whose plan is
// `free` is read-only (WriteGate). For a workspace in the Stripe sandbox, payment is
// always open (SetSandbox).

// OpenPayment opens payment, and returns how many trials it gave their days. Each
// trial then has at least trial.Days left, so nobody is locked out on the first
// day. When payment is open already, it changes nothing.
//
// The setting and the ends of the trials are one transaction: the TrialSweeper
// finds payment open together with the new dates.
func (s *PgBillingStore) OpenPayment(ctx context.Context, by string, trial Trial, now time.Time) (opened bool, trials int64, err error) {
	opened, err = s.setPayment(ctx, true, by, now, func(tx *sql.Tx) error {
		if _, err := openTrials(ctx, tx, trial, "", now); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE subscriptions
			    SET trial_ends_at = GREATEST(COALESCE(trial_ends_at, $1), $1), updated_at = $2
			  WHERE status = 'trialing' AND COALESCE(stripe_subscription_id, '') = '' AND NOT stripe_sandbox`,
			trial.ends(now), now.UTC())
		if err != nil {
			return fmt.Errorf("give the trials their days: %w", err)
		}
		trials, err = res.RowsAffected()
		return err
	})
	return opened, trials, err
}

// ClosePayment closes payment, and returns how many workspaces without a plan are
// in a trial again. Subscriptions stay as they are. The dates of the trials stay
// stored, so that a later OpenPayment gives nobody a shorter time.
func (s *PgBillingStore) ClosePayment(ctx context.Context, by string, trial Trial, now time.Time) (closed bool, trials int64, err error) {
	closed, err = s.setPayment(ctx, false, by, now, func(tx *sql.Tx) error {
		trials, err = openTrials(ctx, tx, trial, "", now)
		return err
	})
	return closed, trials, err
}

// setPayment writes the setting, and runs then in the same transaction when that
// changed it. Of two people who set it at the same time, one changes it.
func (s *PgBillingStore) setPayment(ctx context.Context, open bool, by string, now time.Time, then func(*sql.Tx) error) (changed bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback is a no-op after commit

	// The insert locks the row for the rest of the transaction, also when it was
	// not there.
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO platform_config (key, value, updated_by) VALUES ($1, 'false'::jsonb, $2) ON CONFLICT (key) DO NOTHING`,
		platformconfig.KeyPaymentOpen, by); err != nil {
		return false, fmt.Errorf("read whether payment is open: %w", err)
	}
	var was bool
	if err := tx.QueryRowContext(ctx,
		`SELECT value = 'true'::jsonb FROM platform_config WHERE key = $1 FOR UPDATE`, platformconfig.KeyPaymentOpen).Scan(&was); err != nil {
		return false, fmt.Errorf("read whether payment is open: %w", err)
	}
	if was == open {
		return false, nil
	}
	settings := map[string]any{platformconfig.KeyPaymentOpen: open}
	if open {
		settings[platformconfig.KeyPaymentOpenedAt] = now.UTC().Format(time.RFC3339)
	}
	for key, value := range settings {
		raw, err := json.Marshal(value)
		if err != nil {
			return false, err
		}
		if err := platformconfig.Write(ctx, tx, key, raw, by); err != nil {
			return false, err
		}
	}
	if err := then(tx); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit the payment setting: %w", err)
	}
	return true, nil
}

// TrialsToOpen returns how many workspaces OpenPayment would give the days of a
// trial.
func (s *PgBillingStore) TrialsToOpen(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM workspaces w LEFT JOIN subscriptions s ON s.workspace_id = w.id
		  WHERE COALESCE(s.stripe_subscription_id, '') = ''
		    AND NOT COALESCE(s.stripe_sandbox, FALSE)
		    AND (s.status = 'trialing' OR (w.plan = $1 AND COALESCE(s.plan, $1) = $1))`, string(PlanNone)).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count the trials: %w", err)
	}
	return n, nil
}

// OpenTrials puts the workspaces without a plan into a trial while payment is
// closed, and returns how many. With a workspaceID it is for that one only. The
// balance of a workspace stays as it is, also a negative one, because a trial that
// starts here has no new credits.
//
// While payment is open it changes nothing. It reads the setting from the database,
// because a server can still have the old value in memory.
//
// A workspace with another plan is no trial, whoever gave it the plan. One in the
// Stripe sandbox can subscribe, so it gets no trial here.
func (s *PgBillingStore) OpenTrials(ctx context.Context, trial Trial, workspaceID string) (int64, error) {
	var open bool
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM platform_config WHERE key = $1 AND value = 'true'::jsonb)`,
		platformconfig.KeyPaymentOpen).Scan(&open); err != nil {
		return 0, fmt.Errorf("read whether payment is open: %w", err)
	}
	if open {
		return 0, nil
	}
	return openTrials(ctx, s.db, trial, workspaceID, time.Now())
}

func openTrials(ctx context.Context, e platformconfig.Execer, trial Trial, workspaceID string, now time.Time) (int64, error) {
	// A given plan that is higher than the plan of a trial has no end. A record can
	// have the status of the trial that the plan replaced.
	if trial.Plan != PlanEnterprise {
		if _, err := e.ExecContext(ctx,
			`UPDATE subscriptions SET status = 'active', trial_ends_at = NULL, updated_at = $2
			  WHERE plan = $1 AND status = 'trialing' AND COALESCE(stripe_subscription_id, '') = ''
			    AND ($3 = '' OR workspace_id = $3)`,
			string(PlanEnterprise), now.UTC(), workspaceID); err != nil {
			return 0, fmt.Errorf("end the trials of given plans: %w", err)
		}
	}
	res, err := e.ExecContext(ctx,
		`WITH opened AS (
			INSERT INTO subscriptions AS s
				(id, workspace_id, stripe_customer_id, stripe_subscription_id, plan, status, seat_count,
				 current_period_start, current_period_end, trial_ends_at, created_at, updated_at)
			SELECT gen_random_uuid()::text, id, '', '', $1, 'trialing', 1, $2, $2, $3, $4, $4
			  FROM workspaces WHERE plan = $5 AND ($6 = '' OR id = $6)
			ON CONFLICT (workspace_id) DO UPDATE
			   SET plan = $1, status = 'trialing', trial_ends_at = $3, cancel_at = NULL, updated_at = $4
			 WHERE COALESCE(s.stripe_subscription_id, '') = '' AND s.plan = $5 AND NOT s.stripe_sandbox
			RETURNING workspace_id
		 ), synced AS (
			-- A plan whose write to the workspace failed.
			UPDATE workspaces w SET plan = s.plan FROM subscriptions s
			 WHERE s.workspace_id = w.id AND w.plan = $5 AND s.plan <> $5 AND ($6 = '' OR w.id = $6)
		 )
		 UPDATE workspaces w SET plan = $1 FROM opened WHERE w.id = opened.workspace_id`,
		string(trial.Plan), time.Time{}, trial.ends(now), now.UTC(), string(PlanNone), workspaceID)
	if err != nil {
		return 0, fmt.Errorf("start the trials of the workspaces without a plan: %w", err)
	}
	return res.RowsAffected()
}

package billing

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/platformconfig"
)

// TrialReminderTime is how long before the end of a trial its owner gets an email.
const TrialReminderTime = 3 * 24 * time.Hour

const trialReminderBatch = 100

// EndingTrial is a trial whose owner gets the email before its end.
type EndingTrial struct {
	WorkspaceID string
	Plan        Plan
	EndsAt      time.Time
}

// occasion is the end of the trial, as billing_notices has it.
func (t EndingTrial) occasion() string { return t.EndsAt.UTC().Format(time.RFC3339) }

// ClaimEndingTrials returns the trials that end after now and not after before, and
// marks the email of each as sent. Of several servers, one gets a trial. While
// payment is closed, only the trial of a workspace in the Stripe sandbox ends.
func (s *PgBillingStore) ClaimEndingTrials(ctx context.Context, now, before time.Time, limit int) ([]EndingTrial, error) {
	rows, err := s.db.QueryContext(ctx,
		`WITH due AS (
			SELECT s.workspace_id, s.plan, s.trial_ends_at,
			       to_char(s.trial_ends_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"') AS occasion
			  FROM subscriptions s
			 WHERE s.status = 'trialing' AND COALESCE(s.stripe_subscription_id, '') = ''
			   AND s.trial_ends_at > $1 AND s.trial_ends_at <= $2
			   AND (s.stripe_sandbox OR EXISTS (SELECT 1 FROM platform_config WHERE key = $3 AND value = 'true'::jsonb))
		 ), claimed AS (
			INSERT INTO billing_notices (workspace_id, notice, occasion, claimed_at)
			SELECT d.workspace_id, $4, d.occasion, $1 FROM due d
			 WHERE NOT EXISTS (SELECT 1 FROM billing_notices n
			                    WHERE n.workspace_id = d.workspace_id AND n.notice = $4 AND n.occasion = d.occasion)
			 ORDER BY d.trial_ends_at
			 LIMIT $5
			ON CONFLICT DO NOTHING
			RETURNING workspace_id
		 )
		 SELECT d.workspace_id, d.plan, d.trial_ends_at FROM due d JOIN claimed c USING (workspace_id) ORDER BY d.trial_ends_at`,
		now.UTC(), before.UTC(), platformconfig.KeyPaymentOpen, string(NoticeTrialEnds), limit)
	if err != nil {
		return nil, fmt.Errorf("claim the trials that end soon: %w", err)
	}
	defer rows.Close()
	var ending []EndingTrial
	for rows.Next() {
		var t EndingTrial
		if err := rows.Scan(&t.WorkspaceID, &t.Plan, &t.EndsAt); err != nil {
			return nil, fmt.Errorf("scan a trial that ends soon: %w", err)
		}
		ending = append(ending, t)
	}
	return ending, rows.Err()
}

// TrialReminderStore is the part of the store that the TrialReminder uses.
type TrialReminderStore interface {
	ClaimEndingTrials(ctx context.Context, now, before time.Time, limit int) ([]EndingTrial, error)
	NoticeStore
}

// TrialReminder sends the owner of a trial one email before it ends (EmailLoop). The
// end itself is the work of the TrialSweeper.
type TrialReminder struct {
	Store TrialReminderStore
	// Send sends the email. After an error, the trial is tried again later.
	Send func(ctx context.Context, t EndingTrial) error
}

func (r *TrialReminder) remind(ctx context.Context, now time.Time) {
	for {
		ending, err := r.Store.ClaimEndingTrials(ctx, now, now.Add(TrialReminderTime), trialReminderBatch)
		if err != nil {
			slog.WarnContext(ctx, "cannot read the trials that end soon", "error", err)
			return
		}
		failed := false
		for _, t := range ending {
			if err := r.Send(ctx, t); err != nil {
				failed = true
				slog.WarnContext(ctx, "the email before the end of a trial was not sent", "workspace", t.WorkspaceID, "error", err)
				releaseNotice(ctx, r.Store, t.WorkspaceID, NoticeTrialEnds, t.occasion())
			}
		}
		// A trial that failed is due again, so the next look is an hour later.
		if failed || len(ending) < trialReminderBatch {
			return
		}
	}
}

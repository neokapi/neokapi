package billing

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/platformconfig"
)

// TrialReminderTime is how long before the end of a trial its owner gets an email.
const TrialReminderTime = 3 * 24 * time.Hour

const (
	// trialReminderInterval is the time between two looks for trials that end soon.
	// It is also the time until an email that was not sent is tried again.
	trialReminderInterval = 6 * time.Hour
	trialReminderBatch    = 100
)

// Notice is a kind of email about billing. A workspace gets each one once for an
// occasion, such as the end of its trial (billing_notices).
type Notice string

// NoticeTrialEnds is the email before a trial ends. Its occasion is the end, so a
// trial that got more days has a new one.
const NoticeTrialEnds Notice = "trial_ends"

// EndingTrial is a trial whose owner gets the email before its end.
type EndingTrial struct {
	WorkspaceID string
	EndsAt      time.Time
}

// occasion is the end of the trial, as billing_notices has it.
func (t EndingTrial) occasion() string { return t.EndsAt.UTC().Format(time.RFC3339) }

// ClaimEndingTrials returns the trials that end after now and not after before, and
// marks the email of each as sent. Of several servers, one gets a trial. While
// payment is closed no trial ends, so there is none.
func (s *PgBillingStore) ClaimEndingTrials(ctx context.Context, now, before time.Time, limit int) ([]EndingTrial, error) {
	rows, err := s.db.QueryContext(ctx,
		`WITH due AS (
			SELECT s.workspace_id, s.trial_ends_at,
			       to_char(s.trial_ends_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"') AS occasion
			  FROM subscriptions s
			 WHERE s.status = 'trialing' AND COALESCE(s.stripe_subscription_id, '') = ''
			   AND s.trial_ends_at > $1 AND s.trial_ends_at <= $2
			   AND EXISTS (SELECT 1 FROM platform_config WHERE key = $3 AND value = 'true'::jsonb)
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
		 SELECT d.workspace_id, d.trial_ends_at FROM due d JOIN claimed c USING (workspace_id) ORDER BY d.trial_ends_at`,
		now.UTC(), before.UTC(), platformconfig.KeyPaymentOpen, string(NoticeTrialEnds), limit)
	if err != nil {
		return nil, fmt.Errorf("claim the trials that end soon: %w", err)
	}
	defer rows.Close()
	var ending []EndingTrial
	for rows.Next() {
		var t EndingTrial
		if err := rows.Scan(&t.WorkspaceID, &t.EndsAt); err != nil {
			return nil, fmt.Errorf("scan a trial that ends soon: %w", err)
		}
		ending = append(ending, t)
	}
	return ending, rows.Err()
}

// ReleaseEndingTrial takes the mark of ClaimEndingTrials away, for an email that was
// not sent.
func (s *PgBillingStore) ReleaseEndingTrial(ctx context.Context, t EndingTrial) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM billing_notices WHERE workspace_id = $1 AND notice = $2 AND occasion = $3`,
		t.WorkspaceID, string(NoticeTrialEnds), t.occasion())
	if err != nil {
		return fmt.Errorf("release a trial that ends soon: %w", err)
	}
	return nil
}

// TrialReminderStore is the part of the store that the TrialReminder uses.
type TrialReminderStore interface {
	ClaimEndingTrials(ctx context.Context, now, before time.Time, limit int) ([]EndingTrial, error)
	ReleaseEndingTrial(ctx context.Context, t EndingTrial) error
}

// TrialReminder sends the owner of a trial one email before it ends. It runs in the
// server, which has the mail settings and the address of the app. The end itself is
// the work of the TrialSweeper.
type TrialReminder struct {
	Store TrialReminderStore
	// Send sends the email. After an error, the trial is tried again later.
	Send func(ctx context.Context, t EndingTrial) error
}

// Run looks for trials that end soon, at once and then every few hours, until ctx is
// canceled.
func (r *TrialReminder) Run(ctx context.Context) {
	ticker := time.NewTicker(trialReminderInterval)
	defer ticker.Stop()
	for {
		_ = observe.Contain(ctx, "trial reminder", func() error {
			r.remind(ctx, time.Now())
			return nil
		})
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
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
				// The trial is free again also when the server stops now.
				if err := r.Store.ReleaseEndingTrial(context.WithoutCancel(ctx), t); err != nil {
					slog.WarnContext(ctx, "the email before the end of a trial is not tried again", "workspace", t.WorkspaceID, "error", err)
				}
			}
		}
		// A trial that failed is due again, so the next look waits for the ticker.
		if failed || len(ending) < trialReminderBatch {
			return
		}
	}
}

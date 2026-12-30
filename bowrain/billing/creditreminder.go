package billing

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// creditEmailsDueQuery returns the workspaces that spent credits in the present period,
// and whose owner has no email yet about a balance of zero or about creditsLowShare.
//
// The period is the one of the last payment, and the calendar month from $1 to $2 for
// every other workspace (creditOccasion). A workspace that spent nothing in it is left
// out: its credits were used up before, or it never had any. So is one whose subscription
// has ended, because its credits ended with it (creditEmailsFor).
const creditEmailsDueQuery = `
		WITH plan AS (` + currentPlanCredits + ` ORDER BY a.workspace_id, a.week_end DESC),
		     balance AS (
			SELECT c.workspace_id, SUM(c.credits_total - c.credits_used) AS credits
			  FROM credit_allocations c
			 WHERE c.source IN ('trial', 'purchased') OR c.id IN (SELECT id FROM plan)
			 GROUP BY c.workspace_id)
		SELECT b.workspace_id
		  FROM balance b
		  LEFT JOIN plan p ON p.workspace_id = b.workspace_id
		 CROSS JOIN LATERAL (
			SELECT CASE WHEN p.source = 'payment' THEN p.week_start ELSE $1 END AS since,
			       CASE WHEN p.source = 'payment' THEN to_char(p.week_start AT TIME ZONE 'UTC', 'YYYY-MM-DD')
			            ELSE $6 END AS occasion) o
		 WHERE CASE
		         WHEN b.credits <= 0 THEN NOT EXISTS (
		              SELECT 1 FROM billing_notices n
		               WHERE n.workspace_id = b.workspace_id AND n.notice = $4 AND n.occasion = o.occasion)
		         ELSE p.credits_total > 0 AND p.credits_used >= p.credits_total * $3::float8 AND NOT EXISTS (
		              SELECT 1 FROM billing_notices n
		               WHERE n.workspace_id = b.workspace_id AND n.notice = $5 AND n.occasion = o.occasion)
		       END
		   AND EXISTS (SELECT 1 FROM credit_ledger l
		                WHERE l.workspace_id = b.workspace_id AND l.created_at >= o.since AND ` + spentCredits + `)
		   AND NOT EXISTS (SELECT 1 FROM subscriptions s
		                    WHERE s.workspace_id = b.workspace_id AND s.status = 'canceled')
		 ORDER BY b.workspace_id`

// CreditEmailsDue implements CreditReminderStore.
func (s *PgBillingStore) CreditEmailsDue(ctx context.Context, now time.Time) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, creditEmailsDueQuery, MonthStart(now), MonthEnd(now),
		creditsLowShare, string(NoticeCreditsUsedUp), string(NoticeCreditsLow), creditOccasion(nil, now))
	if err != nil {
		return nil, fmt.Errorf("read the workspaces that are low on credits: %w", err)
	}
	defer rows.Close()
	var due []string
	for rows.Next() {
		var workspaceID string
		if err := rows.Scan(&workspaceID); err != nil {
			return nil, fmt.Errorf("scan a workspace that is low on credits: %w", err)
		}
		due = append(due, workspaceID)
	}
	return due, rows.Err()
}

// CreditReminderStore is the part of the store that finds the workspaces of a
// CreditReminder.
type CreditReminderStore interface {
	// CreditEmailsDue returns the workspaces whose owner may need an email about
	// credits. UsageHooks makes the final check.
	CreditEmailsDue(ctx context.Context, now time.Time) ([]string, error)
}

// CreditReminder sends the emails about credits that the worker spent. The worker does
// most of the AI work and has no mail settings. Credits that the server spends lead to
// the same emails at once (UsageHooks.checkCreditThresholds), and billing_notices
// keeps each email to one.
type CreditReminder struct {
	Store CreditReminderStore
	Hooks *UsageHooks
}

func (r *CreditReminder) remind(ctx context.Context, now time.Time) {
	due, err := r.Store.CreditEmailsDue(ctx, now)
	if err != nil {
		slog.WarnContext(ctx, "cannot read the workspaces that are low on credits", "error", err)
		return
	}
	for _, workspaceID := range due {
		r.Hooks.checkCreditThresholds(ctx, workspaceID)
	}
}

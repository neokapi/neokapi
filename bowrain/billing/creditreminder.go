package billing

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// creditEmailsDueQuery returns the workspaces that spent credits this month, and whose
// owner has no email yet about a balance of zero or about creditsLowShare.
//
// The month is $1 to $2. A workspace that spent nothing is left out: its credits were
// used up in an earlier month, or it never had any.
const creditEmailsDueQuery = `
	SELECT a.workspace_id
	  FROM credit_allocations a
	 WHERE a.source IN ('trial', 'purchased')
	    OR (a.source = 'plan' AND a.week_start = $1 AND a.week_end = $2)
	 GROUP BY a.workspace_id
	HAVING CASE
	         WHEN SUM(a.credits_total - a.credits_used) <= 0 THEN NOT EXISTS (
	              SELECT 1 FROM billing_notices n
	               WHERE n.workspace_id = a.workspace_id AND n.notice = $4 AND n.occasion = $6)
	         ELSE BOOL_OR(a.source = 'plan' AND a.credits_total > 0
	                      AND a.credits_used >= a.credits_total * $3::float8) AND NOT EXISTS (
	              SELECT 1 FROM billing_notices n
	               WHERE n.workspace_id = a.workspace_id AND n.notice = $5 AND n.occasion = $6)
	       END
	   AND EXISTS (SELECT 1 FROM credit_ledger l
	                WHERE l.workspace_id = a.workspace_id AND l.created_at >= $1 AND l.amount < 0)
	 ORDER BY a.workspace_id`

// CreditEmailsDue implements CreditReminderStore.
func (s *PgBillingStore) CreditEmailsDue(ctx context.Context, now time.Time) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, creditEmailsDueQuery, MonthStart(now), MonthEnd(now),
		creditsLowShare, string(NoticeCreditsUsedUp), string(NoticeCreditsLow), monthOf(now))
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

package billing

import (
	"context"
	"database/sql"
	"errors"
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
		if err := r.Hooks.ensureMonth(ctx, workspaceID); err != nil {
			slog.WarnContext(ctx, "cannot read the credits of a workspace", "workspace", workspaceID, "error", err)
			continue
		}
		r.Hooks.checkCreditThresholds(ctx, workspaceID)
	}
}

// ensureMonth creates the credits of this month for a paid workspace that has none
// yet. A request for the workspace does the same, and in a new month the worker can
// be there first.
func (h *UsageHooks) ensureMonth(ctx context.Context, workspaceID string) error {
	sub, err := h.Store.GetSubscription(ctx, workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = EnsureMonthlyAllocation(ctx, h.Store, workspaceID, sub.Plan)
	return err
}

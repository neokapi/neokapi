package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
)

// TrialMonthlyTokens is how many tokens a trial can use in a month on the platform's
// AI, beside the credits that somebody bought or an operator granted. It is a second
// limit, above the one-time credits of a trial (FreeTrialGrantCredits), and it is
// counted from the usage records. So it also ends the work of a trial whose credits
// are not charged because of a defect.
const TrialMonthlyTokens = 400_000

// CreditUsage reads the usage records of a workspace. *jobs.QuotaStoreDB implements
// it.
type CreditUsage interface {
	// CreditTokens returns the tokens of this month's AI work that credits pay for.
	// ownLimit is true for a workspace with a monthly limit that an operator set, and
	// that limit applies in the place of TrialMonthlyTokens.
	CreditTokens(ctx context.Context, workspaceID string) (tokens int64, ownLimit bool, err error)
}

// LimitTrials applies TrialMonthlyTokens to the balance of each trial. Without it, a
// trial has only the limit of its credits.
func (s *PgBillingStore) LimitTrials(usage CreditUsage) {
	s.usage = usage
}

// LimitedByCredits reports whether the platform's AI stops for a workspace when its
// credits are used. It is false for Enterprise, for a workspace without a plan, and
// for one that has never had credits, because their work goes on without any
// (CheckCredits, ReserveCredits). It implements jobs.CreditLimits.
func (s *PgBillingStore) LimitedByCredits(ctx context.Context, workspaceID string) (bool, error) {
	sub, err := s.GetSubscription(ctx, workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if sub.Plan == PlanEnterprise {
		return false, nil
	}
	_, err = s.CheckCredits(ctx, workspaceID)
	if errors.Is(err, errNoAllocation) {
		return false, nil
	}
	return err == nil, err
}

// trialLeft returns what TrialMonthlyTokens leaves a trial in this month, in credits.
// limited is false for a workspace that is not in a trial. A limit that cannot be read
// is logged and does not apply, and the credits of the workspace still do.
func (s *PgBillingStore) trialLeft(ctx context.Context, workspaceID string) (left int64, limited bool) {
	if s.usage == nil {
		return 0, false
	}
	left, limited, err := s.readTrialLeft(ctx, workspaceID)
	if err != nil {
		slog.WarnContext(ctx, "billing: the monthly limit of a trial could not be read",
			"workspace", workspaceID, "error", err)
		return 0, false
	}
	return left, limited
}

func (s *PgBillingStore) readTrialLeft(ctx context.Context, workspaceID string) (left int64, limited bool, err error) {
	var status string
	var added int64
	err = s.db.QueryRowContext(ctx,
		`SELECT status, (SELECT COALESCE(SUM(credits_total), 0) FROM credit_allocations
		                  WHERE workspace_id = $1 AND source = 'purchased')
		   FROM subscriptions WHERE workspace_id = $1`, workspaceID).Scan(&status, &added)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("read the trial: %w", err)
	}
	if status != "trialing" {
		return 0, false, nil
	}
	used, ownLimit, err := s.usage.CreditTokens(ctx, workspaceID)
	if err != nil || ownLimit {
		return 0, false, err
	}
	return TokensToCredits(TrialMonthlyTokens) + added - TokensToCredits(int(used)), true, nil
}

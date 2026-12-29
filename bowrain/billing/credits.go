package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// Credit allocation sources. Credits are the single user-facing ledger (Epic
// 004). A workspace draws from three buckets:
//
//   - The credits of its plan. A subscription in Stripe gives them with each paid
//     invoice (SourcePayment, GrantPaidCredits), for the seats of the invoice. They
//     last until the next payment, and what is left then expires. A plan that was
//     given without a payment has its credits for each calendar month (SourcePlan,
//     EnsureMonthlyAllocation). GetCurrentAllocation returns the ones that apply. A
//     trial, and a workspace without a plan, have none.
//   - SourceTrial: the one-time trial grant of an account, in the first workspace
//     that it creates (FreeTrialGrantCredits, StartTrial). Non-expiring. Every
//     other workspace has this bucket with 0 credits, so an account without a
//     payment costs at most one grant.
//   - SourcePurchased: one-time top-up packs bought with Stripe. Non-expiring —
//     they persist across monthly rollovers until spent (see the non-expiring
//     sentinel below).
//
// Spend cascades plan → trial → purchased (PgBillingStore.DeductCredits): the
// expiring bucket is drained first (it ends with its period anyway), then
// the promotional trial grant, and paid-for pack credits last — a customer's
// paid balance is preserved the longest. The spendable balance sums all three
// (PgBillingStore.CheckCredits).
const (
	SourcePlan      = "plan"
	SourcePayment   = "payment"
	SourceTrial     = "trial"
	SourcePurchased = "purchased"
)

// UnlimitedCredits is the monthly grant of a plan without a limit. It is far more
// than a workspace can use, so the ledger works as for the other plans.
const UnlimitedCredits = int64(1<<62 - 1)

// IsUnlimited reports whether a balance comes from a grant of UnlimitedCredits.
// Such a balance is a number for the ledger, and nothing to show to a person.
func IsUnlimited(balance int64) bool {
	return balance >= UnlimitedCredits/4
}

// nonExpiringPeriodStart / nonExpiringPeriodEnd are the sentinel period bounds
// stored on non-expiring credit allocations (trial grants and purchased packs).
// Neither is tied to any calendar period; storing them under a fixed sentinel
// collapses every grant of a source into a single row per workspace via the
// UNIQUE(workspace_id, week_start, source) constraint — one accumulating row
// for purchased packs, one grant-once row for the trial — and keeps them out of
// the queries for the credits of the plan. They are identified and summed purely by
// source, so they never expire.
var (
	nonExpiringPeriodStart = time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	nonExpiringPeriodEnd   = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
)

// allocationPeriod returns the (period start, period end) bounds to store a
// grant of the given source under: the current calendar month for the credits of a
// plan that was given, the non-expiring sentinel for trial grants and purchased packs.
//
// The columns holding these bounds are still named week_start/week_end — a
// historical name from the weekly-allowance era, kept because renaming them is
// not a zero-downtime change (see billing migration 6).
func allocationPeriod(source string, now time.Time) (periodStart, periodEnd time.Time) {
	if source == SourceTrial || source == SourcePurchased {
		return nonExpiringPeriodStart, nonExpiringPeriodEnd
	}
	return MonthStart(now), MonthEnd(now)
}

// MonthStart returns the first instant (day 1, 00:00 UTC) of the calendar month
// containing t.
func MonthStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// MonthEnd returns the first instant of the next calendar month (the exclusive
// end of the month containing t) — which is also when a plan that was given has its
// next credits.
func MonthEnd(t time.Time) time.Time {
	return MonthStart(t).AddDate(0, 1, 0)
}

// EnsureMonthlyAllocation returns the credits of the workspace's plan that apply now
// (GetCurrentAllocation). For a plan that was given without a payment, it creates those
// of a new calendar month first. It is invoked on every workspace-scoped request
// (MonthlyAllocationMiddleware) and with every check and charge of credits
// (PgBillingStore.planCredits), so the fast path is a single read.
//
// It creates nothing, and can return (nil, nil), for:
//
//   - A plan with no recurring allowance (MonthlyCredits == 0), which is a workspace
//     without a plan.
//   - A trial. It has the features of its plan and not the monthly allowance, so a new
//     workspace costs at most one trial grant.
//   - A subscription in Stripe. Its credits come with each paid invoice
//     (GrantPaidCredits), and never with its status: Stripe sets that to active before
//     it takes the payment of a new period.
func EnsureMonthlyAllocation(ctx context.Context, store BillingStore, workspaceID string, plan Plan) (*CreditAllocation, error) {
	alloc, err := store.GetCurrentAllocation(ctx, workspaceID)
	if err == nil && alloc != nil {
		return alloc, nil
	}

	if CreditsForPlan(plan) == 0 {
		return nil, nil
	}
	seats := MinSeats
	sub, err := store.GetSubscription(ctx, workspaceID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		// The allowance is for the seats, so the next request tries again.
		return nil, fmt.Errorf("read the workspace's subscription: %w", err)
	}
	if err == nil && sub != nil {
		if sub.Status == "trialing" || sub.paysByInvoice() {
			return nil, nil
		}
		seats = sub.SeatCount
	}
	credits := MonthlyAllowance(plan, seats)
	if credits < 0 {
		credits = UnlimitedCredits
	}

	if err := store.GrantCredits(ctx, workspaceID, credits, SourcePlan); err != nil {
		return nil, err
	}

	return store.GetCurrentAllocation(ctx, workspaceID)
}

// EnsureTrialGrant grants a workspace the one-time credits on a server that gives
// every workspace its plan (GivePlan). Such a server has no trials, and an account
// has the credits in each of its workspaces. Everywhere else they come with the
// trial (StartTrial).
//
// Idempotent: at most one grant per workspace, ever (enforced by the store's unique
// key). Nil-store safe; errors are logged, not returned, because the next request
// tries a missed grant again, and it must never fail workspace creation.
func EnsureTrialGrant(ctx context.Context, store BillingStore, workspaceID string) {
	if store == nil || workspaceID == "" {
		return
	}
	if _, err := store.GrantTrialCredits(ctx, workspaceID, FreeTrialGrantCredits); err != nil {
		slog.Info("billing: failed to ensure trial credit grant", "id", workspaceID, "error", err)
	}
}

// errNoAllocation preserves the historical "no allocation" signal CheckCredits
// returns for a workspace with no credit rows at all, so callers (the enqueue
// pre-check, QuotaGuard) degrade to allowing the request on deployments where
// billing rows are not being provisioned.
var errNoAllocation = errors.New("check credits: no credit allocations for workspace")

// ContainerTimeCredits converts container time duration to credits.
// Container time costs 10 credits per second.
func ContainerTimeCredits(d time.Duration) int64 {
	seconds := max(int64(d.Seconds()), 1)
	return seconds * 10
}

// TokensToCredits converts AI token count to credits.
// 1 token = 1 credit.
func TokensToCredits(tokens int) int64 {
	return int64(tokens)
}

// CreditsToTokens is the inverse of TokensToCredits.
func CreditsToTokens(credits int64) int {
	return int(credits)
}

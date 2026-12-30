package billing

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// DefaultTrialPlan is the plan whose features a workspace has during its trial.
const DefaultTrialPlan = PlanTeam

// DefaultTrialDays is the length of a trial.
const DefaultTrialDays = 14

// Trial is the plan and the length of a trial. An administrator of the platform
// sets both in ctrl (platformconfig DefaultPlan and TrialDays).
//
// A trial has one of two forms. While payment is closed, it starts with the workspace,
// needs no card and is not in Stripe (StartTrial). It has no end until payment opens,
// and then at least Days. While payment is open, it starts when the owner enters a
// card, as a subscription in Stripe whose first payment is due after Days (OfferTrial).
type Trial struct {
	Plan Plan
	Days int
}

// NewTrial returns the trial of the two settings. A value that cannot be used is
// replaced with the default, so a wrong setting does not stop a sign-up. No plan is
// such a value, because a workspace without one is read-only once payment is open.
func NewTrial(plan string, days int) Trial {
	trial := Trial{Plan: Plan(plan), Days: days}
	if !ValidPlans[trial.Plan] || trial.Plan == PlanNone {
		trial.Plan = DefaultTrialPlan
	}
	if trial.Days <= 0 {
		trial.Days = DefaultTrialDays
	}
	return trial
}

// ends is the end of a trial that starts at now.
func (t Trial) ends(now time.Time) time.Time { return now.UTC().AddDate(0, 0, t.Days) }

// StartTrial starts the trial of a workspace that has just been created, while payment
// is closed. Every workspace gets one, because nobody could subscribe it. The first
// workspace of the account userID has the one-time credits, also when an earlier one no
// longer exists. credited reports that it is this one, and every other workspace has no
// credits. started is false for a workspace that got no trial.
//
// The trial ends at trial_ends_at, once payment is open. The TrialSweeper then takes
// the plan away, and the workspace is read-only (ReadOnlyError).
//
// The trial gives the features of the plan and not its monthly credits:
// EnsureMonthlyAllocation skips a workspace with the status `trialing`. The
// credits of the trial are FreeTrialGrantCredits, once for the account.
//
// syncer writes the plan to the workspace. A failure is logged. The next request to
// the workspace starts a trial that is missing, and writes a plan that is missing.
func StartTrial(ctx context.Context, store BillingStore, userID, workspaceID string, trial Trial, syncer WorkspacePlanSyncer) (started, credited bool) {
	if store == nil {
		return false, false
	}
	ends := trial.ends(time.Now())
	started, credited, err := store.StartTrial(ctx, userID, &Subscription{
		WorkspaceID: workspaceID,
		Plan:        trial.Plan,
		Status:      "trialing",
		SeatCount:   MinSeats,
		TrialEndsAt: &ends,
	}, FreeTrialGrantCredits)
	if err != nil {
		slog.ErrorContext(ctx, "billing: start the trial of a workspace", "id", workspaceID, "error", err)
		return false, false
	}
	if !started {
		startWithoutCredits(ctx, store, workspaceID)
		return false, false
	}

	// The limits of the workspace are read from its own plan.
	if syncer != nil {
		if err := syncer.SyncWorkspacePlan(ctx, workspaceID, string(trial.Plan), ""); err != nil {
			slog.ErrorContext(ctx, "billing: write the plan of a trial to its workspace", "id", workspaceID, "error", err)
		}
	}
	_ = store.RecordBillingEvent(ctx, trialStarted(workspaceID, trial.Plan, trial.Days))
	return started, credited
}

// OfferTrial offers the trial of an account in a workspace that it has just created,
// while payment is open. An account has one trial, in the first workspace that it
// creates. The workspace has no plan and is read-only until the owner enters a card.
// Stripe then has the trial, and the WebhookHandler gives the workspace the plan and
// the one-time credits.
//
// Any other workspace needs a subscription before its first change.
func OfferTrial(ctx context.Context, store BillingStore, userID, workspaceID string) {
	if store == nil {
		return
	}
	offered, err := store.OfferTrial(ctx, userID, workspaceID)
	if err != nil {
		// The next request to the workspace tries again.
		slog.ErrorContext(ctx, "billing: offer the trial of an account", "id", workspaceID, "error", err)
		return
	}
	if !offered {
		startWithoutCredits(ctx, store, workspaceID)
	}
}

// startWithoutCredits gives a workspace a balance of 0. Without one, its AI work has no
// limit.
func startWithoutCredits(ctx context.Context, store BillingStore, workspaceID string) {
	if _, err := store.GrantTrialCredits(ctx, workspaceID, 0); err != nil {
		slog.ErrorContext(ctx, "billing: start a workspace without credits", "id", workspaceID, "error", err)
	}
}

func trialStarted(workspaceID string, plan Plan, days int) *BillingEvent {
	return &BillingEvent{
		WorkspaceID: workspaceID,
		EventType:   "trial_started",
		Detail:      fmt.Sprintf("%d-day %s trial activated", days, plan),
	}
}

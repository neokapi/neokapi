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
type Trial struct {
	Plan Plan
	Days int
}

// NewTrial returns the trial of the two settings. A value that cannot be used is
// replaced with the default, so a wrong setting does not stop a sign-up.
func NewTrial(plan string, days int) Trial {
	trial := Trial{Plan: Plan(plan), Days: days}
	if !ValidPlans[trial.Plan] {
		trial.Plan = DefaultTrialPlan
	}
	if trial.Days <= 0 {
		trial.Days = DefaultTrialDays
	}
	return trial
}

// StartTrial starts the trial of a workspace that an account has just created,
// and returns whether it did. An account has one trial, in the first workspace
// that it creates. Every other workspace starts on Free without credits, also when
// the first one no longer exists.
//
// The trial needs no card and is not in Stripe. It ends at trial_ends_at, when the
// TrialSweeper moves the workspace to Free.
//
// The trial gives the features of the plan and not its monthly credits:
// EnsureMonthlyAllocation skips a workspace with the status `trialing`. The
// credits of the trial are FreeTrialGrantCredits, once for the account.
//
// syncer writes the plan to the workspace. A failure is logged, and the workspace
// is then on Free. The next request to it starts the trial (HasTrialCredits).
func StartTrial(ctx context.Context, store BillingStore, userID, workspaceID string, trial Trial, syncer WorkspacePlanSyncer) bool {
	if store == nil {
		return false
	}
	started := false
	if userID != "" {
		ends := time.Now().UTC().AddDate(0, 0, trial.Days)
		var err error
		started, err = store.StartTrial(ctx, userID, &Subscription{
			WorkspaceID: workspaceID,
			Plan:        trial.Plan,
			Status:      "trialing",
			SeatCount:   1,
			TrialEndsAt: &ends,
		}, FreeTrialGrantCredits)
		if err != nil {
			slog.ErrorContext(ctx, "billing: start the trial of a workspace", "id", workspaceID, "error", err)
			return false
		}
	}
	if !started {
		if _, err := store.GrantTrialCredits(ctx, workspaceID, 0); err != nil {
			slog.ErrorContext(ctx, "billing: start a workspace without credits", "id", workspaceID, "error", err)
		}
		return false
	}

	// The limits of the workspace are read from its own plan.
	if syncer != nil {
		if err := syncer.SyncWorkspacePlan(ctx, workspaceID, string(trial.Plan), ""); err != nil {
			slog.ErrorContext(ctx, "billing: write the plan of a trial to its workspace", "id", workspaceID, "error", err)
		}
	}
	_ = store.RecordBillingEvent(ctx, &BillingEvent{
		WorkspaceID: workspaceID,
		EventType:   "trial_started",
		Detail:      fmt.Sprintf("%d-day %s trial activated", trial.Days, trial.Plan),
	})
	return true
}

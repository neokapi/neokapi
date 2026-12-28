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
	// EveryWorkspace gives a trial also to a workspace whose account had one
	// before, without credits. It is set while payment is closed (OpenPayment),
	// because nobody could subscribe such a workspace.
	EveryWorkspace bool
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

// StartTrial starts the trial of a workspace that an account has just created. An
// account has one trial with credits, in the first workspace that it creates, also
// when that one no longer exists. credited reports that it is this one. Every other
// workspace has no credits, and it has a trial only while payment is closed
// (Trial.EveryWorkspace). started is false for a workspace that got no trial.
//
// The trial needs no card and is not in Stripe. While payment is closed it has no
// end. Otherwise it ends at trial_ends_at, when the TrialSweeper takes the plan
// away and the workspace is read-only (ReadOnlyError).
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
	if userID != "" || trial.EveryWorkspace {
		ends := trial.ends(time.Now())
		var err error
		started, credited, err = store.StartTrial(ctx, userID, &Subscription{
			WorkspaceID: workspaceID,
			Plan:        trial.Plan,
			Status:      "trialing",
			SeatCount:   1,
			TrialEndsAt: &ends,
		}, FreeTrialGrantCredits, trial.EveryWorkspace)
		if err != nil {
			slog.ErrorContext(ctx, "billing: start the trial of a workspace", "id", workspaceID, "error", err)
			return false, false
		}
	}
	if !started {
		if _, err := store.GrantTrialCredits(ctx, workspaceID, 0); err != nil {
			slog.ErrorContext(ctx, "billing: start a workspace without credits", "id", workspaceID, "error", err)
		}
		return false, false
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
	return started, credited
}

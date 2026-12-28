package billing

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
)

// ParseWorkspacePlan reads BOWRAIN_WORKSPACE_PLAN, the plan of every workspace on
// a server that sells none. An empty value sets no plan: a workspace then has a
// trial or a subscription.
//
// Enterprise is the only plan for it, because the seats of Team come from a payment.
// For the same reason the setting cannot be used together with Stripe.
func ParseWorkspacePlan(value string, sells bool) (Plan, error) {
	switch plan := Plan(value); {
	case plan == "":
		return "", nil
	case plan != PlanEnterprise:
		return "", refusal.Newf("BOWRAIN_WORKSPACE_PLAN is %q, and it can only be %s. Without it, a workspace is in a trial, which has no end while the server takes no payment", value, PlanEnterprise)
	case sells:
		return "", refusal.New("BOWRAIN_WORKSPACE_PLAN is for a server without Stripe. Remove it, or remove STRIPE_SECRET_KEY")
	default:
		return plan, nil
	}
}

// GivePlan puts a new workspace on a plan without a payment. A failure is logged,
// and MoveWorkspacesToPlan does the same at the next start of the server.
func GivePlan(ctx context.Context, store BillingStore, workspaceID string, plan Plan, syncer WorkspacePlanSyncer) {
	err := store.UpsertSubscription(ctx, &Subscription{WorkspaceID: workspaceID, Plan: plan, Status: "active", SeatCount: 1})
	if err == nil && syncer != nil {
		err = syncer.SyncWorkspacePlan(ctx, workspaceID, string(plan), "")
	}
	if err != nil {
		slog.ErrorContext(ctx, "billing: give a workspace its plan", "id", workspaceID, "plan", plan, "error", err)
	}
}

// MoveWorkspacesToPlan puts every workspace without a subscription in Stripe on a
// plan, and returns how many it moved. A trial ends with it.
func (s *PgBillingStore) MoveWorkspacesToPlan(ctx context.Context, plan Plan) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`WITH moved AS (
			INSERT INTO subscriptions AS s
				(id, workspace_id, stripe_subscription_id, plan, status, seat_count,
				 current_period_start, current_period_end, created_at, updated_at)
			SELECT gen_random_uuid()::text, id, '', $1, 'active', 1, $2, $2, $3, $3 FROM workspaces
			ON CONFLICT (workspace_id) DO UPDATE
			   SET plan = $1, status = 'active', trial_ends_at = NULL, cancel_at = NULL, updated_at = $3
			 WHERE COALESCE(s.stripe_subscription_id, '') = ''
			   AND (s.plan <> $1 OR s.status <> 'active')
			RETURNING workspace_id
		 ), synced AS (
			UPDATE workspaces w SET plan = $1
			 WHERE w.plan <> $1 AND NOT EXISTS (
				SELECT 1 FROM subscriptions p
				 WHERE p.workspace_id = w.id AND COALESCE(p.stripe_subscription_id, '') <> '')
		 )
		 SELECT 1 FROM moved`, string(plan), time.Time{}, time.Now().UTC())
	if err != nil {
		return 0, fmt.Errorf("move the workspaces to the plan %s: %w", plan, err)
	}
	return res.RowsAffected()
}

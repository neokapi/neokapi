package server

import (
	"context"
	"log/slog"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// planSyncer builds the workspace plan-cache syncer. It lives in the auth package
// because the worker's trial sweeper syncs plans too, and the two must not drift.
func (s *Server) planSyncer() *auth.PlanSyncer {
	return auth.NewPlanSyncer(s.AuthStore)
}

// applyWorkspacePlan puts the workspaces of a server that sells no plans on the plan
// of its setting. Without that setting, and while payment is closed, it puts the
// workspaces without a plan into a trial.
func (s *Server) applyWorkspacePlan() error {
	store, ok := s.BillingStore.(*billing.PgBillingStore)
	if !ok {
		return nil
	}
	ctx := context.Background()
	if plan := s.Config.WorkspacePlan; plan != "" {
		moved, err := store.MoveWorkspacesToPlan(ctx, plan)
		if moved > 0 {
			slog.Info("the workspaces are on the plan of BOWRAIN_WORKSPACE_PLAN", "plan", plan, "moved", moved)
		}
		return err
	}
	if s.paymentOpen() {
		return nil
	}
	if s.PlatformConfig.Payment().Open {
		slog.Error("payment is open in the platform settings, but the server has no Stripe key, so nobody can subscribe and no workspace is read-only")
	}
	opened, err := store.OpenTrials(ctx, s.trial(), "")
	if err != nil {
		// The next request to such a workspace does it (ensureStartPlan).
		slog.Error("cannot put the workspaces without a plan into a trial", "error", err)
	}
	if opened > 0 {
		slog.Info("the workspaces without a plan are in a trial", "opened", opened)
	}
	return nil
}

// ownerEmailResolver resolves the workspace owner's email for billing notifications.
type ownerEmailResolver struct {
	authStore auth.AuthStore
}

func (r *ownerEmailResolver) GetOwnerEmail(ctx context.Context, workspaceID string) string {
	members, err := r.authStore.ListMembers(ctx, workspaceID)
	if err != nil {
		return ""
	}
	for _, m := range members {
		if m.Role == platauth.RoleOwner {
			u, err := r.authStore.GetUser(ctx, m.UserID)
			if err == nil {
				return u.Email
			}
		}
	}
	return ""
}

// billingGuardEvent returns a GuardEventFunc that fires PostHog events.
// Returns nil (no-op) when PostHog is not configured.
func (s *Server) billingGuardEvent() billing.GuardEventFunc {
	if s.PostHogClient == nil {
		return nil
	}
	return func(event string, workspaceID string, props map[string]any) {
		s.PostHogClient.CaptureEvent(workspaceID, event, props)
	}
}

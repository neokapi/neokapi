package server

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
)

// errCustomerExists rejects the sandbox for a workspace that has a customer in the
// account that sells. Its payments and its invoices would no longer be on its Billing
// page, and a subscription would go on without the workspace.
var errCustomerExists = refusal.New("the workspace is a customer in the Stripe account that sells. Create a new workspace for the test")

// HandleAdminSetStripeSandbox puts a workspace into the Stripe sandbox, or takes it out
// (billing.SetSandbox). A workspace that leaves the sandbox loses the plan that it paid
// for with a test card, and its customer in the sandbox is ended. Credits that it bought
// there stay.
//
// PUT /api/admin/workspaces/:id/stripe-sandbox
func (s *Server) HandleAdminSetStripeSandbox(c *echo.Context) error {
	store, err := s.paymentStore(c)
	if err != nil {
		return err
	}
	var req struct {
		Sandbox *bool `json:"sandbox"`
	}
	if err := c.Bind(&req); err != nil || req.Sandbox == nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "sandbox is required: true or false"})
	}
	ctx := c.Request().Context()
	wsID := c.Param("id")
	if _, err := s.AuthStore.GetWorkspace(ctx, wsID); err != nil {
		return notFoundOr(c, err, "workspace")
	}
	if *req.Sandbox {
		if s.sandboxAccount == nil {
			return apiErr(c, http.StatusConflict, "the server has no key for the Stripe sandbox")
		}
		if _, err := s.canSell(c, s.sandboxAccount); err != nil {
			return refusedOr(c, http.StatusConflict, err)
		}
	}

	unlock, err := store.LockBilling(ctx, wsID)
	if err != nil {
		return serverErr(c, err)
	}
	defer unlock()
	sub, err := s.billingRecord(ctx, wsID)
	if err != nil {
		return serverErr(c, err)
	}
	if inSandbox(sub) == *req.Sandbox {
		return c.JSON(http.StatusOK, map[string]bool{"sandbox": *req.Sandbox})
	}
	if sub != nil && sub.StripeCustomerID != "" {
		if *req.Sandbox {
			return refusedOr(c, http.StatusConflict, errCustomerExists)
		}
		// Without the key of the sandbox, what stays there takes no money.
		if s.sandboxAccount != nil {
			if err := s.sandboxAccount.client.EndCustomer(ctx, sub.StripeCustomerID); err != nil {
				return serverErr(c, err)
			}
		}
	}
	trial := billing.NewTrial(s.PlatformConfig.DefaultPlan(), s.PlatformConfig.TrialDays())
	if err := store.SetSandbox(ctx, wsID, *req.Sandbox, trial, time.Now()); err != nil {
		return serverErr(c, err)
	}
	if !*req.Sandbox && !s.paymentOpen() {
		// Nobody could subscribe a workspace without a plan, so it is in a trial again.
		if _, err := s.openTrial(ctx, wsID); err != nil {
			return serverErr(c, err)
		}
	}
	s.releaseWorkspaceBudgetHolds(ctx, wsID)

	adminEmail, _ := c.Get("admin_email").(string)
	detail := "Leaves the Stripe sandbox"
	if *req.Sandbox {
		detail = "Pays in the Stripe sandbox"
	}
	slog.WarnContext(ctx, "the Stripe account of a workspace was changed", "workspace", wsID, "sandbox", *req.Sandbox, "by", adminEmail)
	_ = store.RecordBillingEvent(ctx, &billing.BillingEvent{
		WorkspaceID: wsID,
		EventType:   "stripe_sandbox",
		Detail:      detail + ", set by " + adminEmail,
	})
	return c.JSON(http.StatusOK, map[string]bool{"sandbox": *req.Sandbox})
}

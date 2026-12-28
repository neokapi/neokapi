package billing

import (
	"context"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/observe"
)

// UsageHooks provides billing integration points for AI operations.
// All methods are safe to call on a nil receiver (no-op).
type UsageHooks struct {
	Store    BillingStore
	Stripe   *StripeClient
	Notifier *BillingNotifier
	// getOwnerEmail resolves workspace owner email for notifications.
	// Set by the server when wiring up hooks.
	GetOwnerEmail func(ctx context.Context, workspaceID string) string
	// Gate is the check whether a workspace may be changed. Optional; nil lets
	// all work go on.
	Gate *WriteGate
}

// ReadOnly returns a *ReadOnlyError when the workspace is read-only, for work that
// waited in a queue or runs for long. A plan that cannot be read is logged and lets
// the work go on.
func (h *UsageHooks) ReadOnly(ctx context.Context, workspaceID string) error {
	if h == nil {
		return nil
	}
	why, err := h.Gate.Check(ctx, workspaceID)
	if err != nil {
		slog.WarnContext(ctx, "cannot read whether a workspace is read-only", "workspace", workspaceID, "error", err)
		return nil
	}
	if why != nil {
		return why
	}
	return nil
}

// DeductTokens deducts token credits and reports to Stripe Meters.
// workspaceID is the billing workspace, tokens is the raw token count,
// op describes the operation (e.g. "ai_translation", "ai_flow_run"),
// and refID is a correlation ID (job ID, message ID, etc.).
func (h *UsageHooks) DeductTokens(ctx context.Context, workspaceID string, tokens int, op, refID string) {
	if h == nil || h.Store == nil {
		return
	}

	credits := TokensToCredits(tokens)
	if err := h.Store.DeductCredits(ctx, workspaceID, credits, op, refID); err != nil {
		slog.Info("billing: deduct credits for", "id", workspaceID, "error", err)
	}

	// Check credit thresholds for notifications.
	h.checkCreditThresholds(ctx, workspaceID)

	h.reportMeter(ctx, workspaceID, "ai_token_usage", int64(tokens), op, refID)
}

// OpAutomationRun is the ledger operation of an automation step's run time.
const OpAutomationRun = "automation_run"

// DeductContainerTime deducts the credits of an automation step's run time and
// reports it to Stripe.
func (h *UsageHooks) DeductContainerTime(ctx context.Context, workspaceID string, duration time.Duration, refID string) {
	if h == nil || h.Store == nil {
		return
	}

	credits := ContainerTimeCredits(duration)
	if err := h.Store.DeductCredits(ctx, workspaceID, credits, OpAutomationRun, refID); err != nil {
		slog.Info("billing: deduct container credits for", "id", workspaceID, "error", err)
	}

	h.reportMeter(ctx, workspaceID, "container_time_usage", int64(duration.Seconds()), OpAutomationRun, refID)
}

// checkCreditThresholds sends notifications when credits cross warning/exhaustion
// thresholds. Exhaustion is judged on the FULL spendable balance (plan + trial
// + purchased) via CheckCredits — not the plan-only allocation — so a workspace
// that just bought a top-up pack is not wrongly told it is out of credits when
// only the monthly plan bucket is depleted (Epic 004). The 80%-used warning
// still tracks the monthly plan allowance, which is what resets and what an
// upgrade affects (Free workspaces have no plan allocation, so they get no
// 80% warning — only the exhaustion notice).
func (h *UsageHooks) checkCreditThresholds(ctx context.Context, workspaceID string) {
	if h.Notifier == nil || h.GetOwnerEmail == nil {
		return
	}

	email := h.GetOwnerEmail(ctx, workspaceID)
	if email == "" {
		return
	}

	// Exhaustion: the true spendable balance across both buckets.
	if spendable, err := h.Store.CheckCredits(ctx, workspaceID); err == nil && spendable <= 0 {
		h.Notifier.NotifyCreditsExhausted(ctx, email, workspaceID)
		return
	}

	// Warning: 80% of the monthly plan allowance consumed.
	alloc, err := h.Store.GetCurrentAllocation(ctx, workspaceID)
	if err != nil || alloc == nil || alloc.CreditsTotal == 0 {
		return
	}
	if usagePct := float64(alloc.CreditsUsed) / float64(alloc.CreditsTotal); usagePct >= 0.8 {
		h.Notifier.NotifyCreditsWarning(ctx, email, workspaceID, alloc.CreditsUsed, alloc.CreditsTotal)
	}
}

// reportMeter fires a Stripe meter event asynchronously. refID is the
// correlation id used to derive the deterministic idempotency key (Epic 004).
func (h *UsageHooks) reportMeter(ctx context.Context, workspaceID, eventName string, value int64, op, refID string) {
	if h.Stripe == nil {
		return
	}

	// Look up Stripe customer ID from subscription. Detached from the request
	// context: this gates a fire-and-forget meter event, so a client
	// disconnect mid-request must not drop the billing lookup.
	sub, err := h.Store.GetSubscription(context.WithoutCancel(ctx), workspaceID)
	if err != nil || sub == nil || sub.StripeCustomerID == "" {
		return
	}

	// Fire-and-forget: detach from the caller's cancellation (the meter event
	// outlives this call) but keep its trace/values.
	ctx = context.WithoutCancel(ctx)
	go func() {
		_ = observe.Contain(ctx, "billing meter report", func() error {
			h.Stripe.ReportMeterEvent(ctx, sub.StripeCustomerID, eventName, value, map[string]string{
				"workspace_id":   workspaceID,
				"operation_type": op,
				"reference_id":   refID,
			})
			return nil
		})
	}()
}

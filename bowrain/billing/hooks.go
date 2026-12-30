package billing

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/observe"
)

// UsageHooks provides billing integration points for AI operations.
// All methods are safe to call on a nil receiver (no-op).
type UsageHooks struct {
	Store  BillingStore
	Stripe *StripeClient
	// SandboxStripe is for the workspaces that pay in the Stripe sandbox. Optional.
	SandboxStripe *StripeClient
	Notifier      *BillingNotifier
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

// checkCreditThresholds sends the owner an email when most credits of the plan are
// used, and one when none are left. Each is sent once in a period (creditOccasion).
//
// "None left" is the whole balance from CheckCredits (plan, trial and purchased), so
// a workspace whose plan credits are used up and that has bought more is not told
// that its AI work is paused. "Most used" is about the credits that come again, and the
// email has their date. A trial has none, and after a cancellation or while a payment
// is due there is no date, so those owners get the second email only.
func (h *UsageHooks) checkCreditThresholds(ctx context.Context, workspaceID string) {
	if h.Notifier == nil {
		return
	}

	spendable, balanceErr := h.Store.CheckCredits(ctx, workspaceID)
	alloc, err := h.Store.GetCurrentAllocation(ctx, workspaceID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return // the period of the email is not known
	}
	if err != nil {
		alloc = nil
	}
	empty := balanceErr == nil && spendable <= 0
	if !empty && (alloc == nil || alloc.CreditsTotal == 0 || float64(alloc.CreditsUsed)/float64(alloc.CreditsTotal) < creditsLowShare) {
		return
	}
	sub, err := h.Store.GetSubscription(ctx, workspaceID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err != nil {
		sub = nil
	}
	if !creditEmailsFor(sub) {
		return
	}
	if empty {
		h.Notifier.NotifyCreditsUsedUp(ctx, workspaceID, alloc)
		return
	}
	if next := CreditDatesOf(sub, alloc, time.Now()).Next; next != nil {
		h.Notifier.NotifyCreditsLow(ctx, workspaceID, alloc, *next)
	}
}

// creditEmailsFor returns whether the owner gets emails about credits. After the end of a
// subscription, or a withdrawal from it, there are none to use, and the owner has another
// email about that. creditEmailsDueQuery has the same rule in SQL.
func creditEmailsFor(sub *Subscription) bool {
	return ReadOnlyReasonOf(sub) != ReadOnlySubscriptionEnded
}

// reportMeter fires a Stripe meter event asynchronously. refID is the
// correlation id used to derive the deterministic idempotency key (Epic 004).
func (h *UsageHooks) reportMeter(ctx context.Context, workspaceID, eventName string, value int64, op, refID string) {
	if h.Stripe == nil && h.SandboxStripe == nil {
		return
	}

	// Look up Stripe customer ID from subscription. Detached from the request
	// context: this gates a fire-and-forget meter event, so a client
	// disconnect mid-request must not drop the billing lookup.
	sub, err := h.Store.GetSubscription(context.WithoutCancel(ctx), workspaceID)
	if err != nil || sub == nil || sub.StripeCustomerID == "" {
		return
	}
	account := h.Stripe
	if sub.Sandbox {
		account = h.SandboxStripe
	}
	if account == nil {
		return
	}

	// Fire-and-forget: detach from the caller's cancellation (the meter event
	// outlives this call) but keep its trace/values.
	ctx = context.WithoutCancel(ctx)
	go func() {
		_ = observe.Contain(ctx, "billing meter report", func() error {
			account.ReportMeterEvent(ctx, sub.StripeCustomerID, eventName, value, map[string]string{
				"workspace_id":   workspaceID,
				"operation_type": op,
				"reference_id":   refID,
			})
			return nil
		})
	}()
}

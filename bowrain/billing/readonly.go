package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/stripe/stripe-go/v87"

	"github.com/neokapi/neokapi/bowrain/apierror"
	"github.com/neokapi/neokapi/bowrain/resilience"
)

// ReadOnlyReason is why a workspace is read-only.
type ReadOnlyReason string

const (
	// ReadOnlyTrialOffered is a workspace whose trial starts when its owner enters a
	// card (OfferTrial).
	ReadOnlyTrialOffered ReadOnlyReason = "trial_offered"
	// ReadOnlyTrialEnded is a workspace whose trial is over.
	ReadOnlyTrialEnded ReadOnlyReason = "trial_ended"
	// ReadOnlySubscriptionEnded is a workspace whose subscription was canceled and
	// has reached its end.
	ReadOnlySubscriptionEnded ReadOnlyReason = "subscription_ended"
	// ReadOnlyPaymentFailed is a workspace whose subscription is unpaid after the
	// last try of Stripe. While Stripe tries again, the workspace has its plan.
	ReadOnlyPaymentFailed ReadOnlyReason = "payment_failed"
	// ReadOnlyNoSubscription is a further workspace of an account that had its
	// trial, and one whose plan was taken away.
	ReadOnlyNoSubscription ReadOnlyReason = "no_subscription"
)

// ReadOnlyError is the answer to a write in a workspace that is read-only. Its text
// is the sentence for the person.
type ReadOnlyError struct{ Reason ReadOnlyReason }

// Error implements error.
func (e *ReadOnlyError) Error() string {
	return apierror.MessageFor(apierror.CodeWorkspaceReadOnly, e.Details())
}

// Is matches resilience.ErrReadOnly, so a job that stops with this error is not
// counted as a failure of the server.
func (e *ReadOnlyError) Is(target error) bool { return target == resilience.ErrReadOnly }

// Details is what the answer of an API has beside the code and the sentence.
func (e *ReadOnlyError) Details() map[string]any { return map[string]any{"reason": string(e.Reason)} }

// ReadOnlyReasonOf returns the reason for a workspace without a plan. sub is its
// billing record, and nil when it has none.
func ReadOnlyReasonOf(sub *Subscription) ReadOnlyReason {
	switch {
	case sub == nil:
		return ReadOnlyNoSubscription
	case sub.Status == StatusTrialOffered:
		return ReadOnlyTrialOffered
	case sub.Status == string(stripe.SubscriptionStatusCanceled):
		return ReadOnlySubscriptionEnded
	case sub.StripeSubscriptionID != "":
		return ReadOnlyPaymentFailed
	case sub.TrialEndsAt != nil:
		return ReadOnlyTrialEnded
	default:
		return ReadOnlyNoSubscription
	}
}

// WriteGate is the one check whether a workspace may be changed. The API, the agent
// tools, the webhooks, the automations and the workers all use it.
//
// A workspace is read-only when payment is open and the workspace has no plan. Its
// plan is `free` then: before its trial starts, after the end of a trial or of a
// subscription, and from the start for a workspace whose account had its trial
// before. Everybody who could read it still can, and nothing in it is deleted. A
// workspace in the Stripe sandbox can subscribe while payment is closed, so it is
// read-only without a plan then too.
type WriteGate struct {
	// PaymentOpen reports whether the server sells its plans to everybody.
	PaymentOpen func() bool
	// Store reads the plan of a workspace and the reason.
	Store WriteGateStore
}

// WriteGateStore is what the gate reads.
type WriteGateStore interface {
	GetSubscription(ctx context.Context, workspaceID string) (*Subscription, error)
	WorkspacePlan(ctx context.Context, workspaceID string) (Plan, error)
}

// CheckPlan returns the ReadOnlyError of a workspace with this plan, or nil when the
// workspace may be changed. An empty plan is a server without billing.
func (g *WriteGate) CheckPlan(ctx context.Context, workspaceID string, plan Plan) *ReadOnlyError {
	if g == nil || plan != PlanNone || g.PaymentOpen == nil {
		return nil
	}
	sub, err := g.Store.GetSubscription(ctx, workspaceID)
	if err != nil {
		// The plan is what makes the workspace read-only. Without the record, only
		// the first sentence of the answer is less exact.
		sub = nil
	}
	if !g.PaymentOpen() && (sub == nil || !sub.Sandbox) {
		return nil
	}
	return &ReadOnlyError{Reason: ReadOnlyReasonOf(sub)}
}

// Check is CheckPlan for a caller that has not read the plan, such as a worker. An
// error is a read that failed. A workspace that does not exist is not read-only.
func (g *WriteGate) Check(ctx context.Context, workspaceID string) (*ReadOnlyError, error) {
	if g == nil || workspaceID == "" || g.PaymentOpen == nil {
		return nil, nil
	}
	plan, err := g.Store.WorkspacePlan(ctx, workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the plan of the workspace: %w", err)
	}
	return g.CheckPlan(ctx, workspaceID, plan), nil
}

// WorkspacePlan returns the plan of a workspace, as the checks of a request read it.
func (s *PgBillingStore) WorkspacePlan(ctx context.Context, workspaceID string) (Plan, error) {
	var plan string
	err := s.db.QueryRowContext(ctx, `SELECT plan FROM workspaces WHERE id = $1`, workspaceID).Scan(&plan)
	return Plan(plan), err
}

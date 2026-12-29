package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/bowrain/service"
)

// billingOpFlowRun is the credit-ledger operation a flow run's AI settles
// under. The ledger's operation values are persisted and read back by the
// billing view, so this one names the work rather than reusing the
// translation label a run whose steps reviewed and checked would make a lie
// of.
const billingOpFlowRun = "ai_flow_run"

// errAIQuotaExceeded ends a run whose workspace has passed the monthly token
// ceiling. That ceiling is the internal abuse cap (jobs.QuotaStore), separate
// from the credit balance a customer sees and spends.
var errAIQuotaExceeded = refusal.New("the workspace has reached its AI limit for this month")

// How long a flow, and the direct translation of a file, wait while other work has
// reserved the credits they need. A flow has a share of the memory for flows
// meanwhile, and a person waits for the direct translation.
const (
	flowCreditsWait   = time.Minute
	directCreditsWait = 10 * time.Second
)

// flowAIAccountant meters what a platform run spends on the hosted AI key,
// through the two ledgers every other AI path on the server writes to: the
// ai_usage abuse cap, which must see every call, and the credit ledger, which
// is what a customer spends.
//
// A run's steps are granted the platform provider unless a step names a
// provider or a key of its own. Both kinds are recorded against the cap; only
// the platform-keyed part deducts credits.
type flowAIAccountant struct {
	srv *Server
	// operation is the credit-ledger operation, billingOpFlowRun when it is empty.
	operation string
	// wait is how long Reserve waits for other work, flowCreditsWait when it is zero.
	wait time.Duration
}

// directTranslationAccountant meters the direct translation of a file.
func directTranslationAccountant(s *Server) flowAIAccountant {
	return flowAIAccountant{srv: s, operation: "ai_translation", wait: directCreditsWait}
}

// Reserve reserves the credits of one part of a run (billing.UsageHooks.ReserveWork),
// for a workspace that Admit lets spend.
func (a flowAIAccountant) Reserve(ctx context.Context, workspaceID, holder string, tokens int) (service.AIReservation, error) {
	if err := a.Admit(ctx, workspaceID, service.SpendPlatformKey); err != nil {
		return service.AIReservation{}, err
	}
	credits, err := a.srv.BillingHooks.ReserveWork(ctx, workspaceID, holder, tokens, cmp.Or(a.wait, flowCreditsWait))
	if errors.Is(err, resilience.ErrNeedsCredits) {
		return service.AIReservation{}, service.ErrOutOfCredits
	}
	if err != nil {
		return service.AIReservation{}, err
	}
	return service.AIReservation{MayUse: billing.CreditsToTokens(credits.MayUse()), Release: credits.Release}, nil
}

// Admit refuses a run whose workspace has nothing left to spend, before the
// first model-backed step is built. Reserve does the same for each part of a run.
//
// It degrades to allowing wherever the answer is unknown: a self-hosted
// instance with no billing store, a workspace with no allocation yet, an
// unreadable balance.
//
// A step on the workspace's own key burns no credits, so only the abuse cap
// answers for it. The cap applies to both, which is the whole point of a
// ceiling that bounds runaway usage.
func (a flowAIAccountant) Admit(ctx context.Context, workspaceID string, source service.SpendSource) error {
	if source == service.SpendPlatformKey && a.srv.insufficientPlatformCredits(ctx, workspaceID, "platform") {
		return service.ErrOutOfCredits
	}
	if a.srv.QuotaStore == nil || workspaceID == "" {
		return nil
	}
	remaining, err := a.srv.QuotaStore.CheckQuota(ctx, workspaceID)
	if err != nil {
		slog.WarnContext(ctx, "flow run: quota check failed", "workspace", workspaceID, "error", err)
		return nil
	}
	if remaining <= 0 {
		return fmt.Errorf("workspace %s: %w", a.srv.workspaceSlug(ctx, "", workspaceID), errAIQuotaExceeded)
	}
	return nil
}

// lacksCredits reports whether err says that AI work cannot start or go on because of
// the credits of the workspace or its monthly limit. Each of these is a refusal.
func lacksCredits(err error) bool {
	_, tooFew := errors.AsType[*billing.TooFewCreditsError](err)
	return tooFew || errors.Is(err, billing.ErrCreditsInUse) || errors.Is(err, service.ErrOutOfCredits) || errors.Is(err, errAIQuotaExceeded)
}

// Record writes one usage row per operation and model for a part of a run, then
// deducts the platform-keyed part of it once.
//
// Recording is fail-open by policy, the way the worker's is: the tokens are
// already spent by the time this runs, so a meter that is down must not also
// cost the customer the run. The discarded record is still logged and counted,
// because it is the only trace that spend leaves.
func (a flowAIAccountant) Record(ctx context.Context, spend service.AISpend) {
	if spend.WorkspaceID == "" || spend.Total.TotalTokens() <= 0 {
		return
	}
	if a.srv.QuotaStore != nil {
		for _, op := range spend.ByOperation {
			if err := a.srv.QuotaStore.RecordUsage(ctx, jobs.AIUsageRecord{
				WorkspaceID:     spend.WorkspaceID,
				ProjectID:       spend.ProjectID,
				JobID:           spend.RunID,
				Model:           op.Model,
				Operation:       op.Operation,
				PromptTokens:    op.Usage.InputTokens,
				OutputTokens:    op.Usage.OutputTokens,
				TotalTokens:     op.Usage.TotalTokens(),
				ReasoningTokens: op.Usage.ReasoningTokens,
				NoCredits:       op.Source != service.SpendPlatformKey,
			}); err != nil {
				observe.MeteringDiscarded(ctx, observe.MeterAITokens, float64(op.Usage.TotalTokens()), err,
					"operation", op.Operation, "run_id", spend.RunID,
					"workspace", spend.WorkspaceID, "model", op.Model)
			}
		}
	}
	// A step on the workspace's own key recorded its usage above and burns no
	// credits (Epic 004), so only the platform-keyed part is deducted.
	if spend.Billable.TotalTokens() > 0 {
		a.srv.BillingHooks.DeductTokens(ctx, spend.WorkspaceID, spend.Billable.TotalTokens(),
			cmp.Or(a.operation, billingOpFlowRun), spend.ReferenceID)
	}
}

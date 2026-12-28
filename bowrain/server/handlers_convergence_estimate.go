package server

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
)

// This file is the server-computed pre-flight ESTIMATE (roadmap epic 019, theme
// B): the source-readiness-first, provider-free preview the Run-now dialog and
// `kapi up` show before starting a run. It answers "what would a run do and
// cost" without starting one: source readiness (settle first), then the
// per-locale content memory/AI split and credit cost for the ready source, then the
// workspace balance and how much of the AI work it covers.

// convergenceEstimateView is the REST shape of a convergence estimate. It wraps
// the provider-free jobs.ConvergenceEstimate with the workspace balance so the
// consent surface can sequence source-readiness → credits in one round trip.
type convergenceEstimateView struct {
	// Source is the source-first readiness split (ready vs. held on the gate),
	// shown first: "M of K blocks ready; N held, settle first".
	Source jobs.SourceReadiness `json:"source"`
	// Locales is the per-locale translation work over the READY source (pending,
	// content memory-recyclable, paid-AI, ~tokens).
	Locales []jobs.EstimateLocaleWork `json:"locales"`
	// Totals rolls the per-locale work up across locales.
	Totals jobs.EstimateTotals `json:"totals"`
	// Credits is the credit/$ estimate for the AI remainder plus the workspace
	// balance and coverage. Nil when a run spends no credits (the workspace drafts
	// with its own provider, or the stream drafts nothing), and when billing is
	// not configured (self-hosted).
	Credits *convergenceCreditsView `json:"credits,omitempty"`
	// OwnAI is true when the workspace drafts with an AI provider of its own, so
	// that a run spends no credits. It is false for a stream that drafts nothing.
	OwnAI bool `json:"own_ai,omitempty"`
	// Note documents the estimation basis for agents reading the JSON.
	Note string `json:"note"`
	// CountedAt is when the counts were taken. It is absent before the first
	// count of a stream has ended, and the counts are then zero.
	CountedAt time.Time `json:"counted_at,omitzero"`
	// Counting is true while the server counts again, because something changed
	// since CountedAt. A later request gets the new counts.
	Counting bool `json:"counting,omitempty"`
	// Outdated is true when something changed since CountedAt and the server
	// waits a while before it counts again.
	Outdated bool `json:"outdated,omitempty"`
}

// convergenceCreditsView is the credit/$ side of the estimate: what the AI
// remainder costs (1 token ≈ 1 credit), the workspace's spendable balance, and
// whether that balance covers the whole AI remainder (and if not, how much).
type convergenceCreditsView struct {
	// EstimatedCredits is the credits the AI remainder would spend (≈ tokens).
	EstimatedCredits int64 `json:"estimated_credits"`
	// EstimatedUSD is what the credits cost at the price of a credit pack. The
	// credits of a plan cost less.
	EstimatedUSD float64 `json:"estimated_usd"`
	// Balance is the workspace's spendable credit balance (plan + purchased). It
	// is below zero when the workspace used more than it had.
	Balance int64 `json:"balance"`
	// Unlimited is true for a workspace without a credit limit. Its balance is a
	// number for the ledger, so a client shows neither the balance nor a price.
	Unlimited bool `json:"unlimited,omitempty"`
	// CoversAllAI is true when the balance covers the entire AI remainder.
	CoversAllAI bool `json:"covers_all_ai"`
	// CoversAIUnits is roughly how many of the AI units the balance covers when
	// it does NOT cover them all (0 when it covers all, when the estimate is
	// zero-cost, or when no credits are left). It scales AI units by the
	// balance/estimate ratio.
	CoversAIUnits int `json:"covers_ai_units"`
}

// buildConvergenceEstimate assembles the provider-free estimate for a run of
// one stream of a project: source readiness + per-locale work (via
// jobs.EstimateConvergence, reusing the run's recycle split) + the workspace
// credit balance. It is read-only and starts no run. The counts are the current
// ones: it counts when the kept ones do not hold (streamEstimates).
func (o *convergenceOrchestrator) buildConvergenceEstimate(ctx context.Context, proj *platstore.Project, stream string) (convergenceEstimateView, error) {
	counted, err := o.estimates.current(ctx, proj, stream)
	if err != nil {
		return convergenceEstimateView{}, err
	}
	return o.estimateView(ctx, proj, stream, counted)
}

// estimateView is the estimate with counted for its counts. The provider, the
// price and the balance are read for each request.
func (o *convergenceOrchestrator) estimateView(ctx context.Context, proj *platstore.Project, stream string, counted countedEstimate) (convergenceEstimateView, error) {
	s := o.server
	// A stream that drafts nothing calls no provider.
	draftsNothing, err := jobs.DraftsNothing(ctx, s.ContentStore, proj.ID, runStream(stream))
	if err != nil {
		return convergenceEstimateView{}, fmt.Errorf("read the stream: %w", err)
	}
	est := counted.ConvergenceEstimate
	if draftsNothing {
		est = est.WithoutAI()
	}

	view := convergenceEstimateView{
		Source:    est.Source,
		Locales:   est.Locales,
		Totals:    est.Totals,
		Note:      est.Note,
		CountedAt: counted.at,
		Counting:  counted.counting,
		Outdated:  counted.outdated,
	}
	if counted.at.IsZero() {
		return view, nil
	}
	if !draftsNothing {
		provider := s.jobProvider(ctx, proj)
		view.OwnAI = provider.Source == jobs.ProviderSourceBYO
		if provider.SpendsCredits() {
			view.Credits = o.creditsEstimate(ctx, proj, est)
		}
	}
	return view, nil
}

// creditsEstimate prices the AI remainder and reads the workspace balance. It
// returns nil when billing is not configured (self-hosted deployments), so the
// consent surface simply omits the credit line rather than showing a $0 cost.
func (o *convergenceOrchestrator) creditsEstimate(ctx context.Context, proj *platstore.Project, est jobs.ConvergenceEstimate) *convergenceCreditsView {
	s := o.server
	if s.BillingStore == nil || proj.WorkspaceID == "" {
		return nil
	}
	credits := billing.TokensToCredits(est.Totals.TokenEstimate)
	view := &convergenceCreditsView{
		EstimatedCredits: credits,
		EstimatedUSD:     billing.CreditPackDollars(credits),
	}
	balance, err := s.BillingStore.CheckCredits(ctx, proj.WorkspaceID)
	if err != nil {
		// No allocation signal (never provisioned): treat as zero spendable so the
		// consent surface shows "0 covered" rather than hiding the credit line.
		balance = 0
	}
	view.Balance = balance
	view.Unlimited = billing.IsUnlimited(balance)
	switch {
	case credits == 0:
		view.CoversAllAI = true // nothing to pay for
	case balance >= credits:
		view.CoversAllAI = true
	default:
		// Scale AI units by the fraction of the estimate the balance covers, so
		// "your balance covers ~N of the AI units" is legible even when it can't
		// cover them all.
		if credits > 0 && est.Totals.ViaAI > 0 {
			view.CoversAIUnits = int(float64(est.Totals.ViaAI) * float64(max(balance, 0)) / float64(credits))
		}
	}
	return view
}

// trackEstimateComputed emits convergence_estimate_computed for a pre-flight
// the server just computed, whichever surface asked: the web run-now dialog,
// `kapi up`'s confirm, or any API client. The web-only client event
// (convergence_estimate_viewed) samples dialog impressions and therefore misses
// every CLI pre-flight; this one is the unbiased population, discriminated by
// the mandatory `surface` property ("server" vs. "web-app").
//
// It carries the bucketed magnitude of the work a run would do (how many
// credits the AI remainder would cost, how many units are left for AI after
// recycling, and the content memory's share) and the cold-start cohort
// marker, which together size the one-time new-workspace grant
// (billing.FreeTrialGrantCredits): "how large must the grant be to cover N% of
// first projects?". Bucketed only: never an exact credit amount, token count,
// locale work list, or any content.
func (s *Server) trackEstimateComputed(ctx context.Context, proj *platstore.Project, view convergenceEstimateView) {
	if s.PostHogClient == nil || proj == nil {
		return
	}
	firstRun := s.isFirstConvergenceRun(ctx, proj.WorkspaceID, proj.ID, time.Now().UTC(), "")
	s.trackEvent(convergenceDistinctID(proj.WorkspaceID, proj.ID),
		analytics.EventConvergenceEstimateComputed, estimateComputedProps(proj, view, firstRun))
}

// estimateComputedProps builds the convergence_estimate_computed payload. Split
// out of the capture so the taxonomy (every magnitude bucketed, nothing
// carrying content) is directly testable.
func estimateComputedProps(proj *platstore.Project, view convergenceEstimateView, firstRun bool) map[string]any {
	props := analytics.Props(proj.WorkspaceID, proj.ID)
	props[analytics.PropSourceHeld] = view.Source.Held > 0
	// Demand is priced from the token estimate, so it is reported even where
	// billing is not configured (self-hosted) and no credits section exists.
	props[analytics.PropEstimatedCreditsBucket] =
		analytics.CreditBucket(billing.TokensToCredits(view.Totals.TokenEstimate))
	props[analytics.PropAIUnitsBucket] = analytics.CountBucket(view.Totals.ViaAI)
	props[analytics.PropMemoryLeveragePctBucket] =
		analytics.SharePercentBucket(view.Totals.ViaMemory, view.Totals.ViaMemory+view.Totals.ViaAI)
	if view.Credits != nil {
		props[analytics.PropCoversAllAI] = view.Credits.CoversAllAI
	}
	props[analytics.PropFirstRun] = firstRun
	return props
}

// HandleConvergenceEstimate returns the provider-free pre-flight estimate for a
// convergence run of the stream ?stream= names (main when it names none, as
// for a started run): source readiness first, then the per-locale content
// memory/AI split and credit cost for the ready source, then the workspace
// balance. It starts no run and calls no AI provider.
//
// The response has current counts, and waits for them where the server has to
// count. With ?wait=false it has the latest counts at once, marked as counting
// or outdated where something changed since, and is a 202 when there are none
// yet.
// GET /…/projects/:id/convergence/estimate?stream=&wait=
func (s *Server) HandleConvergenceEstimate(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.convergence == nil || s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "convergence not configured"})
	}
	proj, err := s.requestProject(c)
	if err != nil {
		return err
	}
	ctx, stream := c.Request().Context(), c.QueryParam("stream")
	counts := s.convergence.estimates.current
	if c.QueryParam("wait") == "false" {
		counts = s.convergence.estimates.latest
	}
	counted, err := counts(ctx, proj, stream)
	if err != nil {
		return serverErr(c, err)
	}
	view, err := s.convergence.estimateView(ctx, proj, stream, counted)
	if err != nil {
		return serverErr(c, err)
	}
	if view.Counting {
		// The request that gets the new counts is the one that is recorded.
		status := http.StatusOK
		if view.CountedAt.IsZero() {
			status = http.StatusAccepted
		}
		return c.JSON(status, view)
	}
	s.trackEstimateComputed(ctx, proj, view)
	return c.JSON(http.StatusOK, view)
}

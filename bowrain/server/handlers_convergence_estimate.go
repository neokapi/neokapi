package server

import (
	"context"
	"fmt"
	"log/slog"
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
	// Stale is true when something changed since CountedAt.
	Stale bool `json:"stale,omitempty"`
	// Counting is true while the server counts the stream. A later request gets
	// the new counts.
	Counting bool `json:"counting,omitempty"`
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
	// Purchasable is true when the owner can buy credits.
	Purchasable bool `json:"purchasable"`
}

// buildConvergenceEstimate assembles the provider-free estimate for a run of
// one stream of a project: source readiness + per-locale work (via
// jobs.EstimateConvergence, reusing the run's recycle split) + the workspace
// credit balance. It is read-only and starts no run. The counts are the current
// ones: it counts when the stored ones are stale (streamEstimates.current).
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
		Stale:     counted.stale,
		Counting:  counted.counting,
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
	sub, err := s.billingRecord(ctx, proj.WorkspaceID)
	if err != nil {
		slog.WarnContext(ctx, "cannot read how a workspace pays", "workspace", proj.WorkspaceID, "error", err)
	}
	view := &convergenceCreditsView{
		EstimatedCredits: credits,
		EstimatedUSD:     billing.CreditPackDollars(credits),
		Purchasable:      err == nil && s.sellsCredits(ctx, sub),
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
// count. With ?wait=false it has the stored counts at once: with stale where
// something changed since, and without counted_at when there are none yet. It
// writes nothing. HandleCountConvergenceEstimate starts a count.
// GET /…/projects/:id/convergence/estimate?stream=&wait=
func (s *Server) HandleConvergenceEstimate(c *echo.Context) error {
	proj, stream, err := s.estimateRequest(c)
	if err != nil {
		return err
	}
	ctx, counts := c.Request().Context(), s.convergence.estimates.current
	if c.QueryParam("wait") == "false" {
		counts = s.convergence.estimates.stored
	}
	counted, err := counts(ctx, proj, stream)
	if err != nil {
		return serverErr(c, err)
	}
	view, err := s.convergence.estimateView(ctx, proj, stream, counted)
	if err != nil {
		return serverErr(c, err)
	}
	if counted.isCurrent() {
		// Of the requests that wait for a count, the one that gets the new
		// counts is the one that is recorded.
		s.trackEstimateComputed(ctx, proj, view)
	}
	return c.JSON(http.StatusOK, view)
}

// HandleCountConvergenceEstimate starts a count of the stream ?stream= names,
// for the estimate of its next run, and returns what ?wait=false returns. The
// counts are stored for everybody. It is a 202 while the server counts, and a
// 200 when the stored counts are current.
//
// It changes no content, so it takes the permission of the estimate itself.
// POST /…/projects/:id/convergence/estimate?stream=
func (s *Server) HandleCountConvergenceEstimate(c *echo.Context) error {
	proj, stream, err := s.estimateRequest(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	counted, err := s.convergence.estimates.begin(ctx, proj, stream)
	if err != nil {
		return serverErr(c, err)
	}
	view, err := s.convergence.estimateView(ctx, proj, stream, counted)
	if err != nil {
		return serverErr(c, err)
	}
	if view.Counting {
		return c.JSON(http.StatusAccepted, view)
	}
	return c.JSON(http.StatusOK, view)
}

// estimateRequest checks a request about the estimate of a stream, and returns
// the project and the stream.
func (s *Server) estimateRequest(c *echo.Context) (*platstore.Project, string, error) {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return nil, "", err
	}
	if s.convergence == nil || s.ContentStore == nil {
		return nil, "", answered(c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "convergence not configured"}))
	}
	proj, err := s.requestProject(c)
	return proj, c.QueryParam("stream"), err
}

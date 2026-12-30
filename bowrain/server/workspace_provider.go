package server

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// platformJobModel is the model a platform translation job requests when the
// project names none. The platform provider's own default model wins over it
// whenever ctrl sets one (jobs.PlatformProviderConfig.Build).
const platformJobModel = "gpt-4o-mini"

// workspaceProviderConfig returns the AI provider config a workspace has saved
// for its own key, when it has one. A workspace may save several; the one in
// use is the most recently updated (bstore.ProviderConfigStore.Latest), so
// saving or editing a config makes it the active one. The returned config
// carries no API key: the worker resolves the key by id at job time.
//
// ok is false with a nil error only when the workspace saved none. A lookup
// that fails is a *jobs.ProviderUnreadError. The caller must not run the work
// on the platform then, because the workspace may have a key of its own.
func (s *Server) workspaceProviderConfig(ctx context.Context, workspaceID string) (cfg bstore.ProviderConfig, ok bool, err error) {
	if workspaceID == "" {
		return bstore.ProviderConfig{}, false, nil
	}
	lookup := s.latestProviderConfig
	if lookup == nil {
		if s.ProviderStore == nil {
			return bstore.ProviderConfig{}, false, nil
		}
		lookup = s.ProviderStore.Latest
	}
	cfg, err = lookup(ctx, workspaceID)
	switch {
	case errors.Is(err, bstore.ErrProviderConfigNotFound):
		return bstore.ProviderConfig{}, false, nil
	case err != nil:
		slog.WarnContext(ctx, "workspace provider config lookup failed", "workspace_id", workspaceID, "error", err)
		return bstore.ProviderConfig{}, false, &jobs.ProviderUnreadError{Err: err}
	}
	return cfg, true, nil
}

// draftProvider picks the provider config id and model of a drafting job that
// names no provider. A workspace with a saved provider config gets that config
// and jobs.BYOModel. Otherwise the job runs on "platform" with platformModel.
//
// When the saved config cannot be read, the job gets
// jobs.WorkspaceProviderConfig: the worker reads it again before the job
// drafts, and stops the job with the reason after its last attempt.
func (s *Server) draftProvider(ctx context.Context, workspaceID, platformModel string) (providerConfigID, model string) {
	cfg, own, err := s.workspaceProviderConfig(ctx, workspaceID)
	switch {
	case err != nil:
		return jobs.WorkspaceProviderConfig, platformModel
	case own:
		return cfg.ID, jobs.BYOModel(cfg)
	}
	return "platform", platformModel
}

// translationJobProvider is draftProvider for the translation jobs automation
// and convergence create for a project. On the platform they use the project's
// ai_model property, or platformJobModel.
func (s *Server) translationJobProvider(ctx context.Context, proj *store.Project) (providerConfigID, model string) {
	model = platformJobModel
	if proj.Properties != nil && proj.Properties["ai_model"] != "" {
		model = proj.Properties["ai_model"]
	}
	return s.draftProvider(ctx, proj.WorkspaceID, model)
}

// projectAIMetered reports whether the AI jobs a project starts (drafting and
// extraction) run on a provider whose calls count against the workspace's AI
// quota (aiprovider.IsMetered): the workspace's own provider config when it
// has one, and the platform provider otherwise. A provider that costs nothing
// is neither counted nor refused, so the quota gates ask this first. Whatever
// cannot be read answers yes.
func (s *Server) projectAIMetered(ctx context.Context, proj *store.Project) bool {
	return s.jobProvider(ctx, proj).Metered()
}

// jobProvider returns the provider the AI jobs a project starts run on, without
// a client to call it: the workspace's own provider config when it has one, and
// the platform provider otherwise. A provider that cannot be read counts as a
// platform provider that costs something.
func (s *Server) jobProvider(ctx context.Context, proj *store.Project) jobs.ResolvedProvider {
	cfg, own, err := s.workspaceProviderConfig(ctx, proj.WorkspaceID)
	if own {
		return jobs.ResolvedProvider{Source: jobs.ProviderSourceBYO, Provider: aiprovider.ProviderID(cfg.Type)}
	}
	platform := jobs.ResolvedProvider{Source: jobs.ProviderSourcePlatform}
	if err == nil && s.PlatformConfig != nil {
		platform.Provider = aiprovider.ProviderID(s.platformProviderConfigForWorkspace(ctx, proj.WorkspaceID).Provider)
	}
	return platform
}

// draftedByMessage names the provider and model that draft a project's
// translation jobs, for the run's log: the workspace's own provider config
// when it has one, and the platform provider otherwise. A run on pseudo-ai
// says that it costs nothing and no model runs.
func (s *Server) draftedByMessage(ctx context.Context, proj *store.Project) string {
	provider, model := "platform", ""
	cfg, own, err := s.workspaceProviderConfig(ctx, proj.WorkspaceID)
	if err != nil {
		return "The AI provider configured for this workspace could not be read. It is read again before anything is drafted."
	}
	if own {
		provider, model = cfg.Type, jobs.BYOModel(cfg)
	} else {
		_, model = s.translationJobProvider(ctx, proj)
		if s.PlatformConfig != nil {
			if p := s.platformProviderConfigForWorkspace(ctx, proj.WorkspaceID); p.Provider != "" {
				provider = p.Provider
				if p.Model != "" {
					model = p.Model
				}
			}
		}
	}
	msg := "Drafting with " + provider
	if model != "" && model != provider {
		msg += " (" + model + ")"
	}
	if aiprovider.ProviderID(provider) == aiprovider.PseudoAI {
		msg += ": simulated, no language model runs and nothing is billed"
	}
	return msg
}

// termWorkBlocked returns what keeps term work (a scan for terms, or a job that
// proposes them) from running now, or "" when nothing does. For the AI limit it
// also returns when the limit resets.
//
// Term work runs on the provider the workspace saved for its own key when it has
// one. It then needs neither the platform's provider nor credits, and the AI
// limit counts only for a provider that costs something. While that provider
// cannot be read, only the limit is checked: the job reads the provider again.
func (s *Server) termWorkBlocked(ctx context.Context, wsID string) (string, time.Time) {
	if s.readOnly(ctx, wsID) != nil {
		return scanReadOnly, time.Time{}
	}
	cfg, own, err := s.workspaceProviderConfig(ctx, wsID)
	onPlatform := !own && err == nil
	if onPlatform && (s.PlatformConfig == nil || s.PlatformConfig.AIProvider() == "") {
		return scanNoAI, time.Time{}
	}
	if (!own || aiprovider.IsMetered(aiprovider.ProviderID(cfg.Type))) && s.aiLimitSpent(ctx, wsID) {
		return scanWaitingQuota, jobs.QuotaResetsAt(time.Now())
	}
	if onPlatform && s.insufficientPlatformCredits(ctx, wsID, "platform") {
		return scanWaitingCredits, time.Time{}
	}
	return "", time.Time{}
}

// termWorkNeedsCredits reports whether term work would run on the platform's
// provider in a workspace with no credits left. A workspace whose own provider
// cannot be read passes: the job reads it again, and stops before it asks the AI
// when it would run on the platform with no credits.
func (s *Server) termWorkNeedsCredits(ctx context.Context, wsID string) bool {
	if _, own, err := s.workspaceProviderConfig(ctx, wsID); own || err != nil {
		return false
	}
	return s.insufficientPlatformCredits(ctx, wsID, "platform")
}

// guardTermWorkCredits is billing.QuotaGuard for the routes that start term
// work. A workspace with its own key passes, as in termWorkNeedsCredits.
func (s *Server) guardTermWorkCredits() echo.MiddlewareFunc {
	guard := billing.QuotaGuard(s.BillingStore, s.sellsCreditsHere)
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		guarded := guard(next)
		return func(c *echo.Context) error {
			wsID, _ := c.Get("workspace_id").(string)
			if _, own, err := s.workspaceProviderConfig(c.Request().Context(), wsID); own || err != nil {
				return next(c)
			}
			return guarded(c)
		}
	}
}

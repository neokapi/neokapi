package billing

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/apierror"
)

// contextKeyWorkspacePlan is the echo context key for the workspace plan.
const contextKeyWorkspacePlan = "workspace_plan"

// ContextKeyFeatureOverrides is the echo context key under which the resolved
// per-workspace feature overrides (map[Feature]bool) are stored. It is populated
// by the server's feature-overrides middleware after workspace access resolves,
// and read by PlanGuard and by handlers that surface entitlements to clients.
// Exported so the server package sets the same key PlanGuard reads.
const ContextKeyFeatureOverrides = "feature_overrides"

// OverridesFromContext returns the per-workspace feature overrides stored on the
// echo context by the feature-overrides middleware, or nil if none are set.
func OverridesFromContext(c *echo.Context) map[Feature]bool {
	o, _ := c.Get(ContextKeyFeatureOverrides).(map[Feature]bool)
	return o
}

// PlanGuard returns Echo middleware that rejects requests when the workspace
// plan does not include the required feature. It reads the plan from
// the echo context (set by workspace access middleware) and checks overrides.
// When billing is not configured (plan is empty), all features are allowed.
func PlanGuard(feature Feature, onBlock ...GuardEventFunc) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			planStr, _ := c.Get(contextKeyWorkspacePlan).(string)
			// When billing is not configured or plan is not set, allow all.
			if planStr == "" {
				return next(c)
			}

			plan := Plan(planStr)

			// Check overrides if available on context.
			overrides := OverridesFromContext(c)

			if HasFeature(plan, feature, overrides) {
				return next(c)
			}

			if len(onBlock) > 0 && onBlock[0] != nil {
				wsID, _ := c.Get("workspace_id").(string)
				onBlock[0](analytics.EventFeatureGateHit, wsID, map[string]any{
					"feature":      string(feature),
					"plan":         planStr,
					"minimum_plan": string(MinimumPlanFor(feature)),
				})
			}

			return apierror.Write(c, http.StatusForbidden, "upgrade_required", map[string]any{
				"feature":      feature,
				"minimum_plan": MinimumPlanFor(feature),
			})
		}
	}
}

// GuardEventFunc is an optional callback fired when PlanGuard or QuotaGuard
// blocks a request. Used for analytics (e.g. PostHog).
type GuardEventFunc func(event string, workspaceID string, props map[string]any)

// RequireFeature is PlanGuard for a decision a handler can only make after
// reading the request body — a connector's type, say, which decides whether the
// request needs a paid feature at all. It returns nil when the workspace is
// entitled, and otherwise writes the same 403 `upgrade_required` payload the
// middleware writes, so the client's upgrade prompt does not have to know which
// of the two blocked it. It then returns ErrFeatureNotInPlan, so a handler that
// calls it as `if err := RequireFeature(...); err != nil { return err }` stops
// there. Echo's error handler finds the response committed and writes nothing
// more.
//
// Like PlanGuard, it allows everything when no plan is on the context (billing
// not configured — a self-hosted deployment gates nothing).
func RequireFeature(c *echo.Context, feature Feature, onBlock ...GuardEventFunc) error {
	planStr, _ := c.Get(contextKeyWorkspacePlan).(string)
	if planStr == "" {
		return nil
	}
	if HasFeature(Plan(planStr), feature, OverridesFromContext(c)) {
		return nil
	}

	if len(onBlock) > 0 && onBlock[0] != nil {
		wsID, _ := c.Get("workspace_id").(string)
		onBlock[0](analytics.EventFeatureGateHit, wsID, map[string]any{
			"feature":      string(feature),
			"plan":         planStr,
			"minimum_plan": string(MinimumPlanFor(feature)),
		})
	}

	_ = apierror.Write(c, http.StatusForbidden, "upgrade_required", map[string]any{
		"feature":      feature,
		"minimum_plan": MinimumPlanFor(feature),
	})
	return ErrFeatureNotInPlan
}

// ErrFeatureNotInPlan is what RequireFeature returns once it has written its
// 403. Returning nil there would let the handler carry on past the refusal.
var ErrFeatureNotInPlan = errors.New("the workspace's plan does not include the feature")

// OutOfCredits reports whether the workspace of the request has no credits left:
// none of the monthly allowance, of the trial and of the credits it bought. It calls
// onBlock when that is so.
//
// It is false when billing is not configured, the plan is empty or enterprise, there
// is no workspace, or the balance cannot be read, so a self-hosted server is never
// blocked.
func OutOfCredits(c *echo.Context, store BillingStore, onBlock ...GuardEventFunc) bool {
	plan, _ := c.Get(contextKeyWorkspacePlan).(string)
	workspaceID, _ := c.Get("workspace_id").(string)
	if store == nil || plan == "" || Plan(plan) == PlanEnterprise || workspaceID == "" {
		return false
	}
	remaining, err := store.CheckCredits(c.Request().Context(), workspaceID)
	if err != nil || remaining > 0 {
		return false
	}
	if len(onBlock) > 0 && onBlock[0] != nil {
		onBlock[0](analytics.EventCreditsExhausted, workspaceID, map[string]any{"plan": plan, "path": c.Path()})
	}
	return true
}

// QuotaGuard returns Echo middleware that rejects a request with 429 when the
// workspace is OutOfCredits. Retry-After is the start of the next month (00:00 UTC on
// the 1st), when the monthly allowance starts again. sells reports whether an owner
// can buy credits on this server.
func QuotaGuard(store BillingStore, sells func() bool, onBlock ...GuardEventFunc) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if OutOfCredits(c, store, onBlock...) {
				return creditsExhaustedResponse(c, store, sells)
			}
			return next(c)
		}
	}
}

// creditsExhaustedResponse writes the 429 of QuotaGuard and GuardSyncCredits, with a
// Retry-After of the next monthly reset. The body has the time of the next credits
// only for a workspace with monthly credits, which a trial has not, and can_buy only
// on a server that sells credits.
func creditsExhaustedResponse(c *echo.Context, store BillingStore, sells func() bool) error {
	retryAfter := MonthEnd(time.Now().UTC())
	c.Response().Header().Set("Retry-After", retryAfter.Format(time.RFC1123))
	details := map[string]any{"retry_after": int(time.Until(retryAfter).Seconds())}
	if sells != nil && sells() {
		details["can_buy"] = true
	}
	plan, _ := c.Get(contextKeyWorkspacePlan).(string)
	if MonthlyCredits[Plan(plan)] > 0 && !inTrial(c, store) {
		details["resets_at"] = retryAfter.Format(time.RFC3339)
	}
	return apierror.Write(c, http.StatusTooManyRequests, "credits_exhausted", details)
}

// inTrial reports whether the workspace of the request is in a trial. A record that
// cannot be read counts as one, so the answer never has a date that is not certain.
func inTrial(c *echo.Context, store BillingStore) bool {
	workspaceID, _ := c.Get("workspace_id").(string)
	sub, err := store.GetSubscription(c.Request().Context(), workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return err != nil || (sub != nil && sub.Status == "trialing")
}

// GuardSyncCredits is QuotaGuard for a handler that finds out from the request body
// whether the work runs on the workspace's own AI key (byo), which uses no credits.
// When the workspace is OutOfCredits, it writes the 429 and returns true, and the
// handler returns err without doing the work.
func GuardSyncCredits(c *echo.Context, store BillingStore, sells func() bool, byo bool, onBlock ...GuardEventFunc) (refused bool, err error) {
	if byo || !OutOfCredits(c, store, onBlock...) {
		return false, nil
	}
	return true, creditsExhaustedResponse(c, store, sells)
}

// AdminGuard returns Echo middleware that verifies the JWT was issued by the
// admin Keycloak realm. It accepts both access tokens and ID tokens.
// Two verifiers are needed because Keycloak access tokens use aud="account"
// while ID tokens use aud=<client_id>.
// It sets "admin_email" and "admin_name" on the context.
func AdminGuard(idTokenVerifier, accessTokenVerifier *oidc.IDTokenVerifier) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			token := extractBearerToken(c)
			if token == "" {
				return echo.ErrUnauthorized
			}

			ctx := c.Request().Context()

			// Try ID token verifier first (audience = client ID).
			idToken, err := idTokenVerifier.Verify(ctx, token)
			if err != nil {
				// Fall back to access token verifier (skips audience check).
				idToken, err = accessTokenVerifier.Verify(ctx, token)
				if err != nil {
					return echo.ErrUnauthorized
				}
			}

			var claims struct {
				Email             string `json:"email"`
				Name              string `json:"name"`
				PreferredUsername string `json:"preferred_username"`
			}
			if err := idToken.Claims(&claims); err != nil {
				return echo.ErrUnauthorized
			}

			email := claims.Email
			if email == "" {
				email = claims.PreferredUsername
			}

			c.Set("admin_email", email)
			c.Set("admin_name", claims.Name)
			return next(c)
		}
	}
}

// extractBearerToken extracts a bearer token from the Authorization header.
func extractBearerToken(c *echo.Context) string {
	auth := c.Request().Header.Get("Authorization")
	if auth == "" {
		return ""
	}
	scheme, token, ok := strings.Cut(auth, " ")
	if !ok || !strings.EqualFold(scheme, "bearer") {
		return ""
	}
	return token
}

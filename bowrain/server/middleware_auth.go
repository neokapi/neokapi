package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/apierror"
	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

const sessionCookieName = "bowrain_session"

// errAccessDenied is returned by the permission/role gate helpers AFTER they
// write the 403 response. Returning a non-nil error is essential: echo's
// c.JSON returns nil on success, so a helper that only did `return c.JSON(403)`
// would let the caller's `if err != nil { return err }` fall through and the
// handler would proceed with the mutation despite the 403 (a fail-open). The
// caller returns this error to stop; echo's error handler no-ops because the
// response is already committed.
var errAccessDenied = errors.New("access denied")

// deny writes a 403 with the given message and returns errAccessDenied so the
// calling handler aborts.
func deny(c *echo.Context, msg string) error {
	_ = c.JSON(http.StatusForbidden, ErrorResponse{Error: msg})
	return errAccessDenied
}

// validateSessionCookie extracts and validates a JWT from the bowrain_session cookie.
func validateSessionCookie(c *echo.Context, jwtSecret string) *platauth.Claims {
	cookie, err := c.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return nil
	}
	claims, err := platauth.ValidateToken(cookie.Value, jwtSecret)
	if err != nil {
		return nil
	}
	return claims
}

// setClaimsOnContext sets user claims on both the Echo context and the request
// context (for actor attribution in events emitted by the ContentStore). A JWT
// exchanged for an API token is that token's request: the token is loaded
// again, and a deleted or expired one, or one another member holds, refuses
// the request: ok is false and err is what writing the refusal returned.
func setClaimsOnContext(c *echo.Context, claims *platauth.Claims, authStore auth.AuthStore) (ok bool, err error) {
	var apiToken *platauth.APIToken
	if claims.TokenID != "" {
		t, err := exchangedToken(c.Request().Context(), claims, authStore)
		if err != nil {
			slog.WarnContext(c.Request().Context(), "exchanged token refused",
				"path", c.Path(), "reference", requestID(c), "token_id", claims.TokenID, "error", err)
			return false, c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "invalid token"})
		}
		if err := checkTokenScopes(c, t); err != nil {
			return false, unreadableScopes(c)
		}
		apiToken = t
	}
	c.Set("user_id", claims.Subject)
	c.Set("email", claims.Email)
	c.Set("name", claims.Name)
	// Propagate actor + request metadata into the request context so the
	// EventEmittingStore (and handler-emitted audit events) can attribute
	// events to the authenticated user and record where they came from.
	meta := requestMeta(c)
	ctx := platev.WithActor(c.Request().Context(), claims.Subject, claims.Name)
	ctx = platev.WithRequestMeta(ctx, meta)
	// Attribution for content writes (block_history / change_log). The
	// request id is the default correlation id; push/merge handlers override it.
	ctx = bstore.WithChangeContext(ctx, bstore.ChangeContext{Actor: claims.Subject, CorrelationID: meta.RequestID})
	if apiToken != nil {
		ctx = setAPITokenOnContext(c, ctx, apiToken)
	}
	c.SetRequest(c.Request().WithContext(ctx))
	return true, nil
}

// errExchangedToken is every reason an exchanged JWT's token no longer stands.
var errExchangedToken = errors.New("the api token the jwt was exchanged for no longer stands")

// exchangedToken loads the API token claims was exchanged for. With no store
// it cannot be checked, and is refused.
func exchangedToken(ctx context.Context, claims *platauth.Claims, authStore auth.AuthStore) (*platauth.APIToken, error) {
	if authStore == nil {
		return nil, fmt.Errorf("%w: no auth store", errExchangedToken)
	}
	t, err := authStore.GetAPITokenByID(ctx, claims.TokenID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errExchangedToken, err)
	}
	if t.UserID != claims.Subject {
		return nil, fmt.Errorf("%w: held by another member", errExchangedToken)
	}
	if t.ExpiresAt != nil && time.Now().After(*t.ExpiresAt) {
		return nil, fmt.Errorf("%w: expired", errExchangedToken)
	}
	return t, nil
}

// errUnreadableScopes reports an API token whose scopes do not parse. Such a
// token authenticates nothing: its scopes are its restriction, and a
// restriction the server cannot read is never read as none.
var errUnreadableScopes = errors.New("the api token's scopes cannot be read")

// checkTokenScopes refuses a token whose scopes do not parse, logging why.
// An empty scope list is a token issued before scopes were recorded and is
// unrestricted, as it always was; anything else must parse.
func checkTokenScopes(c *echo.Context, t *platauth.APIToken) error {
	if t.Scopes == "" {
		return nil
	}
	if _, err := platauth.ParseScopes(t.Scopes); err != nil {
		slog.ErrorContext(c.Request().Context(), "api token refused: its scopes cannot be read",
			"path", c.Path(), "reference", requestID(c), "token_id", t.ID, "error", err)
		return fmt.Errorf("%w: %w", errUnreadableScopes, err)
	}
	return nil
}

// unreadableScopes answers a request whose API token's scopes do not parse.
func unreadableScopes(c *echo.Context) error {
	return c.JSON(http.StatusUnauthorized, ErrorResponse{
		Error: "invalid api token: its scopes cannot be read", Code: "api_token_scopes_unreadable",
	})
}

// setAPITokenOnContext records on c the API token t that authenticated the
// request, and returns ctx carrying the tool a tool token acts as.
func setAPITokenOnContext(c *echo.Context, ctx context.Context, t *platauth.APIToken) context.Context {
	c.Set(apiTokenKey, t)
	c.Set("api_token_id", t.ID)
	c.Set("api_token_scopes", t.Scopes)
	// A tool token acts as the tool. user_id stays the member who issued it,
	// who is accountable and whose membership resolves the permissions; the
	// tool is recorded as who did the work. See requestActor.
	if t.IsTool() {
		c.Set("author_identity", t.AuthorIdentity())
		c.Set(toolNameKey, t.ToolName)
		ctx = platev.WithTool(ctx, platev.Tool{Name: t.ToolName, TokenID: t.ID})
	}
	return ctx
}

// apiTokenKey is the echo context key holding the *platauth.APIToken that
// authenticated the request, directly or through an exchanged JWT.
const apiTokenKey = "api_token"

// requestMeta extracts audit-relevant request metadata from the echo context.
func requestMeta(c *echo.Context) platev.RequestMeta {
	reqID, _ := c.Get("request_id").(string)
	if reqID == "" {
		reqID = c.Response().Header().Get(echo.HeaderXRequestID)
	}
	return platev.RequestMeta{
		RequestID: reqID,
		IP:        c.RealIP(),
		UserAgent: c.Request().UserAgent(),
	}
}

// AuthMiddleware validates JWT tokens from the Authorization header (Bearer),
// API tokens (Bearer bwt_*), or the bowrain_session cookie and sets user
// claims on the Echo context.
func AuthMiddleware(jwtSecret string, authStore auth.AuthStore) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			// Try Bearer header first.
			header := c.Request().Header.Get("Authorization")
			if after, ok := strings.CutPrefix(header, "Bearer "); ok {
				token := after

				// API token (bwt_ prefix).
				if strings.HasPrefix(token, "bwt_") && authStore != nil {
					return handleAPIToken(c, next, token, authStore)
				}

				// JWT token.
				claims, err := platauth.ValidateToken(token, jwtSecret)
				if err != nil {
					// One message for every way a token can be invalid. The
					// library distinguishes expiry from a bad signature from
					// the wrong issuer, and saying which turns the 401 into an
					// oracle: a holder of a forged token learns whether the
					// signature or only the clock is the problem, and can tell
					// "not signed by us" from "signed by us, too old". The
					// distinction is real and belongs in the log.
					slog.WarnContext(c.Request().Context(), "bearer token rejected",
						"path", c.Path(), "reference", requestID(c), "error", err)
					return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "invalid token"})
				}
				// Auto-provision user if not in DB (supports pre-generated agent tokens).
				if authStore != nil {
					ensureUserExists(c.Request().Context(), authStore, claims)
				}
				if ok, err := setClaimsOnContext(c, claims, authStore); !ok {
					return err
				}
				return next(c)
			}

			// Fall back to session cookie.
			claims := validateSessionCookie(c, jwtSecret)
			if claims != nil {
				if err := enforceCSRFForCookie(c); err != nil {
					return err
				}
				if ok, err := setClaimsOnContext(c, claims, authStore); !ok {
					return err
				}
				return next(c)
			}

			return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "missing authorization"})
		}
	}
}

// ensureUserExists creates a user record if it doesn't already exist.
// This supports agent tokens where the user ID is embedded in the JWT but
// the user hasn't gone through the OIDC registration flow.
func ensureUserExists(ctx context.Context, authStore auth.AuthStore, claims *platauth.Claims) {
	_, err := authStore.GetUser(ctx, claims.Subject)
	if err == nil {
		return // already exists
	}
	u := &platauth.User{
		ID:    claims.Subject,
		Email: claims.Email,
		Name:  claims.Name,
	}
	_ = authStore.CreateUser(ctx, u) // best-effort; ignore duplicate race
}

// handleAPIToken validates a bwt_ API token, looks up the user, and sets context.
func handleAPIToken(c *echo.Context, next echo.HandlerFunc, token string, authStore auth.AuthStore) error {
	ctx := c.Request().Context()

	hash := sha256.Sum256([]byte(token))
	tokenHash := hex.EncodeToString(hash[:])

	apiToken, err := authStore.GetAPITokenByHash(ctx, tokenHash)
	if err != nil {
		return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "invalid api token"})
	}

	if apiToken.ExpiresAt != nil && time.Now().After(*apiToken.ExpiresAt) {
		return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "api token expired"})
	}
	if err := checkTokenScopes(c, apiToken); err != nil {
		return unreadableScopes(c)
	}

	user, err := authStore.GetUser(ctx, apiToken.UserID)
	if err != nil {
		return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "token user not found"})
	}

	c.Set("user_id", user.ID)
	c.Set("email", user.Email)
	c.Set("name", user.Name)
	ctx = setAPITokenOnContext(c, ctx, apiToken)
	// Propagate actor into the request context for event attribution.
	ctx = platev.WithActor(ctx, user.ID, user.Name)
	ctx = platev.WithRequestMeta(ctx, requestMeta(c))
	ctx = bstore.WithChangeContext(ctx, bstore.ChangeContext{Actor: user.ID, CorrelationID: requestMeta(c).RequestID})
	c.SetRequest(c.Request().WithContext(ctx))

	// Fire-and-forget last-used update.
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("recovered panic in API token last-used update", "panic", r)
			}
		}()
		if err := authStore.UpdateAPITokenLastUsed(context.WithoutCancel(ctx), apiToken.ID); err != nil {
			slog.Debug("update API token last-used", "token_id", apiToken.ID, "error", err)
		}
	}()

	return next(c)
}

// ClaimOrAuthMiddleware accepts either a JWT (Bearer), a ClaimToken for sync routes,
// or a session cookie. With a ClaimToken, access is restricted to only the matching project.
func ClaimOrAuthMiddleware(jwtSecret string, authStore auth.AuthStore) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			header := c.Request().Header.Get("Authorization")

			// Try ClaimToken first (only from header).
			if after, ok := strings.CutPrefix(header, "ClaimToken "); ok {
				token := after
				hash := sha256.Sum256([]byte(token))
				tokenHash := hex.EncodeToString(hash[:])

				unclaimed, err := authStore.GetUnclaimedByToken(c.Request().Context(), tokenHash)
				if err != nil {
					return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "invalid claim token"})
				}

				// Restrict to matching project.
				projectID := c.Param("id")
				if projectID != "" && projectID != unclaimed.ProjectID {
					return c.JSON(http.StatusForbidden, ErrorResponse{Error: "claim token does not match project"})
				}

				c.Set("claim_project_id", unclaimed.ProjectID)
				return next(c)
			}

			// Try Bearer header.
			if after, ok := strings.CutPrefix(header, "Bearer "); ok {
				token := after

				// API token (bwt_ prefix).
				if strings.HasPrefix(token, "bwt_") && authStore != nil {
					return handleAPIToken(c, next, token, authStore)
				}

				// JWT token.
				claims, err := platauth.ValidateToken(token, jwtSecret)
				if err != nil {
					// One message for every way a token can be invalid. The
					// library distinguishes expiry from a bad signature from
					// the wrong issuer, and saying which turns the 401 into an
					// oracle: a holder of a forged token learns whether the
					// signature or only the clock is the problem, and can tell
					// "not signed by us" from "signed by us, too old". The
					// distinction is real and belongs in the log.
					slog.WarnContext(c.Request().Context(), "bearer token rejected",
						"path", c.Path(), "reference", requestID(c), "error", err)
					return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "invalid token"})
				}
				if ok, err := setClaimsOnContext(c, claims, authStore); !ok {
					return err
				}
				return next(c)
			}

			// Fall back to session cookie.
			claims := validateSessionCookie(c, jwtSecret)
			if claims != nil {
				if err := enforceCSRFForCookie(c); err != nil {
					return err
				}
				if ok, err := setClaimsOnContext(c, claims, authStore); !ok {
					return err
				}
				return next(c)
			}

			return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "missing authorization"})
		}
	}
}

// WorkspaceAccessMiddleware checks that the authenticated user is a member
// of the workspace identified by the :ws path parameter.
func WorkspaceAccessMiddleware(authStore auth.AuthStore) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			userID, ok := c.Get("user_id").(string)
			if !ok || userID == "" {
				return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "not authenticated"})
			}

			wsSlug := c.Param("ws")
			if wsSlug == "" {
				return next(c)
			}

			// Reject malformed or reserved slugs up front. This catches stale
			// client calls to removed top-level routes (e.g. /api/v1/config)
			// that would otherwise be swallowed by the /:ws catch-all and
			// surface as a confusing "workspace not found".
			if err := ValidateWorkspaceSlug(wsSlug); err != nil {
				return c.JSON(http.StatusNotFound, ErrorResponse{Error: "no such endpoint"})
			}

			// A lookup that FAILED and a workspace that is genuinely ABSENT are
			// different answers and must not share a status. Collapsing them
			// meant a database under contention (a one-off audit transaction
			// holding a lock for a minute) answered a perfectly valid request
			// with "workspace not found", and the client, told its workspace did
			// not exist, had no reason to retry the request that succeeded in
			// 25ms once the lock cleared. Only a clean no-rows is a 404; an
			// error is a 503 carrying the request's reference id, so the log
			// line that names the real cause can be found from the client's
			// report.
			ctx := c.Request().Context()
			w, err := authStore.GetWorkspaceBySlug(ctx, wsSlug)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				return c.JSON(http.StatusNotFound, ErrorResponse{Error: "workspace not found"})
			case err != nil:
				return workspaceLookupUnavailable(c, "resolve workspace", wsSlug, err)
			}

			// Membership carries the same distinction, and gets it more wrong:
			// a failed lookup rendered as "not a member of this workspace" is
			// the server asserting something about the caller's standing that it
			// did not manage to find out.
			m, err := authStore.GetMembership(ctx, w.ID, userID)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				return c.JSON(http.StatusForbidden, ErrorResponse{Error: "not a member of this workspace"})
			case err != nil:
				return workspaceLookupUnavailable(c, "resolve workspace membership", wsSlug, err)
			}

			// Store workspace ID, plan, and user role on context for downstream handlers.
			c.Set("workspace_id", w.ID)
			c.Set("workspace_role", m.Role)
			c.Set("workspace_plan", w.Plan)
			c.Set("workspace_stripe_customer_id", w.StripeCustomerID)
			return next(c)
		}
	}
}

// workspaceLookupUnavailable renders a workspace-resolution failure as a 503
// with the request's reference id, and logs the cause server-side.
//
// It is deliberately not a 404 and not a 403: nothing was learned about the
// workspace or the caller's membership of it, so the honest answer is "ask
// again", not a statement about existence or standing. The client sees the
// generic envelope; the operator sees the slug and the driver's own words
// against the same reference the client can quote.
func workspaceLookupUnavailable(c *echo.Context, op, wsSlug string, err error) error {
	slog.Error("workspace resolution failed",
		"op", op, "workspace_slug", wsSlug,
		"reference", apierror.RequestID(c), "error", err)
	return apiErr(c, http.StatusServiceUnavailable, codeWorkspaceLookupFailed)
}

// codeWorkspaceLookupFailed is the stable code for a workspace or membership
// lookup that could not be completed.
const codeWorkspaceLookupFailed = "workspace_lookup_failed"

// MonthlyAllocationMiddleware lazily ensures the workspace's credit rows exist.
// It reads the plan from context (set by WorkspaceAccessMiddleware) and, for
// PAID plans, ensures the current month's plan allocation (once per month; a
// still-trialing subscription is skipped inside EnsureMonthlyAllocation). For
// plans with no recurring allowance (Free) it instead ensures the one-time
// trial grant, a lazy backfill for workspaces created before the trial-grant
// model; workspaces created after it get the grant at creation. When billing is
// not configured (store is nil or plan is empty), this is a no-op.
func MonthlyAllocationMiddleware(store billing.BillingStore) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if store == nil {
				return next(c)
			}
			wsID, _ := c.Get("workspace_id").(string)
			planStr, _ := c.Get("workspace_plan").(string)
			if wsID == "" || planStr == "" {
				return next(c)
			}
			// Fire and forget: both paths are idempotent and fast.
			plan := billing.Plan(planStr)
			if billing.CreditsForPlan(plan) != 0 {
				alloc, _ := billing.EnsureMonthlyAllocation(c.Request().Context(), store, wsID, plan)
				if alloc == nil {
					// A paid plan with no live allocation is a still-trialing
					// subscription (EnsureMonthlyAllocation's skip): its credits
					// are the trial grant, so backfill that instead; this also
					// covers workspaces that were mid-trial when the trial-grant
					// model shipped.
					billing.EnsureTrialGrant(c.Request().Context(), store, wsID)
				}
			} else {
				billing.EnsureTrialGrant(c.Request().Context(), store, wsID)
			}
			return next(c)
		}
	}
}

// requireRole verifies that the authenticated user has one of the allowed roles
// in the current workspace. Returns an echo error response on failure, nil on success.
func (s *Server) requireRole(c *echo.Context, allowed ...platauth.Role) error {
	role, ok := c.Get("workspace_role").(platauth.Role)
	if !ok {
		return deny(c, "workspace role not available")
	}
	if slices.Contains(allowed, role) {
		return nil
	}
	if actor, _ := c.Get("user_id").(string); actor != "" {
		s.emitAudit(c, auditEvent{
			Type:   platev.EventAuthzDenied,
			Effect: "deny",
			Data:   map[string]string{"reason": "insufficient_role", "role": string(role), "path": c.Path()},
		})
	}
	return deny(c, "insufficient permissions")
}

// ProjectAccessMiddleware resolves the caller's effective permissions for the
// current request and sets them on the context as "project_permissions" (and
// "project_languages"). It resolves, in priority order:
//
//  1. Claim-token sync (pre-membership bootstrap): the claim token authorizes
//     full access to exactly the claimed project.
//  2. Project membership: an explicit project_members role template.
//  3. Workspace-role fallback: the user's workspace role default permissions,
//     used both for workspace-level resources (no project in the path) and for
//     project routes where the user has no explicit project membership.
//
// It always sets a permission context for an authenticated request, so the
// fail-closed requirePermission helper can enforce uniformly. Routes that need
// the workspace-role fallback but run outside WorkspaceAccessMiddleware (e.g.
// the flat sync routes) are resolved via the project's workspace.
func (s *Server) ProjectAccessMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			// 1. Claim-token sync: full access to the single claimed project.
			if claimPID, _ := c.Get("claim_project_id").(string); claimPID != "" {
				c.Set("project_permissions", platauth.PermAll)
				return next(c)
			}

			if s.AuthStore == nil {
				return next(c)
			}

			userID, _ := c.Get("user_id").(string)
			if userID == "" {
				return next(c) // not authenticated; AuthMiddleware handles rejection
			}

			ctx := c.Request().Context()

			projectID := projectParam(c)
			if projectID == "" {
				projectID = c.Param("id")
			}

			// Cross-tenant guard (fail-closed). When the request path carries an
			// explicit workspace (WorkspaceAccessMiddleware ran and set
			// workspace_id from the :ws slug), the addressed project MUST belong
			// to that workspace. Without this check ProjectAccessMiddleware would
			// fall back to the caller's OWN workspace role for a project owned by
			// a DIFFERENT workspace, letting any owner/admin of workspace A
			// read/write a project in workspace B via /api/v1/<A>/<B-project-id>
			// (cross-tenant IDOR). The flat sync/convergence groups run without a
			// workspace context (workspace_id empty) and derive the workspace
			// from the project itself in workspaceRoleFallback, so they are
			// unaffected. Respond 404 (not 403) to avoid leaking that the project
			// exists (anti-enumeration, matching PulseProjectAccessMiddleware).
			//
			// Crucially, :id is NOT always a project id: this middleware runs for
			// every route under the /:ws group, including sibling routes whose :id
			// is a non-project resource (/:ws/jobs/:id, /:ws/voice-profiles/:id,
			// /:ws/providers/:id, /:ws/connectors/:id/...). For those, GetProject
			// returns sql.ErrNoRows, which must be treated as "not a project
			// route" and fall through to normal resolution, NOT as a cross-tenant
			// hit (otherwise the guard 404s a broad swath of the workspace API).
			// Only a project that ACTUALLY EXISTS in a different workspace is the
			// IDOR we fail closed on. A genuine (non-ErrNoRows) store error also
			// fails closed so a transient error can't reopen the hole.
			if projectID != "" && s.ContentStore != nil {
				if wsID, _ := c.Get("workspace_id").(string); wsID != "" {
					proj, err := s.ContentStore.GetProject(ctx, projectID)
					switch {
					case err == nil && proj != nil && proj.WorkspaceID != wsID:
						// A real project owned by a DIFFERENT workspace: cross-tenant
						// IDOR. Fail closed (audit + anti-enumeration 404).
						if actor, _ := c.Get("user_id").(string); actor != "" {
							s.emitAudit(c, auditEvent{
								Type:      platev.EventAuthzDenied,
								ProjectID: projectID,
								Effect:    "deny",
								Data: map[string]string{
									"reason": "cross_workspace_project",
									"path":   c.Path(),
								},
							})
						}
						return c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found"})
					case err != nil && !errors.Is(err, sql.ErrNoRows):
						// A genuine store error (not "no such project"). Fail closed
						// rather than fall through: a transient DB error must never
						// silently reopen the cross-tenant hole.
						slog.WarnContext(ctx, "cross-tenant guard: project lookup failed; denying",
							"project_id", projectID, "path", c.Path(), "error", err)
						return c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found"})
					}
					// sql.ErrNoRows: :id is not a project (it is a sibling resource
					// id: job, voice profile, provider, connector). Fall through to
					// normal workspace-role resolution below.
				}
			}

			wsID, _ := c.Get("workspace_id").(string)
			wsRole, _ := c.Get("workspace_role").(platauth.Role)
			plan, _ := c.Get("workspace_plan").(string)
			access := s.resolveProjectAccess(ctx, accessRequest{
				userID: userID, projectID: projectID, workspaceID: wsID, role: wsRole, plan: plan,
			})
			if access.custodyLapsed {
				s.recordCustodyLapse(c, access.coordinates)
			}

			perms := access.permissions
			// A tool token never approves or rejects translations, whatever
			// its issuer's membership and its scopes grant.
			if requestActorOf(c).isTool() {
				perms &^= reviewDeniedToTools
			}
			c.Set("project_permissions", perms)
			c.Set("project_languages", access.languages)
			c.Set("project_coordinates", access.coordinates)

			// Enrich the change context with the actor's workspace role so
			// block_history records who-with-what-role made each edit.
			if wsRole, _ := c.Get("workspace_role").(platauth.Role); wsRole != "" {
				cctx := bstore.WithChangeContext(c.Request().Context(), bstore.ChangeContext{ActorRole: string(wsRole)})
				c.SetRequest(c.Request().WithContext(cctx))
			}
			return next(c)
		}
	}
}

// accessRequest is who asks for access, to what, and from where: the user, the
// project (empty for a workspace resource), and the workspace the request
// names, with the user's role there and the workspace's plan. A request that
// names no workspace (the flat sync routes) leaves those empty, and the
// project's workspace answers for the role.
type accessRequest struct {
	userID, projectID string
	workspaceID       string
	role              platauth.Role
	plan              string
}

// projectAccess is what an accessRequest resolves to: the permissions, the
// languages a language-scoped permission reaches, and the coordinates a
// custodian's authority reaches. custodyLapsed says the workspace's plan
// suspended that authority, which the permissions then leave out.
type projectAccess struct {
	permissions   platauth.Permission
	languages     []string
	coordinates   platauth.CoordinateReach
	custodyLapsed bool
}

// resolveProjectAccess resolves what a user may do on a project, or in the
// workspace for a resource outside any project. It is the one resolution the
// project access middleware runs for every request and the server MCP runs
// for an agent acting for the user:
//
//  1. Project membership: an explicit project_members role template (or a
//     group binding).
//  2. Workspace-role fallback: the user's workspace role default permissions,
//     with the workspace's override, used for workspace resources and for a
//     project the user holds no membership of.
//  3. Deny rules subtract from both (negative permissions always win), when
//     the request names its workspace.
//  4. Custodial authority lapses when the workspace's plan carries no
//     custodian seats, the state a lapsed trial leaves behind. Nothing is
//     deleted: the voice, terms, rules and coordinates stay as they are, and
//     the authority returns the moment a plan does. Only bounded custody
//     lapses; blanket authority (the workspace owner) is untouched, so an
//     expired workspace can still approve its own work.
func (s *Server) resolveProjectAccess(ctx context.Context, r accessRequest) projectAccess {
	var resolved *platauth.ResolvedPermission
	if r.projectID == "" {
		resolved = s.workspaceRoleFallback(ctx, r)
	} else {
		var err error
		resolved, err = s.AuthStore.ResolveProjectPermissions(ctx, r.projectID, r.userID)
		if err != nil || resolved == nil {
			resolved = s.workspaceRoleFallback(ctx, r)
		}
	}
	perms := resolved.Permissions
	if r.workspaceID != "" {
		if denied, derr := s.AuthStore.ResolveDenies(ctx, r.workspaceID, r.projectID, r.userID, r.role); derr == nil {
			perms &^= denied
		}
	}
	out := projectAccess{languages: resolved.Languages, coordinates: resolved.Coordinates}
	if custodialAuthoritySuspended(r.plan) && platauth.IsCustodian(perms, resolved.Coordinates) {
		perms &^= platauth.CustodialPermissions
		out.custodyLapsed = true
	}
	out.permissions = perms
	return out
}

// workspaceRoleFallback resolves a user's permissions from their workspace role,
// honoring any per-workspace role override. It prefers the role the request
// names (set by WorkspaceAccessMiddleware); otherwise, for routes that run
// outside the workspace group such as the flat sync routes, it looks up the
// project's workspace and the user's membership there. Returns zero
// permissions when the user has no resolvable workspace membership (deny).
func (s *Server) workspaceRoleFallback(ctx context.Context, r accessRequest) *platauth.ResolvedPermission {
	wsRole, wsID, projectID, userID := r.role, r.workspaceID, r.projectID, r.userID

	if wsRole == "" {
		// Resolve via the project's workspace (flat sync routes have no
		// workspace context on the request).
		if projectID != "" && s.ContentStore != nil {
			if proj, err := s.ContentStore.GetProject(ctx, projectID); err == nil && proj != nil && proj.WorkspaceID != "" {
				wsID = proj.WorkspaceID
				if m, err := s.AuthStore.GetMembership(ctx, proj.WorkspaceID, userID); err == nil && m != nil {
					wsRole = m.Role
				}
			}
		}
	}

	if wsRole == "" {
		// No resolvable workspace membership: deny by default.
		return &platauth.ResolvedPermission{}
	}

	// Honor a per-workspace override of the role's default permissions.
	if wsID != "" {
		if perms, ok, err := s.AuthStore.GetWorkspaceRoleOverride(ctx, wsID, wsRole); err == nil && ok {
			return &platauth.ResolvedPermission{Permissions: perms}
		}
	}
	return platauth.DefaultPermissionsForRole(wsRole)
}

// requirePermission verifies that the user has the required permission in the
// current project (or workspace-resource) context. Returns an echo error
// response on failure, nil on success.
//
// Fail-closed: if no permission context was resolved on the request, access is
// denied. Every authenticated route that calls this passes through
// ProjectAccessMiddleware, which always resolves a permission set (project
// membership, workspace-role fallback, or claim-token grant). A missing context
// therefore means the caller is unauthenticated or the route is misconfigured;
// either way, deny rather than silently allow.
func (s *Server) requirePermission(c *echo.Context, perm platauth.Permission) error {
	perms, ok := c.Get("project_permissions").(platauth.Permission)
	if !ok {
		s.emitAuthzDenied(c, perm, "no_permission_context")
		return deny(c, "permission context not resolved")
	}
	if !perms.Has(perm) {
		s.emitAuthzDenied(c, perm, "insufficient_permissions")
		return deny(c, "insufficient project permissions")
	}
	return nil
}

// emitAuthzDenied records an authorization denial for an authenticated caller.
// Anonymous/unauthenticated probes are not recorded (no actor to attribute).
func (s *Server) emitAuthzDenied(c *echo.Context, perm platauth.Permission, reason string) {
	if actor, _ := c.Get("user_id").(string); actor == "" {
		return
	}
	projectID := projectParam(c)
	if projectID == "" {
		projectID = c.Param("id")
	}
	s.emitAudit(c, auditEvent{
		Type:      platev.EventAuthzDenied,
		ProjectID: projectID,
		Effect:    "deny",
		Data: map[string]string{
			"required_permission": perm.String(),
			"reason":              reason,
			"path":                c.Path(),
		},
	})
}

// requireLanguagePermission verifies both the permission and language access.
// Use for language-scoped operations like translation and review.
func (s *Server) requireLanguagePermission(c *echo.Context, perm platauth.Permission, locale string) error {
	if err := s.requirePermission(c, perm); err != nil {
		return err
	}
	languages, _ := c.Get("project_languages").([]string)
	if len(languages) == 0 {
		return nil // all languages allowed
	}
	if slices.Contains(languages, locale) {
		return nil
	}
	return deny(c, "no access to language: "+locale)
}

// unreachableAxis names a region no content can occupy. It is how an empty
// intersection is carried: a reach narrowed to nothing must keep saying
// "nowhere", where an empty CoordinateReach says "everywhere".
const unreachableAxis = "\x00unreachable"

// hasPermission is requirePermission as a predicate: it answers the same
// question without writing a 403 or recording a denial.
func hasPermission(c *echo.Context, perm platauth.Permission) bool {
	perms, ok := c.Get("project_permissions").(platauth.Permission)
	return ok && perms.Has(perm)
}

// allowsLanguage is requireLanguagePermission as a predicate: it answers the
// same question without writing a 403 or recording a denial. A batch route
// uses it where one block's refusal must be recorded against that block
// instead of answering for the whole request.
func allowsLanguage(c *echo.Context, perm platauth.Permission, locale string) bool {
	if !hasPermission(c, perm) {
		return false
	}
	languages, _ := c.Get("project_languages").([]string)
	return len(languages) == 0 || slices.Contains(languages, locale)
}

// callerReach is the caller's custody on this request, for the surfaces that
// report custody rather than enforce it.
func callerReach(c *echo.Context) platauth.CoordinateReach {
	reach, _ := c.Get("project_coordinates").(platauth.CoordinateReach)
	return reach
}

// ScopeRestrictionMiddleware narrows project_permissions based on API token scopes.
// Only applies when the request is authenticated via an API token (api_token_id on context).
// Parses the token's scopes and intersects them with the already-resolved project permissions.
func ScopeRestrictionMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			scopesJSON, _ := c.Get("api_token_scopes").(string)
			if scopesJSON == "" {
				return next(c) // not an API token request or no scopes set
			}

			resolved, err := platauth.ParseScopes(scopesJSON)
			if err != nil {
				// The auth middleware refuses such a token before this runs;
				// a scope list that still cannot be read is refused here
				// too, never read as no restriction.
				tokenID, _ := c.Get("api_token_id").(string)
				slog.ErrorContext(c.Request().Context(), "api token refused: its scopes cannot be read",
					"path", c.Path(), "reference", requestID(c), "token_id", tokenID, "error", err)
				return c.JSON(http.StatusForbidden, ErrorResponse{
					Error: "the api token's scopes cannot be read", Code: "api_token_scopes_unreadable",
				})
			}
			perms, ok := c.Get("project_permissions").(platauth.Permission)
			if !ok {
				return next(c) // no project permissions to restrict
			}
			if resolved.IsFullAccess {
				return next(c) // "*" scope: no restriction
			}

			// Intersect permissions.
			c.Set("project_permissions", perms&resolved.Permissions)

			// Intersect languages if scopes restrict them.
			if len(resolved.Languages) > 0 {
				existing, _ := c.Get("project_languages").([]string)
				if len(existing) == 0 {
					c.Set("project_languages", resolved.Languages)
				} else {
					c.Set("project_languages", intersectStrings(existing, resolved.Languages))
				}
			}

			// Narrow the region the same way. A token scoped to one brand cannot
			// widen the membership it authenticates as, and where the two name
			// disjoint regions the caller reaches nowhere, carried as a single
			// impossible filter rather than as an empty reach, which everything
			// downstream would read as "everywhere".
			if !resolved.Coordinates.Unconstrained() {
				existing, _ := c.Get("project_coordinates").(platauth.CoordinateReach)
				narrowed, anywhere := existing.Intersect(resolved.Coordinates)
				if !anywhere {
					narrowed = platauth.CoordinateReach{platauth.CoordinateFilter{unreachableAxis: "1"}}
				}
				c.Set("project_coordinates", narrowed)
			}

			return next(c)
		}
	}
}

// SessionGrantMiddleware narrows project_permissions based on an active session grant
// (used by @bravo conversations and MCP tool sessions). Only applies when
// bravo_session_id is present on the echo context.
func SessionGrantMiddleware(stateStore SessionStateStore) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			sessionID, _ := c.Get("bravo_session_id").(string)
			if sessionID == "" {
				return next(c)
			}

			grant, err := GetSessionGrant(c.Request().Context(), stateStore, sessionID)
			if err != nil || grant == nil {
				return next(c) // no grant found, no restriction
			}

			// Enforce the grant's project constraint: if the grant is scoped to
			// specific projects and this request targets a project outside that
			// set, drop all permissions so requirePermission denies.
			if len(grant.ProjectIDs) > 0 {
				reqProject := projectParam(c)
				if reqProject == "" {
					reqProject = c.Param("id")
				}
				if reqProject != "" && !containsString(grant.ProjectIDs, reqProject) {
					c.Set("project_permissions", platauth.Permission(0))
					c.Set("bravo_mode", string(grant.Mode))
					return next(c)
				}
			}

			// Intersect permissions with grant ceiling.
			perms, ok := c.Get("project_permissions").(platauth.Permission)
			if ok {
				c.Set("project_permissions", perms&grant.Permissions)
			}

			// Intersect languages.
			if len(grant.Languages) > 0 {
				existing, _ := c.Get("project_languages").([]string)
				if len(existing) == 0 {
					c.Set("project_languages", grant.Languages)
				} else {
					c.Set("project_languages", intersectStrings(existing, grant.Languages))
				}
			}

			// Set mode on context for downstream use.
			c.Set("bravo_mode", string(grant.Mode))

			return next(c)
		}
	}
}

// containsString reports whether s is present in the slice.
func containsString(slice []string, s string) bool {
	return slices.Contains(slice, s)
}

// intersectStrings returns elements present in both slices.
func intersectStrings(a, b []string) []string {
	set := make(map[string]bool, len(b))
	for _, s := range b {
		set[s] = true
	}
	var result []string
	for _, s := range a {
		if set[s] {
			result = append(result, s)
		}
	}
	return result
}

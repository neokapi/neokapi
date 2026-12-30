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
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/principal"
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

// errAnswered is what a helper returns once it has written the response
// itself, a refusal other than a 403 such as a 400 or a 503, for the same
// reason as errAccessDenied: nil would let the caller carry on past it.
var errAnswered = errors.New("the response is written")

// deny writes a 403 with the given error, and the sentence for people when
// apierror has one, and returns errAccessDenied so the calling handler aborts.
func deny(c *echo.Context, msg string) error {
	body := ErrorResponse{Error: msg}
	if sentence := apierror.MessageFor(msg, nil); sentence != msg {
		body.Message = sentence
	}
	_ = c.JSON(http.StatusForbidden, body)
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
		if err != nil && !errors.Is(err, errExchangedToken) {
			_ = permissionsUnavailable(c, err)
			return false, nil
		}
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
	c.Set(sessionIDKey, claims.SessionID)
	if claims.ExpiresAt != nil {
		c.Set(sessionUntilKey, claims.ExpiresAt.Time)
	}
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
// it cannot be checked, and is refused. An error that is not
// errExchangedToken is a read that failed, which says nothing of the token.
func exchangedToken(ctx context.Context, claims *platauth.Claims, authStore auth.AuthStore) (*platauth.APIToken, error) {
	if authStore == nil {
		return nil, fmt.Errorf("%w: no auth store", errExchangedToken)
	}
	t, err := authStore.GetAPITokenByID(ctx, claims.TokenID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %w", errExchangedToken, err)
	}
	if err != nil {
		return nil, fmt.Errorf("read the api token: %w", err)
	}
	if t.UserID != claims.Subject {
		return nil, fmt.Errorf("%w: held by another member", errExchangedToken)
	}
	if t.ExpiresAt != nil && time.Now().After(*t.ExpiresAt) {
		return nil, fmt.Errorf("%w: expired", errExchangedToken)
	}
	// A token minted before a tool name was reserved would pose as the
	// server's own job.
	if err := platauth.ValidateToolName(t.ToolName); err != nil {
		return nil, fmt.Errorf("%w: %w", errExchangedToken, err)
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

// sessionIDKey and sessionUntilKey are the echo context keys of the sign-in a
// session JWT belongs to and of the time the JWT expires.
const (
	sessionIDKey    = "session_id"
	sessionUntilKey = "session_until"
)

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
					// library distinguishes expiry, a bad signature and the
					// wrong issuer, and naming which turns the 401 into an
					// oracle. A holder of a forged token would learn whether
					// the signature or only the clock is the problem, and
					// could tell "not signed by us" from "signed by us, too
					// old". The log records the distinction.
					slog.WarnContext(c.Request().Context(), "bearer token rejected",
						"path", c.Path(), "reference", requestID(c), "error", err)
					return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "invalid token"})
				}
				// Auto-provision user if not in DB (supports pre-generated agent tokens).
				if authStore != nil {
					err := ensureUserExists(c.Request().Context(), authStore, claims)
					if errors.Is(err, errAccountDeleted) {
						// The phone app then removes what it has stored about the person.
						return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: err.Error(), Code: codeAccountDeleted})
					}
					if err != nil {
						return permissionsUnavailable(c, err)
					}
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
// the user hasn't gone through the OIDC registration flow. An account that was
// deleted is not created again, and errAccountDeleted is returned.
func ensureUserExists(ctx context.Context, authStore auth.AuthStore, claims *platauth.Claims) error {
	_, err := authStore.GetUser(ctx, claims.Subject)
	if err == nil {
		return nil // already exists
	}
	deleted, err := authStore.AccountDeleted(ctx, claims.Subject)
	if err != nil {
		return err
	}
	if deleted {
		return errAccountDeleted
	}
	u := &platauth.User{
		ID:    claims.Subject,
		Email: claims.Email,
		Name:  claims.Name,
	}
	_ = authStore.CreateUser(ctx, u) // best-effort; ignore duplicate race
	return nil
}

var errAccountDeleted = errors.New("the account was deleted")

// handleAPIToken validates a bwt_ API token, looks up the user, and sets context.
func handleAPIToken(c *echo.Context, next echo.HandlerFunc, token string, authStore auth.AuthStore) error {
	ctx := c.Request().Context()

	apiToken, user, err := lookupAPIToken(ctx, authStore, token)
	switch {
	case errors.Is(err, errAPITokenExpired):
		return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "api token expired"})
	case errors.Is(err, errUnreadableScopes):
		slog.ErrorContext(ctx, "api token refused: its scopes cannot be read",
			"path", c.Path(), "reference", requestID(c), "token_id", apiToken.ID, "error", err)
		return unreadableScopes(c)
	case errors.Is(err, errAPITokenUser):
		return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "token user not found"})
	case errors.Is(err, errAPITokenUnknown):
		return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "invalid api token"})
	case err != nil:
		return permissionsUnavailable(c, err)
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
		bg := context.WithoutCancel(ctx)
		_ = observe.Contain(bg, "api token last-used update", func() error {
			if err := authStore.UpdateAPITokenLastUsed(bg, apiToken.ID); err != nil {
				slog.Debug("update API token last-used", "token_id", apiToken.ID, "error", err)
			}
			return nil
		})
	}()

	return next(c)
}

var (
	errAPITokenUnknown = errors.New("the api token is not one of ours")
	errAPITokenExpired = errors.New("the api token has expired")
	errAPITokenUser    = errors.New("the api token's user is not found")
)

// lookupAPIToken finds the API token a bearer token names and the user it
// acts for. It refuses a token it does not hold or one carrying a reserved tool
// name (errAPITokenUnknown), a lapsed token, a token whose scopes do not parse
// (errUnreadableScopes, with the token returned so the caller can log it)
// and a token whose user is gone. Any other error is a read that failed, which
// says nothing of the token.
func lookupAPIToken(ctx context.Context, authStore auth.AuthStore, token string) (*platauth.APIToken, *platauth.User, error) {
	hash := sha256.Sum256([]byte(token))
	t, err := authStore.GetAPITokenByHash(ctx, hex.EncodeToString(hash[:]))
	if noSuch(err) {
		return nil, nil, fmt.Errorf("%w: %w", errAPITokenUnknown, err)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read the api token: %w", err)
	}
	if t.ExpiresAt != nil && time.Now().After(*t.ExpiresAt) {
		return t, nil, errAPITokenExpired
	}
	// A token minted before a tool name was reserved would pose as the
	// server's own job.
	if err := platauth.ValidateToolName(t.ToolName); err != nil {
		return t, nil, fmt.Errorf("%w: %w", errAPITokenUnknown, err)
	}
	// An empty scope list is a token issued before scopes were recorded and
	// is unrestricted; anything else must parse.
	if t.Scopes != "" {
		if _, err := platauth.ParseScopes(t.Scopes); err != nil {
			return t, nil, fmt.Errorf("%w: %w", errUnreadableScopes, err)
		}
	}
	user, err := authStore.GetUser(ctx, t.UserID)
	if noSuch(err) {
		return t, nil, fmt.Errorf("%w: %w", errAPITokenUser, err)
	}
	if err != nil {
		return t, nil, fmt.Errorf("read the api token's user: %w", err)
	}
	return t, user, nil
}

// ClaimOrAuthMiddleware accepts either a JWT (Bearer), a ClaimToken for sync routes,
// or a session cookie. With a ClaimToken, access is restricted to only the matching project.
// openClaim resolves the token's hash (Server.openClaim).
func ClaimOrAuthMiddleware(jwtSecret string, authStore auth.AuthStore,
	openClaim func(ctx context.Context, tokenHash string) (*platauth.UnclaimedProject, error),
) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			header := c.Request().Header.Get("Authorization")

			// Try ClaimToken first (only from header).
			if after, ok := strings.CutPrefix(header, "ClaimToken "); ok {
				token := after
				hash := sha256.Sum256([]byte(token))
				tokenHash := hex.EncodeToString(hash[:])

				// Every token that opens nothing gets one answer, as for a
				// bearer token, and the log says why.
				unclaimed, err := openClaim(c.Request().Context(), tokenHash)
				if errors.Is(err, errClaimRefused) {
					slog.WarnContext(c.Request().Context(), "claim token rejected",
						"path", c.Path(), "reference", requestID(c), "error", err)
					return c.JSON(http.StatusUnauthorized, ErrorResponse{Error: "invalid claim token"})
				}
				if err != nil {
					return lookupFailed(c, codeClaimLookupFailed, err)
				}

				// Restrict to matching project.
				projectID := c.Param("id")
				if projectID != "" && projectID != unclaimed.ProjectID {
					return c.JSON(http.StatusForbidden, ErrorResponse{Error: "claim token does not match project"})
				}

				c.Set("claim_project_id", unclaimed.ProjectID)
				c.Set(claimTokenKey, tokenHash)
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
					// library distinguishes expiry, a bad signature and the
					// wrong issuer, and naming which turns the 401 into an
					// oracle. A holder of a forged token would learn whether
					// the signature or only the clock is the problem, and
					// could tell "not signed by us" from "signed by us, too
					// old". The log records the distinction.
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
			// surface as a confusing "workspace not found". The words that only
			// the web app reserves are not refused: a workspace that already
			// has one of them keeps its API.
			if ValidateSlug(wsSlug) != nil || platauth.IsAPIRouteSlug(wsSlug) {
				return c.JSON(http.StatusNotFound, ErrorResponse{Error: "no such endpoint"})
			}

			// A lookup that FAILED and a workspace that is ABSENT get different
			// statuses. A database under contention (an audit transaction
			// holding a lock for a minute) would otherwise answer a valid
			// request with "workspace not found", and the client would have no
			// reason to retry a request that succeeds once the lock clears.
			// Only a clean no-rows is a 404. An error is a 503 carrying the
			// request's reference id, which finds the log line naming the
			// cause from the client's report.
			ctx := c.Request().Context()
			w, err := authStore.GetWorkspaceBySlug(ctx, wsSlug)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				return noWorkspaceAt(c, authStore, wsSlug, userID)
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
				// The members go with a deleted workspace, so a workspace deleted
				// since the first read is looked up again.
				if _, err := authStore.GetWorkspaceBySlug(ctx, wsSlug); errors.Is(err, sql.ErrNoRows) {
					return noWorkspaceAt(c, authStore, wsSlug, userID)
				} else if err != nil {
					return workspaceLookupUnavailable(c, "resolve workspace", wsSlug, err)
				}
				return c.JSON(http.StatusForbidden, ErrorResponse{Error: "not a member of this workspace"})
			case err != nil:
				return workspaceLookupUnavailable(c, "resolve workspace membership", wsSlug, err)
			}

			// An API token works only in the workspace it was minted in. In
			// any other the workspace is not found, as for a non-member.
			if tokenWS := requestTokenWorkspace(c); tokenWS != "" && tokenWS != w.ID {
				return c.JSON(http.StatusNotFound, ErrorResponse{Error: "workspace not found"})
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

// noWorkspaceAt answers a request for an address that no workspace has. A
// member of the workspace that gave the address up is told where it is now, as
// long as the address is reserved for it. Everybody else gets the answer for an
// address that was never in use, and so does a token of another workspace.
func noWorkspaceAt(c *echo.Context, authStore auth.AuthStore, wsSlug, userID string) error {
	w, err := movedFrom(c.Request().Context(), authStore, wsSlug, userID)
	if err != nil {
		return workspaceLookupUnavailable(c, "resolve former address", wsSlug, err)
	}
	if tokenWS := requestTokenWorkspace(c); w == nil || tokenWS != "" && tokenWS != w.ID {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "workspace not found"})
	}
	return apiErr(c, http.StatusNotFound, codeWorkspaceMoved, map[string]any{"address": w.Slug})
}

// movedFrom returns the workspace that an address is reserved for, when the
// user is a member of it, and nil otherwise.
func movedFrom(ctx context.Context, authStore auth.AuthStore, wsSlug, userID string) (*platauth.Workspace, error) {
	id, _, reserved, err := authStore.IsSlugReserved(ctx, wsSlug)
	if err != nil || !reserved {
		return nil, err
	}
	if _, err := authStore.GetMembership(ctx, id, userID); errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	w, err := authStore.GetWorkspace(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return w, err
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
	if clientLeft(c, err) {
		return answerClientLeft(c, err)
	}
	slog.Error("workspace resolution failed",
		"op", op, "workspace_slug", wsSlug,
		"reference", apierror.RequestID(c), "error", err)
	return apiErr(c, http.StatusServiceUnavailable, codeWorkspaceLookupFailed)
}

// permissionsUnavailable answers a request whose caller's permissions could
// not be read with a 503, as workspaceLookupUnavailable does, and returns
// errAnswered.
//
// A stored grant whose scope does not parse is refused with
// codePermissionsScopeUnreadable (403) until a workspace admin repairs it,
// since asking again gives the same answer.
func permissionsUnavailable(c *echo.Context, err error) error {
	if scopeUnreadable(c.Request().Context(), err, "path", c.Path(), "reference", apierror.RequestID(c)) {
		_ = apiErr(c, http.StatusForbidden, codePermissionsScopeUnreadable)
		return errAnswered
	}
	if clientLeft(c, err) {
		_ = answerClientLeft(c, err)
		return errAnswered
	}
	slog.ErrorContext(c.Request().Context(), "permission resolution failed",
		"path", c.Path(), "reference", apierror.RequestID(c), "error", err)
	_ = apiErr(c, http.StatusServiceUnavailable, codePermissionsLookupFailed)
	return errAnswered
}

// codePermissionsLookupFailed is the stable code for a permission lookup that
// could not be completed.
const codePermissionsLookupFailed = "permissions_lookup_failed"

// scopeUnreadable reports whether err carries a stored grant whose scope does
// not parse, and logs the grant's table, project and user when it does.
func scopeUnreadable(ctx context.Context, err error, attrs ...any) bool {
	unreadable, ok := errors.AsType[*platauth.ScopeUnreadableError](err)
	if !ok {
		return false
	}
	slog.ErrorContext(ctx, "stored grant scope unreadable", append(attrs,
		"table", unreadable.Table, "column", unreadable.Column,
		"project", unreadable.ProjectID, "user", unreadable.UserID,
		"binding", unreadable.BindingID, "error", unreadable.Err)...)
	return true
}

// scopeUnreadableMessage is what a gRPC or MCP caller is told when its stored
// grant does not parse; REST answers with the same sentence under
// codePermissionsScopeUnreadable.
var scopeUnreadableMessage = apierror.MessageFor(codePermissionsScopeUnreadable, nil)

// codePermissionsScopeUnreadable is the stable code for a request refused
// because the caller's stored project grant has a languages or coordinates
// value that does not parse.
const codePermissionsScopeUnreadable = "permissions_scope_unreadable"

// codeWorkspaceMoved is the stable code for an address the caller's workspace
// has given up. The detail "address" holds the present one.
const codeWorkspaceMoved = "workspace_moved"

// codeWorkspaceLookupFailed is the stable code for a workspace or membership
// lookup that could not be completed.
const codeWorkspaceLookupFailed = "workspace_lookup_failed"

// MonthlyAllocationMiddleware lazily ensures the workspace's credit rows exist.
// It reads the plan from context (set by WorkspaceAccessMiddleware) and, for a
// plan that was given without a payment, ensures the credits of the current month
// (EnsureMonthlyAllocation). For a workspace without a plan and for a trial, it
// instead calls ensureStart, which
// gives a workspace the plan and the one-time credits that its creation could not
// (Server.ensureStartPlan). The request continues with the plan that ensureStart
// returns. With billing unconfigured (store is nil or plan is empty), it passes the
// request through.
func MonthlyAllocationMiddleware(store billing.BillingStore, ensureStart func(ctx context.Context, wsID, plan string) string) echo.MiddlewareFunc {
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
			// Both paths are idempotent and fast.
			ctx, plan := c.Request().Context(), billing.Plan(planStr)
			if billing.CreditsForPlan(plan) != 0 {
				if alloc, _ := billing.EnsureMonthlyAllocation(ctx, store, wsID, plan); alloc != nil {
					return next(c)
				}
				// The workspace is in its trial, or its first payment has not
				// arrived. Its credits are those that do not expire.
			}
			c.Set("workspace_plan", ensureStart(ctx, wsID, planStr))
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

// ProjectAccessMiddleware resolves the request's principal (principal.Principal)
// once and sets it on the context, where every judgement on the request reads
// it (principalOf). It resolves, in priority order:
//
//  1. Claim-token sync (pre-membership bootstrap): a claim principal
//     limited to the claimed project, holding what bringing its content
//     needs (principal.ClaimPermissions) and nothing that governs it.
//  2. Project membership: an explicit project_members role template.
//  3. Workspace-role fallback: the user's workspace role, with the workspace's
//     override, for workspace resources and for a project the user holds no
//     membership of.
//
// Deny rules and an API token's scopes narrow the result, and a tool never holds
// review. A token whose scopes cannot be read, or a stored grant whose scope does
// not parse, is refused (403). A store that cannot answer gives a 503 and records
// no denial.
// Routes outside WorkspaceAccessMiddleware (the flat sync routes) are
// resolved through the project's workspace.
func (s *Server) ProjectAccessMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			// 1. Claim-token sync: the claim principal of the single claimed
			// project, which brings its content and governs nothing.
			if claimPID, _ := c.Get("claim_project_id").(string); claimPID != "" {
				setPrincipal(c, principal.ClaimOf(claimPID))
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

			projectID := projectInPath(c)

			// Cross-tenant guard (fail-closed). When the path names a workspace
			// (WorkspaceAccessMiddleware set workspace_id from :ws), the
			// addressed project MUST belong to it. Without this check an
			// owner or admin of workspace A could reach a project of workspace
			// B through /api/v1/<A>/<B-project-id>, on their role in A. The
			// flat sync and convergence groups carry no workspace and derive it
			// from the project (workspaceRoleFallback). The answer is 404, so
			// it does not reveal that the project exists.

			// An id that is no project's falls through to the workspace role,
			// and its handler answers not found. Any other store error refuses,
			// so a transient error cannot reopen the hole.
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
						// The project could not be read, so its workspace is unknown.
						// The request stops here and asks for another try.
						_ = permissionsUnavailable(c, err)
						return nil
					}
				}
			}

			wsID, _ := c.Get("workspace_id").(string)
			wsRole, _ := c.Get("workspace_role").(platauth.Role)
			p, err := s.resolvePrincipal(ctx, requestPrincipal(c, principal.Request{
				UserID: userID, ProjectID: projectID, WorkspaceID: wsID, Role: wsRole,
			}))
			if errors.Is(err, principal.ErrUnreadableScope) {
				slog.WarnContext(ctx, "api token scopes unreadable; refusing",
					"path", c.Path(), "reference", requestID(c), "error", err)
				return c.JSON(http.StatusForbidden, ErrorResponse{
					Error: "the api token's scopes cannot be read; issue a new token", Code: codeTokenScopesUnreadable,
				})
			}
			if principal.Unresolved(err) {
				_ = permissionsUnavailable(c, err)
				return nil
			}
			// An API token works only in the workspace it was minted in; a
			// project of another is not found.
			if tokenWS := requestTokenWorkspace(c); tokenWS != "" && p.WorkspaceID != tokenWS {
				return c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found"})
			}
			if errors.Is(err, principal.ErrNoMember) && p.TokenID != "" && projectID != "" {
				// No scope of the token reaches this project, so to the
				// token the project does not exist.
				return c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found"})
			}
			setPrincipal(c, p)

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

// projectInPath is the project a request's path names, empty on a route that
// names none. The project is the segment after the workspace (/:ws/:id) or
// after /projects. The :id of /jobs/:id, /voice-profiles/:id and their like is
// that resource's own: read as a project it would let a caller name a project
// of theirs there and be judged by what they hold on it.
func projectInPath(c *echo.Context) string {
	before, _, named := strings.Cut(c.Path(), "/:id")
	if !named || !(strings.HasSuffix(before, "/:ws") || strings.HasSuffix(before, "/projects")) {
		return ""
	}
	return c.Param("id")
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
	p, ok := principalOf(c)
	if !ok {
		s.emitAuthzDenied(c, perm, "no_permission_context")
		return deny(c, "permission context not resolved")
	}
	if !p.Holds(principal.Need{Permission: perm}) {
		return s.denyLacking(c, perm)
	}
	return nil
}

// denyLacking refuses a principal that does not hold perm where the request needs
// it, and records the denial.
func (s *Server) denyLacking(c *echo.Context, perm platauth.Permission) error {
	s.emitAuthzDenied(c, perm, "insufficient_permissions")
	return deny(c, "insufficient project permissions")
}

// emitAuthzDenied records an authorization denial for an authenticated caller.
// Anonymous/unauthenticated probes are not recorded (no actor to attribute).
func (s *Server) emitAuthzDenied(c *echo.Context, perm platauth.Permission, reason string) {
	if actor, _ := c.Get("user_id").(string); actor == "" {
		return
	}
	s.emitAudit(c, auditEvent{
		Type:      platev.EventAuthzDenied,
		ProjectID: projectInPath(c),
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
	if p, _ := principalOf(c); p.ReachesLanguage(locale) {
		return nil
	}
	return deny(c, "no access to language: "+locale)
}

// hasPermission is requirePermission as a predicate: it answers the same
// question without writing a 403 or recording a denial.
func hasPermission(c *echo.Context, perm platauth.Permission) bool {
	p, ok := principalOf(c)
	return ok && p.Holds(principal.Need{Permission: perm})
}

// allowsLanguage is requireLanguagePermission as a predicate: it answers the
// same question without writing a 403 or recording a denial. A batch route
// uses it where one block's refusal must be recorded against that block
// instead of answering for the whole request.
func allowsLanguage(c *echo.Context, perm platauth.Permission, locale string) bool {
	if !hasPermission(c, perm) {
		return false
	}
	p, _ := principalOf(c)
	return p.ReachesLanguage(locale)
}

// callerReach is the part of the content the caller's grants reach on this
// request, for the surfaces that report it and enforce nothing.
func callerReach(c *echo.Context) platauth.CoordinateReach {
	p, _ := principalOf(c)
	return p.Coordinates
}

// containsString reports whether s is present in the slice.
func containsString(slice []string, s string) bool {
	return slices.Contains(slice, s)
}

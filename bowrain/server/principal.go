package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
)

// principalKey is the echo context key the request's principal is held
// under. ProjectAccessMiddleware sets it and SessionGrantMiddleware narrows
// it; nothing else writes it.
const principalKey = "principal"

// codeTokenScopesUnreadable is the error code of a request whose API token's
// scopes do not parse.
const codeTokenScopesUnreadable = "api_token_scopes_unreadable"

// setPrincipal records the request's principal, on the echo context and on
// the request's context, where the review gate finds it for the writes the
// request stores.
func setPrincipal(c *echo.Context, p principal.Principal) {
	c.Set(principalKey, p)
	if req := c.Request(); req != nil {
		c.SetRequest(req.WithContext(principal.WithContext(req.Context(), p)))
	}
}

// principalOf reads the request's principal. ok is false when none was
// resolved: the request is unauthenticated or the route runs outside the
// access middleware, and every judgement then denies.
func principalOf(c *echo.Context) (principal.Principal, bool) {
	p, ok := c.Get(principalKey).(principal.Principal)
	return p, ok
}

// narrowBySession narrows a principal by an agent session's grant, for a
// request on projectID (empty for a workspace resource). A project outside the
// grant's set holds nothing, so requirePermission denies.
func narrowBySession(p principal.Principal, sessionID string, grant *platauth.SessionGrant, projectID string) principal.Principal {
	p.Session = sessionID
	if p.Kind == principal.Person {
		p.Kind = principal.Agent
	}
	if len(grant.ProjectIDs) > 0 && projectID != "" && !slices.Contains(grant.ProjectIDs, projectID) {
		return p.Narrow(0, nil, nil)
	}
	return p.Narrow(grant.Permissions, grant.Languages, nil)
}

// principalAt is the request's principal resolved on another project of the
// request's workspace than the path names: the project a write's effect lands
// in when the body names it, such as a concept limited to one project created
// through a workspace route. Every narrowing the request's own principal
// carries applies again: the token's scopes and the session's grant. An empty
// projectID is the request's own principal. A project outside the workspace
// is principal.ErrNoMember, as is a request with no principal. Other errors
// are reads that failed (principal.Unresolved).
func (s *Server) principalAt(c *echo.Context, projectID string) (principal.Principal, error) {
	own, ok := principalOf(c)
	if !ok {
		return own, principal.ErrNoMember
	}
	if projectID == "" || projectID == own.ProjectID {
		return own, nil
	}
	if s.AuthStore == nil {
		// A deployment with no auth store resolves nobody: the principal the
		// request carries stands, as it does for every other check.
		return own, nil
	}
	if s.ContentStore == nil || own.UserID == "" {
		return principal.Principal{}, principal.ErrNoMember
	}
	ctx := c.Request().Context()
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return principal.Principal{}, fmt.Errorf("read the project: %w", err)
	}
	if err != nil || proj == nil || own.WorkspaceID == "" || proj.WorkspaceID != own.WorkspaceID {
		return principal.Principal{}, principal.ErrNoMember
	}
	role, _ := c.Get("workspace_role").(platauth.Role)
	plan, _ := c.Get("workspace_plan").(string)
	p, err := s.resolvePrincipal(ctx, requestPrincipal(c, principal.Request{
		UserID: own.UserID, ProjectID: projectID, WorkspaceID: own.WorkspaceID, Role: role, Plan: plan,
	}))
	if err != nil {
		return principal.Principal{}, err
	}
	if own.Session != "" && s.SessionStore != nil {
		grant, err := GetSessionGrant(ctx, s.SessionStore, own.Session)
		if err != nil || grant == nil {
			return principal.Principal{}, principal.ErrNoMember
		}
		p = narrowBySession(p, own.Session, grant, projectID)
	}
	return p, nil
}

// viewableProjects reports, for a project of the request's workspace, whether
// the caller may view its content. Each project resolves once per request; a
// project outside the workspace, or one whose permissions cannot be read,
// counts as not viewable.
func (s *Server) viewableProjects(c *echo.Context) func(projectID string) bool {
	seen := map[string]bool{}
	return func(projectID string) bool {
		if v, ok := seen[projectID]; ok {
			return v
		}
		p, err := s.principalAt(c, projectID)
		v := err == nil && p.Project.Has(platauth.PermViewContent)
		seen[projectID] = v
		return v
	}
}

// requireLandingPermission verifies that the request's principal holds perm
// where a write's effect lands: on projectID, a project of the request's
// workspace, or, for an empty projectID, on the request's own resource. It
// answers as requirePermission does, and a project outside the workspace is
// denied. Permissions that could not be read are a 503 and no denial.
func (s *Server) requireLandingPermission(c *echo.Context, projectID string, perm platauth.Permission) error {
	if projectID == "" {
		return s.requirePermission(c, perm)
	}
	p, err := s.principalAt(c, projectID)
	if principal.Unresolved(err) {
		return permissionsUnavailable(c, err)
	}
	if err != nil {
		s.emitAuthzDenied(c, perm, "no_permission_context")
		return deny(c, "no permission on project "+projectID)
	}
	if !p.Project.Has(perm) {
		s.emitAuthzDenied(c, perm, "insufficient_permissions")
		return deny(c, "insufficient project permissions")
	}
	// The write is recorded and judged as the principal on that project.
	c.SetRequest(c.Request().WithContext(principal.WithContext(c.Request().Context(), p)))
	return nil
}

// callerLanguages are the languages the caller's language-scoped permissions
// reach on this request; empty means every language.
func callerLanguages(c *echo.Context) []string {
	p, _ := principalOf(c)
	return p.Languages
}

// callerPermissions is what the caller may do on this request's project, or
// in the workspace for a workspace resource. No principal holds nothing.
func callerPermissions(c *echo.Context) platauth.Permission {
	p, _ := principalOf(c)
	return p.Project
}

// requestPrincipal fills a principal request with the identity the auth
// middleware recorded: the tool and token of an API token, and its scopes.
func requestPrincipal(c *echo.Context, req principal.Request) principal.Request {
	if tool, _ := c.Get(toolNameKey).(string); tool != "" {
		req.Tool = tool
	}
	if id, _ := c.Get("api_token_id").(string); id != "" {
		req.TokenID = id
		req.Scopes, _ = c.Get("api_token_scopes").(string)
		req.ScopesRead = true
		req.TokenWorkspace = requestTokenWorkspace(c)
	}
	return req
}

// requestTokenWorkspace is the workspace the request's API token was minted
// in, empty for a request without one. A token works only there.
func requestTokenWorkspace(c *echo.Context) string {
	if t, _ := c.Get(apiTokenKey).(*platauth.APIToken); t != nil {
		return t.WorkspaceID
	}
	return ""
}

// principals is the server's principal resolver.
func (s *Server) principals() *principal.Resolver {
	r := &principal.Resolver{}
	if s.AuthStore != nil {
		r.Store = s.AuthStore
	}
	if s.ContentStore != nil {
		r.WorkspaceOf = func(ctx context.Context, projectID string) (string, error) {
			proj, err := s.ContentStore.GetProject(ctx, projectID)
			if err != nil {
				return "", err
			}
			return proj.WorkspaceID, nil
		}
	}
	return r
}

// resolvePrincipal resolves a principal on the server's stores.
func (s *Server) resolvePrincipal(ctx context.Context, req principal.Request) (principal.Principal, error) {
	return s.principals().Resolve(ctx, req)
}

package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
)

// principalKey is the echo context key the request's principal is held
// under. ProjectAccessMiddleware sets it; nothing else writes it.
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

// principalAt is the request's principal resolved on another project of the
// request's workspace than the path names: the project a write's effect lands
// in when the body names it, such as a concept limited to one project created
// through a workspace route. The token's scopes narrow it as they narrow the
// request's own principal. An empty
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
	return p, nil
}

// principalsIn is principalAt for a request that asks about many projects, each
// of them one the caller knows to be in the request's workspace. The first
// question about another project than the request's own reads what the
// principal holds in all of them.
func (s *Server) principalsIn(c *echo.Context) func(projectID string) (principal.Principal, error) {
	own, ok := principalOf(c)
	var at func(projectID string) (principal.Principal, error)
	return func(projectID string) (principal.Principal, error) {
		switch {
		case !ok:
			return own, principal.ErrNoMember
		case projectID == "" || projectID == own.ProjectID || s.AuthStore == nil:
			return own, nil
		}
		if at == nil {
			role, _ := c.Get("workspace_role").(platauth.Role)
			plan, _ := c.Get("workspace_plan").(string)
			read, err := s.principals().InWorkspace(c.Request().Context(), requestPrincipal(c, principal.Request{
				UserID: own.UserID, WorkspaceID: own.WorkspaceID, Role: role, Plan: plan,
			}))
			if err != nil {
				return principal.Principal{}, err
			}
			at = read
		}
		p, err := at(projectID)
		if err != nil {
			return principal.Principal{}, err
		}
		return p, nil
	}
}

// viewableProjects reports, for a project of the request's workspace, whether
// the caller may view its content. Each project resolves once per request; a
// project outside the workspace, or one whose permissions cannot be read,
// counts as not viewable.
func (s *Server) viewableProjects(c *echo.Context) func(projectID string) bool {
	at := s.principalByProject(c)
	return func(projectID string) bool {
		p, err := at(projectID)
		return err == nil && p.Project.Has(platauth.PermViewContent)
	}
}

// principalByProject is principalAt for a request that judges several things
// by the projects they belong to. Each project resolves once.
func (s *Server) principalByProject(c *echo.Context) func(projectID string) (principal.Principal, error) {
	type answer struct {
		p   principal.Principal
		err error
	}
	seen := map[string]answer{}
	return func(projectID string) (principal.Principal, error) {
		a, ok := seen[projectID]
		if !ok {
			a.p, a.err = s.principalAt(c, projectID)
			seen[projectID] = a
		}
		return a.p, a.err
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
		return deny(c, "insufficient project permissions")
	}
	if !p.Project.Has(perm) {
		s.emitAuthzDenied(c, perm, "insufficient_permissions")
		return deny(c, "insufficient project permissions")
	}
	// The write is recorded and judged as the principal on that project.
	c.SetRequest(c.Request().WithContext(principal.WithContext(c.Request().Context(), p)))
	return nil
}

// requireNamedProject is requireLandingPermission for a project the caller
// names in a query parameter or a body. A caller who holds neither perm nor
// view_content there gets the 404 of a project that does not exist, so the
// answer does not tell that the project is there.
func (s *Server) requireNamedProject(c *echo.Context, projectID string, perm platauth.Permission) error {
	if projectID != "" {
		p, err := s.principalAt(c, projectID)
		if principal.Unresolved(err) {
			return permissionsUnavailable(c, err)
		}
		if err != nil || !p.Project.Has(perm) && !p.Project.Has(platauth.PermViewContent) {
			return s.notInView(c, perm, "project not found")
		}
	}
	return s.requireLandingPermission(c, projectID, perm)
}

// requireInView verifies that the caller may view the content of the project
// a thing belongs to: a job, a task, a connector, which a path names by the
// thing's own id. An empty projectID is a thing of the workspace. To any other
// caller the thing does not exist: missing is the message its route gives for
// an unknown id, and both get it as a 404.
func (s *Server) requireInView(c *echo.Context, projectID, missing string) error {
	p, err := s.principalAt(c, projectID)
	if principal.Unresolved(err) {
		return permissionsUnavailable(c, err)
	}
	if err != nil || !p.Project.Has(platauth.PermViewContent) {
		return s.notInView(c, platauth.PermViewContent, missing)
	}
	return nil
}

// notInView answers a caller who may not view what the request names as an id
// that does not exist is answered, and records the denial.
func (s *Server) notInView(c *echo.Context, perm platauth.Permission, missing string) error {
	s.emitAuthzDenied(c, perm, "not_in_view")
	_ = notFound(c, missing)
	return errAccessDenied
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

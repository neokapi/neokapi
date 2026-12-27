package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/apierror"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/principal"
)

// The MCP endpoint and the gRPC service answer outside the REST middleware.
// A caller there is resolved and judged here, with the principal resolver and
// the judgement the REST routes use.

// caller is who signed in to a call: the member, and the API token the JWT
// was exchanged for or the request carried.
type caller struct {
	userID, tokenID string
	// sessionID is the sign-in a person's session JWT belongs to, and until
	// the time the JWT expires. An open connection is held to them
	// (mayKeepOpen).
	sessionID string
	until     time.Time
	// claim is the hash of the claim token a request on an unclaimed project
	// carried. Such a caller names no member.
	claim string
	// path names the surface and the call in an audit line.
	path string
}

// callerOf is who signed in to a request, as the middleware read it.
func callerOf(c *echo.Context) caller {
	who := caller{path: c.Path()}
	who.userID, _ = c.Get("user_id").(string)
	who.tokenID, _ = c.Get("api_token_id").(string)
	who.sessionID, _ = c.Get(sessionIDKey).(string)
	who.until, _ = c.Get(sessionUntilKey).(time.Time)
	who.claim, _ = c.Get(claimTokenKey).(string)
	return who
}

// claimTokenKey is the echo context key of the hash of the claim token that
// authenticated the request.
const claimTokenKey = "claim_token"

// resolveCaller resolves what a caller may do on projectID in workspaceID,
// or on the workspace for an empty projectID, as WorkspaceAccessMiddleware
// and ProjectAccessMiddleware resolve a request. Someone who is no member of
// the workspace is principal.ErrNoMember. A token that no longer stands or
// whose scopes cannot be read, and a store that cannot answer, are errors.
func (s *Server) resolveCaller(ctx context.Context, who caller, workspaceID, projectID string) (principal.Principal, error) {
	req, err := s.callerRequest(ctx, who, workspaceID)
	if err != nil {
		return principal.Principal{}, err
	}
	req.ProjectID = projectID
	p, err := s.resolvePrincipal(ctx, req)
	if err != nil {
		return principal.Principal{}, err
	}
	return p, nil
}

// callerRequest is what a caller's permissions in workspaceID are resolved
// from. Its errors are resolveCaller's.
func (s *Server) callerRequest(ctx context.Context, who caller, workspaceID string) (principal.Request, error) {
	if s.AuthStore == nil || workspaceID == "" || who.userID == "" {
		return principal.Request{}, principal.ErrNoMember
	}
	m, err := s.AuthStore.GetMembership(ctx, workspaceID, who.userID)
	switch {
	case errors.Is(err, sql.ErrNoRows), err == nil && m == nil:
		return principal.Request{}, principal.ErrNoMember
	case err != nil:
		return principal.Request{}, fmt.Errorf("the workspace membership could not be read; try again: %w", err)
	}
	// The plan can suspend permissions, so resolving without it would keep them.
	w, err := s.AuthStore.GetWorkspace(ctx, workspaceID)
	if err != nil {
		return principal.Request{}, fmt.Errorf("the project's workspace could not be read; try again: %w", err)
	}
	req := principal.Request{UserID: who.userID, WorkspaceID: workspaceID, Role: m.Role, Plan: w.Plan}
	if who.tokenID != "" {
		claims := &platauth.Claims{TokenID: who.tokenID}
		claims.Subject = who.userID
		t, err := exchangedToken(ctx, claims, s.AuthStore)
		if err != nil {
			return principal.Request{}, err
		}
		req.TokenID, req.Scopes, req.ScopesRead, req.TokenWorkspace = t.ID, t.Scopes, true, t.WorkspaceID
		if t.IsTool() {
			req.Tool = t.ToolName
		}
	}
	return req, nil
}

// errOutOfView refuses a caller who may not view the content of the project a
// call names. It is a principal.ErrNoMember: each surface answers it as a
// project that does not exist.
var errOutOfView = fmt.Errorf("%w: the project's content is out of view", principal.ErrNoMember)

// authorizeCaller resolves the caller (resolveCaller) and refuses one who
// may not view the project (errOutOfView) or does not hold need
// (principal.ErrNotPermitted), recording the denial as requirePermission
// records it.
func (s *Server) authorizeCaller(ctx context.Context, who caller, workspaceID, projectID string, need principal.Need) (principal.Principal, error) {
	p, err := s.resolveCaller(ctx, who, workspaceID, projectID)
	if err != nil {
		return p, err
	}
	if projectID != "" && !p.Project.Has(platauth.PermViewContent) {
		s.recordCallerDenied(ctx, who, workspaceID, projectID, platauth.PermViewContent)
		return p, errOutOfView
	}
	if p.Suspended&need.Permission != 0 {
		s.recordCallerSuspended(ctx, who, workspaceID, projectID, need.Permission)
		return p, fmt.Errorf("%w: %s", principal.ErrNotPermitted, apierror.MessageFor(codeOnlyOwnerEdits, nil))
	}
	if !p.Holds(need) {
		s.recordCallerDenied(ctx, who, workspaceID, projectID, need.Permission)
		return p, fmt.Errorf("%w: needs %s", principal.ErrNotPermitted, need.Permission)
	}
	return p, nil
}

// actingAs returns ctx naming the principal as who writes, and the tool a
// tool token acts as, so stored changes are attributed to them and the review
// gate judges the writes as theirs.
func actingAs(ctx context.Context, p principal.Principal) context.Context {
	ctx = platev.WithActor(ctx, p.UserID, platev.ActorNameFromContext(ctx))
	if p.IsTool() {
		ctx = platev.WithTool(ctx, platev.Tool{Name: p.Tool, TokenID: p.TokenID})
	}
	return principal.WithContext(ctx, p)
}

// recordCallerDenied files the audit line of a refused call, as
// emitAuthzDenied files a request's.
func (s *Server) recordCallerDenied(ctx context.Context, who caller, workspaceID, projectID string, perm platauth.Permission) {
	s.publishCallerAudit(ctx, who, platev.Event{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		Effect:      "deny",
		Data: map[string]string{
			"required_permission": perm.String(),
			"reason":              "insufficient_permissions",
			"path":                who.path,
		},
	})
}

// recordCallerSuspended files the audit line of a call that needs a permission
// which the workspace's plan suspends, as requirePermission files a request's.
func (s *Server) recordCallerSuspended(ctx context.Context, who caller, workspaceID, projectID string, perm platauth.Permission) {
	s.publishCallerAudit(ctx, who, platev.Event{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		Effect:      effectSuspended,
		Data:        suspendedData(perm, who.path),
	})
}

// codeOnlyOwnerEdits refuses a change of the voice or the terms to a person whose
// permission for it the workspace's plan suspends.
const codeOnlyOwnerEdits = "only_owner_edits"

// effectSuspended is the effect in the audit line of such a refusal.
const effectSuspended = "suspend"

// mcpPath is the route of the server MCP in an audit line.
const mcpPath = "/mcp/*"

func suspendedData(perm platauth.Permission, path string) map[string]string {
	return map[string]string{
		"required_permission": perm.String(),
		"reason":              codeOnlyOwnerEdits,
		"path":                path,
	}
}

// publishCallerAudit publishes an authorization event about a caller. The
// actor's name and the request's id, address and user agent come from the
// context, as the store's events read them.
func (s *Server) publishCallerAudit(ctx context.Context, who caller, ev platev.Event) {
	if s.EventBus == nil || who.userID == "" {
		return
	}
	if name := platev.ActorNameFromContext(ctx); name != "" && platev.ActorFromContext(ctx) == who.userID {
		ev.Data["actor_name"] = name
	}
	meta := platev.RequestMetaFromContext(ctx)
	ev.Type, ev.Source, ev.Actor = platev.EventAuthzDenied, "server", who.userID
	ev.RequestID, ev.IP, ev.UserAgent = meta.RequestID, meta.IP, meta.UserAgent
	s.EventBus.Publish(ev)
}

// verifyExchangedToken checks the API token a JWT was exchanged for, as
// setClaimsOnContext does for a REST request: it still stands and its scopes
// read. A JWT from a person's own sign-in passes.
func verifyExchangedToken(ctx context.Context, claims *platauth.Claims, authStore auth.AuthStore) error {
	if claims.TokenID == "" {
		return nil
	}
	t, err := exchangedToken(ctx, claims, authStore)
	if err == nil && t.Scopes != "" {
		if _, serr := platauth.ParseScopes(t.Scopes); serr != nil {
			err = fmt.Errorf("%w: %w", errUnreadableScopes, serr)
		}
	}
	if err != nil {
		slog.WarnContext(ctx, "exchanged token refused", "token_id", claims.TokenID, "error", err)
	}
	return err
}

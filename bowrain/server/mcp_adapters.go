package server

import (
	"context"
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
	mcpserver "github.com/neokapi/neokapi/bowrain/server/mcp"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms"
)

// eventTrackerAdapter bridges analytics.PostHogClient → mcpserver.EventTracker.
type eventTrackerAdapter struct {
	client *analytics.PostHogClient
}

func (a *eventTrackerAdapter) TrackEvent(userID, event string, properties map[string]any) {
	a.client.CaptureEvent(userID, event, properties)
}

// mcpMembershipAdapter bridges auth.AuthStore → mcpserver.MembershipChecker so
// workspace-scoped MCP tools validate the caller's membership in the
// client-supplied workspace_id rather than trusting it.
type mcpMembershipAdapter struct {
	auth auth.AuthStore
	// s resolves a member's permissions as the HTTP routes do
	// (WorkspaceGrant). Without it no write tool is admitted.
	s *Server
}

// WorkspaceGrant resolves what userID may do in workspaceID: the principal's
// workspace permissions, as a workspace route resolves them (principal.Resolver:
// the role, the workspace's override, deny rules, custody), narrowed by the
// scopes of the API token tokenID when the caller's JWT was exchanged for one.
// A token that no longer stands, or whose scopes cannot be read, refuses the
// call.
func (a *mcpMembershipAdapter) WorkspaceGrant(ctx context.Context, workspaceID, userID, tokenID string) (mcpserver.WorkspaceGrant, error) {
	if a.auth == nil || a.s == nil || workspaceID == "" || userID == "" {
		return mcpserver.WorkspaceGrant{}, errors.New("no permissions to resolve")
	}
	m, err := a.auth.GetMembership(ctx, workspaceID, userID)
	if err != nil || m == nil {
		return mcpserver.WorkspaceGrant{}, fmt.Errorf("not a member of workspace %s", workspaceID)
	}
	req := principal.Request{UserID: userID, WorkspaceID: workspaceID, Role: m.Role}
	if tokenID != "" {
		claims := &platauth.Claims{TokenID: tokenID}
		claims.Subject = userID
		t, err := exchangedToken(ctx, claims, a.auth)
		if err != nil {
			return mcpserver.WorkspaceGrant{}, err
		}
		req.TokenID, req.Scopes, req.ScopesRead = t.ID, t.Scopes, true
		if t.IsTool() {
			req.Tool = t.ToolName
		}
	}
	p, err := a.s.resolvePrincipal(ctx, req)
	if err != nil {
		return mcpserver.WorkspaceGrant{}, err
	}
	grant := mcpserver.WorkspaceGrant{Permissions: p.Workspace, Principal: &p}
	if p.IsTool() {
		grant.Tool, grant.TokenID = p.Tool, p.TokenID
	}
	return grant, nil
}

// VerifyAPIToken authenticates an API token for the MCP endpoint, as
// AuthMiddleware authenticates one for a REST route: it must be held, not
// lapsed, with scopes that read, and issued by a known user.
func (a *mcpMembershipAdapter) VerifyAPIToken(ctx context.Context, token string) (mcpserver.APITokenIdentity, error) {
	if a.auth == nil {
		return mcpserver.APITokenIdentity{}, errors.New("no api tokens to verify")
	}
	t, user, err := lookupAPIToken(ctx, a.auth, token)
	if err != nil {
		return mcpserver.APITokenIdentity{}, err
	}
	id := mcpserver.APITokenIdentity{UserID: user.ID, TokenID: t.ID, Email: user.Email, Name: user.Name}
	if t.ExpiresAt != nil {
		id.Expires = *t.ExpiresAt
	}
	return id, nil
}

func (a *mcpMembershipAdapter) IsMember(ctx context.Context, workspaceID, userID string) bool {
	if a.auth == nil || workspaceID == "" || userID == "" {
		return false
	}
	m, err := a.auth.GetMembership(ctx, workspaceID, userID)
	return err == nil && m != nil
}

// MemberWorkspaces lists the ids of the workspaces userID belongs to.
func (a *mcpMembershipAdapter) MemberWorkspaces(ctx context.Context, userID string) ([]string, error) {
	if a.auth == nil || userID == "" {
		return nil, nil
	}
	workspaces, err := a.auth.ListWorkspaces(ctx, userID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(workspaces))
	for _, ws := range workspaces {
		ids = append(ids, ws.ID)
	}
	return ids, nil
}

// mcpWorkspaceDefaultAdapter bridges auth.AuthStore → voicescope.WorkspaceDefault
// so the MCP scoring tools resolve the workspace-level default voice
// profile (the base rung of the ladder) from the workspace record.
type mcpWorkspaceDefaultAdapter struct {
	auth auth.AuthStore
}

func (a *mcpWorkspaceDefaultAdapter) WorkspaceVoiceProfileID(ctx context.Context, workspaceID string) (string, error) {
	if a.auth == nil || workspaceID == "" {
		return "", nil
	}
	ws, err := a.auth.GetWorkspace(ctx, workspaceID)
	if err != nil || ws == nil {
		return "", err
	}
	return ws.VoiceProfileID, nil
}

// memoryResolverAdapter bridges workspaceStores → MCPServer.MemoryResolver.
type memoryResolverAdapter struct {
	ws *workspaceStores
}

func (a *memoryResolverAdapter) GetMemory(workspaceID string) (memory.Store, error) {
	return a.ws.getMemory(context.Background(), workspaceID)
}

// tbResolverAdapter bridges workspaceStores → MCPServer.TermsResolver. The MCP
// tools name a workspace by id and the terms stores are keyed by slug, so the
// id is resolved to its slug first; a name that resolves to none is taken as
// the slug itself.
type tbResolverAdapter struct {
	s *Server
}

func (a *tbResolverAdapter) GetTB(workspaceID string) (terms.Store, error) {
	slug := a.s.workspaceSlug(context.Background(), "", workspaceID)
	if slug == "" {
		slug = workspaceID
	}
	return a.s.wsStores.getTerms(context.Background(), slug)
}

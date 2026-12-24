package server

import (
	"context"
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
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
	// s resolves and judges a member as the HTTP routes do (Authorize).
	// Without it no call is admitted.
	s *Server
}

// Authorize resolves the caller with the resolver the HTTP routes use and
// judges what the call needs (authorizeCaller).
func (a *mcpMembershipAdapter) Authorize(ctx context.Context, c mcpserver.Call) (principal.Principal, error) {
	if a.s == nil {
		return principal.Principal{}, errors.New("no permissions to resolve")
	}
	who := caller{userID: c.UserID, tokenID: c.TokenID, path: mcpPath}
	p, err := a.s.authorizeCaller(ctx, who, c.WorkspaceID, c.ProjectID, c.Need)
	return p, callerRefusal(ctx, err)
}

// callerRefusal is err as a refusal when it says that the caller's token or
// grant does not stand, which only they or an admin can change. Any other error
// is left as it is, a read that failed included.
func callerRefusal(ctx context.Context, err error) error {
	switch {
	case err == nil:
		return nil
	case scopeUnreadable(ctx, err), errors.Is(err, errUnreadableScopes), errors.Is(err, principal.ErrUnreadableScope):
		return refusal.Newf("%s", scopeUnreadableMessage)
	case errors.Is(err, errExchangedToken), errors.Is(err, errAPITokenUnknown):
		return refusal.New("invalid token")
	case errors.Is(err, errAPITokenExpired):
		return refusal.New("api token expired")
	case errors.Is(err, errAPITokenUser):
		return refusal.New("token user not found")
	}
	return err
}

// VerifyExchangedToken checks the API token a JWT was exchanged for, as
// AuthMiddleware checks it for a REST route.
func (a *mcpMembershipAdapter) VerifyExchangedToken(ctx context.Context, claims *platauth.Claims) error {
	return callerRefusal(ctx, verifyExchangedToken(ctx, claims, a.auth))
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
		return mcpserver.APITokenIdentity{}, callerRefusal(ctx, err)
	}
	id := mcpserver.APITokenIdentity{UserID: user.ID, TokenID: t.ID, Email: user.Email, Name: user.Name}
	if t.ExpiresAt != nil {
		id.Expires = *t.ExpiresAt
	}
	return id, nil
}

// IsMember reports whether userID belongs to workspaceID, and, with the API
// token tokenID, whether the token was minted there. A token that no longer
// stands reaches no workspace.
func (a *mcpMembershipAdapter) IsMember(ctx context.Context, workspaceID, userID, tokenID string) (bool, error) {
	if a.auth == nil || workspaceID == "" || userID == "" {
		return false, nil
	}
	if tokenID != "" {
		ws, err := a.tokenWorkspace(ctx, userID, tokenID)
		switch {
		case errors.Is(err, errExchangedToken):
			return false, nil
		case err != nil:
			return false, err
		case ws != workspaceID:
			return false, nil
		}
	}
	m, err := a.auth.GetMembership(ctx, workspaceID, userID)
	if err != nil && !noSuch(err) {
		return false, fmt.Errorf("read the membership: %w", err)
	}
	return err == nil && m != nil, nil
}

// InView lists the projects of workspaceID whose content the caller may view,
// as the lists of the REST routes are limited to them (callerInView).
func (a *mcpMembershipAdapter) InView(ctx context.Context, workspaceID, userID, tokenID string) (mcpserver.InView, error) {
	if a.s == nil {
		return mcpserver.InView{}, errors.New("no permissions to resolve")
	}
	v, err := a.s.callerInView(ctx, caller{userID: userID, tokenID: tokenID, path: mcpPath}, workspaceID)
	return mcpserver.InView{Projects: v.projects, All: v.all}, callerRefusal(ctx, err)
}

// MemberWorkspaces lists the ids of the workspaces userID belongs to. With
// the API token tokenID it lists only the token's workspace.
func (a *mcpMembershipAdapter) MemberWorkspaces(ctx context.Context, userID, tokenID string) ([]string, error) {
	if a.auth == nil || userID == "" {
		return nil, nil
	}
	tokenWS := ""
	if tokenID != "" {
		ws, err := a.tokenWorkspace(ctx, userID, tokenID)
		if err != nil {
			return nil, callerRefusal(ctx, err)
		}
		tokenWS = ws
	}
	workspaces, err := a.auth.ListWorkspaces(ctx, userID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(workspaces))
	for _, ws := range workspaces {
		if tokenWS != "" && ws.ID != tokenWS {
			continue
		}
		ids = append(ids, ws.ID)
	}
	return ids, nil
}

// tokenWorkspace is the workspace userID's API token tokenID was minted in,
// checked as AuthMiddleware checks a token a JWT was exchanged for.
func (a *mcpMembershipAdapter) tokenWorkspace(ctx context.Context, userID, tokenID string) (string, error) {
	claims := &platauth.Claims{TokenID: tokenID}
	claims.Subject = userID
	t, err := exchangedToken(ctx, claims, a.auth)
	if err != nil {
		return "", err
	}
	return t.WorkspaceID, nil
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
	s *Server
}

func (a *memoryResolverAdapter) GetMemory(workspaceID string) (memory.Store, error) {
	name, err := a.s.storeName(context.Background(), workspaceID)
	if err != nil {
		return nil, err
	}
	return a.s.wsStores.getMemory(context.Background(), name)
}

// tbResolverAdapter bridges workspaceStores → MCPServer.TermsResolver.
type tbResolverAdapter struct {
	s *Server
}

func (a *tbResolverAdapter) GetTB(workspaceID string) (terms.Store, error) {
	name, err := a.s.storeName(context.Background(), workspaceID)
	if err != nil {
		return nil, err
	}
	return a.s.wsStores.getTerms(context.Background(), name)
}

// storeName is the name workspaceStores holds a workspace's stores under. The
// MCP tools name a workspace by id and the stores are keyed by slug. A name
// that resolves to none is taken as the slug itself. A workspace that could not
// be read is an error: under its id there is no store, or an empty one.
func (s *Server) storeName(ctx context.Context, workspaceID string) (string, error) {
	if s.AuthStore == nil || workspaceID == "" {
		return workspaceID, nil
	}
	ws, err := s.AuthStore.GetWorkspace(ctx, workspaceID)
	if err != nil && !noSuch(err) {
		return "", fmt.Errorf("read workspace %s: %w", workspaceID, err)
	}
	if err != nil || ws == nil || ws.Slug == "" {
		return workspaceID, nil
	}
	return ws.Slug, nil
}

package mcp

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
)

// fakeMembership answers for members, who hold permissions, or everything
// when permissions is nil. It finds no project for one who may not view it.
type fakeMembership struct {
	members     map[string]bool
	permissions *platauth.Permission
}

func (f *fakeMembership) Authorize(_ context.Context, c Call) (principal.Principal, error) {
	if !f.members[c.WorkspaceID+"/"+c.UserID] {
		return principal.Principal{}, principal.ErrNoMember
	}
	held := platauth.PermAll
	if f.permissions != nil {
		held = *f.permissions
	}
	p := principal.Principal{
		Kind: principal.Person, UserID: c.UserID, WorkspaceID: c.WorkspaceID, ProjectID: c.ProjectID,
		Project: held, Workspace: held,
	}
	if c.ProjectID != "" && !held.Has(platauth.PermViewContent) {
		return p, principal.ErrNoMember
	}
	if !p.Holds(c.Need) {
		return p, principal.ErrNotPermitted
	}
	return p, nil
}

// InView is every project for someone who holds view_content, and none for
// anybody else.
func (f *fakeMembership) InView(_ context.Context, ws, uid, _ string) (InView, error) {
	viewer := f.permissions == nil || f.permissions.Has(platauth.PermViewContent)
	return InView{All: f.members[ws+"/"+uid] && viewer}, nil
}

func (f *fakeMembership) IsMember(_ context.Context, ws, uid, _ string) (bool, error) {
	return f.members[ws+"/"+uid], nil
}

func (f *fakeMembership) MemberWorkspaces(_ context.Context, uid, _ string) ([]string, error) {
	var out []string
	for key, member := range f.members {
		ws, u, _ := strings.Cut(key, "/")
		if member && u == uid {
			out = append(out, ws)
		}
	}
	sort.Strings(out)
	return out, nil
}

// TestAuthorizeWorkspace verifies workspace-scoped MCP tools validate a
// client-supplied workspace_id against the authenticated principal's membership
// rather than trusting it (no spoofable-field tenant bypass).
func TestAuthorizeWorkspace(t *testing.T) {
	as := func(s *MCPServer, workspaceID, userID string) error {
		_, err := s.authorizeWorkspace(t.Context(), toolCall(callAs(userID), "list_profiles"), workspaceID)
		return err
	}

	// No membership checker configured (single-user / no-auth): always allowed.
	open := &MCPServer{}
	require.NoError(t, as(open, "ws-a", "user-a"))
	require.NoError(t, as(open, "", ""))

	// With a checker, only members of the named workspace pass.
	s := &MCPServer{membership: &fakeMembership{members: map[string]bool{"ws-a/user-a": true}}}
	require.NoError(t, as(s, "ws-a", "user-a"))

	// A spoofed workspace_id the caller does not belong to is rejected.
	require.Error(t, as(s, "ws-b", "user-a"))
	// An unknown principal is rejected.
	require.Error(t, as(s, "ws-a", "user-z"))
	// Missing identity or workspace fails closed.
	require.Error(t, as(s, "ws-a", ""))
	require.Error(t, as(s, "", "user-a"))
}

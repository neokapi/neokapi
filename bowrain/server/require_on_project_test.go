package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/stretchr/testify/require"
)

// TestRequireOnProject: a permission checked for a project named in a request
// body follows the caller's rights on that project. A workspace admin whose
// membership on the project is a narrower role is refused there, though the
// route's own context, which is the workspace's, would allow it.
func TestRequireOnProject(t *testing.T) {
	s, wsID, owner := newRecheckHarness(t)
	projID, _ := seedGovernedProject(t, s, wsID, nil)
	proj, err := s.ContentStore.GetProject(t.Context(), projID)
	require.NoError(t, err)

	addInboxUser(t, s, wsID, "admin-reviewer", platauth.RoleAdmin)
	grantProjectRole(t, s, wsID, projID, "admin-reviewer", "reviewer", nil)

	check := func(user string, role platauth.Role, perm platauth.Permission) error {
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), httptest.NewRecorder())
		c.Set("user_id", user)
		c.Set("workspace_id", wsID)
		c.Set("workspace_role", role)
		if user != "" {
			setPrincipal(c, principal.Principal{Kind: principal.Person, UserID: user, WorkspaceID: wsID, Project: platauth.PermAll, Workspace: platauth.PermAll})
		}
		return s.requireOnProject(c, proj, perm)
	}

	require.NoError(t, check(owner, platauth.RoleOwner, platauth.PermManageConnectors|platauth.PermManageProject),
		"an owner with no project membership has the workspace role's rights")
	require.Error(t, check("admin-reviewer", platauth.RoleAdmin, platauth.PermManageConnectors),
		"an explicit project role decides, and a reviewer may not bind a repository")
	require.Error(t, check("admin-reviewer", platauth.RoleAdmin, platauth.PermManageProject))
	require.Error(t, check("", platauth.RoleOwner, platauth.PermManageConnectors), "no user, no rights")

	// What narrows the caller on the route narrows them on the project.
	require.NoError(t, s.AuthStore.CreateDenyRule(t.Context(), &platauth.DenyRule{
		WorkspaceID: wsID, ProjectID: projID, SubjectType: platauth.DenySubjectUser, SubjectID: owner,
		DeniedPerms: platauth.PermManageConnectors, Reason: "withheld on this project",
	}))
	require.Error(t, check(owner, platauth.RoleOwner, platauth.PermManageConnectors), "a deny rule on the project counts")
	require.NoError(t, check(owner, platauth.RoleOwner, platauth.PermManageProject), "and denies what it names")

	s.AuthStore = unreadableGrants{AuthStore: s.AuthStore}
	require.Error(t, check(owner, platauth.RoleOwner, platauth.PermManageProject),
		"a grant that cannot be read refuses, whatever the workspace role holds")
}

// unreadableGrants is an auth store that cannot read project grants, or with
// only set, those of one project.
type unreadableGrants struct {
	auth.AuthStore
	only string
}

func (g unreadableGrants) ResolveProjectPermissions(ctx context.Context, projectID, userID string) (*platauth.ResolvedPermission, error) {
	if g.only != "" && g.only != projectID {
		return g.AuthStore.ResolveProjectPermissions(ctx, projectID, userID)
	}
	return nil, errors.New("connection reset by peer")
}

// A request signed in with a narrowed token, or run in an agent session, keeps
// that limit on the project a body names.
func TestRequireOnProject_KeepsTheRequestsLimits(t *testing.T) {
	s, wsID, owner := newRecheckHarness(t)
	sessions := NewMemorySessionStore()
	t.Cleanup(func() { _ = sessions.Close() })
	s.SessionStore = sessions
	projID, _ := seedGovernedProject(t, s, wsID, nil)
	proj, err := s.ContentStore.GetProject(t.Context(), projID)
	require.NoError(t, err)

	check := func(scopes string, projects []string) error {
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), httptest.NewRecorder())
		c.Set("user_id", owner)
		c.Set("workspace_id", wsID)
		c.Set("workspace_role", platauth.RoleOwner)
		p := principal.Principal{Kind: principal.Person, UserID: owner, WorkspaceID: wsID, Project: platauth.PermAll, Workspace: platauth.PermAll}
		if scopes != "" {
			c.Set("api_token_id", "t1")
			c.Set("api_token_scopes", scopes)
		}
		if projects != nil {
			p.Session = "session-1"
			require.NoError(t, SetSessionGrant(t.Context(), s.SessionStore, &platauth.SessionGrant{
				SessionID: "session-1", UserID: owner, Permissions: platauth.PermAll,
				ProjectIDs: projects, ExpiresAt: time.Now().Add(time.Hour),
			}))
		}
		setPrincipal(c, p)
		return s.requireOnProject(c, proj, platauth.PermManageConnectors)
	}
	require.NoError(t, check("", nil))
	require.NoError(t, check(`["*"]`, []string{projID}))
	require.Error(t, check(`["read"]`, nil), "the token's scopes")
	require.Error(t, check("", []string{"another-project"}), "the session's projects")
}

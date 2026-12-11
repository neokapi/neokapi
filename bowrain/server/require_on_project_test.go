package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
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
		setCallerPermissions(c, platauth.PermAll)
		return s.requireOnProject(c, proj, perm)
	}

	require.NoError(t, check(owner, platauth.RoleOwner, platauth.PermManageConnectors|platauth.PermManageProject),
		"an owner with no project membership has the workspace role's rights")
	require.Error(t, check("admin-reviewer", platauth.RoleAdmin, platauth.PermManageConnectors),
		"an explicit project role decides, and a reviewer may not bind a repository")
	require.Error(t, check("admin-reviewer", platauth.RoleAdmin, platauth.PermManageProject))
	require.Error(t, check("", platauth.RoleOwner, platauth.PermManageConnectors), "no user, no rights")
}

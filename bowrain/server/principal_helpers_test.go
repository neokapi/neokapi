package server

import (
	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
)

// callerPrincipal is the request's principal, a person with nothing when
// none was set yet.
func callerPrincipal(c *echo.Context) principal.Principal {
	p, ok := principalOf(c)
	if !ok {
		p.Kind = principal.Person
		p.UserID, _ = c.Get("user_id").(string)
		p.WorkspaceID, _ = c.Get("workspace_id").(string)
	}
	return p
}

// setCallerPermissions sets what a test's caller may do, on the project and
// in the workspace, as ProjectAccessMiddleware would have resolved it.
func setCallerPermissions(c *echo.Context, perms platauth.Permission) {
	p := callerPrincipal(c)
	p.Project, p.Workspace = perms, perms
	setPrincipal(c, p)
}

// setCallerLanguages sets the languages a test's caller reaches.
func setCallerLanguages(c *echo.Context, languages []string) {
	p := callerPrincipal(c)
	p.Languages = languages
	setPrincipal(c, p)
}

// setCallerReach sets the coordinates a test's caller reaches.
func setCallerReach(c *echo.Context, reach platauth.CoordinateReach) {
	p := callerPrincipal(c)
	p.Coordinates = reach
	setPrincipal(c, p)
}

// setCallerOnProject sets what a test's caller may do on projectID, as the
// request's principal for that project, so a workspace route that checks a
// permission where a body or record names the project finds it resolved.
func setCallerOnProject(c *echo.Context, projectID string, perms platauth.Permission) {
	p := callerPrincipal(c)
	p.ProjectID = projectID
	p.Project, p.Workspace = perms, perms
	setPrincipal(c, p)
}

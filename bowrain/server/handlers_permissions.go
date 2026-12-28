package server

import (
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
)

// CallerPermissionsResponse reports what the caller may do on one project.
// Languages is the set they are scoped to for the language-scoped permissions
// (translate, review); empty means every language.
type CallerPermissionsResponse struct {
	Permissions []string `json:"permissions"`
	Languages   []string `json:"languages"`
}

// HandleGetCallerPermissions answers with the caller's own effective
// permissions on the project, already resolved by ProjectAccessMiddleware
// (project membership, workspace-role fallback, or claim-token grant, narrowed
// by deny rules, token scopes and what the plan suspends).
//
// It exists so a surface can offer only the actions the server will accept: a
// translator sees no Approve button rather than a 403 after clicking it. It
// reports, and enforces nothing; every handler still gates itself.
//
// GET /:ws/:id/permissions
func (s *Server) HandleGetCallerPermissions(c *echo.Context) error {
	p, ok := principalOf(c)
	if !ok {
		// Fail closed, as requirePermission does: an unresolved context is a
		// caller with nothing, not a caller with everything.
		return c.JSON(http.StatusOK, CallerPermissionsResponse{Permissions: []string{}, Languages: []string{}})
	}
	return c.JSON(http.StatusOK, permissionsOf(p, p.Project))
}

// WorkspacePermissionsResponse reports what the caller may do in a workspace.
type WorkspacePermissionsResponse struct {
	CallerPermissionsResponse
	// SuggestsVoices reports that a change the caller makes to a voice profile
	// stands as a suggestion. A voice belongs to the whole workspace, so the
	// change takes effect only where the caller manages voices in all of it.
	SuggestsVoices bool `json:"suggests_voices"`
	// ReadOnly is there while the workspace is read-only, whatever the caller's
	// permissions are.
	ReadOnly *readOnlyState `json:"read_only,omitempty"`
}

// HandleGetWorkspacePermissions answers with what the caller may do in the
// workspace. Like HandleGetCallerPermissions it reports, and enforces nothing.
//
// GET /:ws/permissions
func (s *Server) HandleGetWorkspacePermissions(c *echo.Context) error {
	p, err := s.admissionPrincipal(c, "")
	if err != nil {
		return serverErr(c, err)
	}
	if p, err = s.withLogProjects(c, p); err != nil {
		return err
	}
	wsID, _ := c.Get("workspace_id").(string)
	return c.JSON(http.StatusOK, WorkspacePermissionsResponse{
		CallerPermissionsResponse: permissionsOf(p, p.At("")),
		SuggestsVoices:            admission.SuggestsVoices(p),
		ReadOnly:                  s.readOnlyState(c.Request().Context(), wsID),
	})
}

func permissionsOf(p principal.Principal, perms platauth.Permission) CallerPermissionsResponse {
	languages := p.Languages
	if languages == nil {
		languages = []string{}
	}
	names := perms.Strings()
	if names == nil {
		names = []string{}
	}
	return CallerPermissionsResponse{Permissions: names, Languages: languages}
}

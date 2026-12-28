package server

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/core/id"
)

// RoleTemplateRequest is the request body for creating or updating a role template.
type RoleTemplateRequest struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"` // permission names, e.g. ["translate", "review"]
	// Position is the place among the roles of its kind (platauth.SortRoleTemplates).
	// An update without it leaves the role where it is.
	Position *int `json:"position"`
}

// roleTemplateResponse is a role with the names of its permissions beside the
// bitmask. The list and every change of a role answer in this form.
type roleTemplateResponse struct {
	*platauth.RoleTemplate
	PermissionNames []string `json:"permission_names"`
}

func newRoleTemplateResponse(rt *platauth.RoleTemplate) roleTemplateResponse {
	return roleTemplateResponse{RoleTemplate: rt, PermissionNames: rt.Permissions.Strings()}
}

// HandleListRoleTemplates returns all role templates for the workspace.
func (s *Server) HandleListRoleTemplates(c *echo.Context) error {
	if err := s.requireWorkspacePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	workspaceID, _ := c.Get("workspace_id").(string)
	ctx := c.Request().Context()

	templates, err := s.AuthStore.ListRoleTemplates(ctx, workspaceID)
	if err != nil {
		return serverErr(c, err)
	}

	result := make([]roleTemplateResponse, len(templates))
	for i, rt := range templates {
		result[i] = newRoleTemplateResponse(rt)
	}
	return c.JSON(http.StatusOK, result)
}

// permissionsNamed reads the permissions a request names. A name that is none is
// a 400 that says which, and it returns errAnswered.
func permissionsNamed(c *echo.Context, names []string) (platauth.Permission, error) {
	perms, err := platauth.ParsePermissions(names)
	if err != nil {
		_ = c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
		return 0, errAnswered
	}
	return perms, nil
}

// HandleCreateRoleTemplate creates a custom role template. Admin/owner only.
func (s *Server) HandleCreateRoleTemplate(c *echo.Context) error {
	if err := s.requireRole(c, platauth.RoleAdmin, platauth.RoleOwner); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}

	var req RoleTemplateRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.Name == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "name is required"})
	}

	workspaceID, _ := c.Get("workspace_id").(string)
	perms, err := permissionsNamed(c, req.Permissions)
	if err != nil {
		return err
	}
	if err := s.requireGrantWithinCaller(c, "", platauth.ResolvedPermission{Permissions: perms}); err != nil {
		return err
	}

	rt := &platauth.RoleTemplate{
		WorkspaceID: workspaceID,
		Name:        req.Name,
		DisplayName: req.DisplayName,
		Description: req.Description,
		Permissions: perms,
	}
	if req.Position != nil {
		rt.Position = *req.Position
	}

	// The id is minted here rather than by the store, so the audit event
	// staged on the write can name it.
	rt.ID = id.New()
	ctx, audit := s.stageAudit(c.Request().Context(), c, auditEvent{
		Type:         platev.EventRoleTemplateCreated,
		ResourceType: "role_template",
		ResourceID:   rt.ID,
		Data:         map[string]string{"name": rt.Name},
		After:        map[string]string{"permissions": rt.Permissions.String()},
	})
	err = s.AuthStore.CreateRoleTemplate(ctx, rt)
	audit.done(err)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusCreated, newRoleTemplateResponse(rt))
}

// HandleUpdateRoleTemplate updates a role template. Admin/owner only.
func (s *Server) HandleUpdateRoleTemplate(c *echo.Context) error {
	if err := s.requireRole(c, platauth.RoleAdmin, platauth.RoleOwner); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}

	var req RoleTemplateRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	workspaceID, _ := c.Get("workspace_id").(string)
	roleID := c.Param("rid")

	perms, err := permissionsNamed(c, req.Permissions)
	if err != nil {
		return err
	}
	reach, err := s.callerGrantsIn(c)
	if err != nil {
		return err
	}
	if len(req.Permissions) > 0 {
		release, err := s.guardEditors(c, func(st *staffing) {
			if role := st.access.Roles[roleID]; role != nil {
				changed := *role
				changed.Permissions = perms
				st.access.Roles[roleID] = &changed
			}
		})
		if err != nil {
			return err
		}
		defer release()
	}
	// The change fills these in from the locked row, before the audit entry is
	// written with it.
	data, before, after := map[string]string{}, map[string]string{}, map[string]string{}
	ctx, audit := s.stageAudit(c.Request().Context(), c, auditEvent{
		Type:         platev.EventRoleTemplateUpdated,
		ResourceType: "role_template",
		ResourceID:   roleID,
		Data:         data,
		Before:       before,
		After:        after,
	})
	rt, err := s.AuthStore.UpdateRoleTemplate(ctx, workspaceID, roleID, func(rt *platauth.RoleTemplate, projects []string) error {
		before["permissions"] = rt.Permissions.String()
		rt.Name = cmp.Or(req.Name, rt.Name)
		rt.DisplayName = cmp.Or(req.DisplayName, rt.DisplayName)
		rt.Description = cmp.Or(req.Description, rt.Description)
		if req.Position != nil {
			rt.Position = *req.Position
		}
		if len(req.Permissions) > 0 && perms != rt.Permissions {
			if err := reach.judgeRole(rt.Permissions, perms, projects); err != nil {
				return err
			}
			rt.Permissions = perms
		}
		data["name"], after["permissions"] = rt.Name, rt.Permissions.String()
		return nil
	})
	audit.done(err)
	if beyond, ok := errors.AsType[*roleBeyond](err); ok {
		return s.refuseChange(c, beyond.sentence)
	}
	if _, ok := errors.AsType[*beyondCaller](err); ok {
		return s.refuseGrant(c, err)
	}
	if err != nil {
		return notFoundOr(c, err, "role template")
	}
	return c.JSON(http.StatusOK, newRoleTemplateResponse(rt))
}

// HandleDeleteRoleTemplate deletes a custom (non-builtin) role template that
// nobody has. A role in use is a 409 that says how many have it. Admin/owner
// only.
func (s *Server) HandleDeleteRoleTemplate(c *echo.Context) error {
	if err := s.requireRole(c, platauth.RoleAdmin, platauth.RoleOwner); err != nil {
		return err
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageMembers); err != nil {
		return err
	}

	workspaceID, _ := c.Get("workspace_id").(string)
	roleID := c.Param("rid")

	ctx, audit := s.stageAudit(c.Request().Context(), c, auditEvent{
		Type:         platev.EventRoleTemplateDeleted,
		ResourceType: "role_template",
		ResourceID:   roleID,
	})
	err := s.deleteUnusedRole(ctx, workspaceID, roleID)
	audit.done(err)
	if used, ok := errors.AsType[*roleInUse](err); ok {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: roleInUseSentence(used), Code: codeRoleInUse})
	}
	if err != nil {
		return refusedOr(c, http.StatusBadRequest, err)
	}
	return c.NoContent(http.StatusNoContent)
}

const codeRoleInUse = "role_in_use"

// roleInUse is a role that memberships or group bindings name. archived says
// that some of them are on a project in the archive.
type roleInUse struct {
	*auth.RoleInUseError
	archived bool
}

// deleteUnusedRole deletes a role template, or answers a *roleInUse. A project
// that was deleted for good leaves its memberships and bindings behind and
// cannot come back, so the store is asked again without it. An archived project
// can be restored, so its memberships count.
func (s *Server) deleteUnusedRole(ctx context.Context, workspaceID, roleID string) error {
	var gone []string
	for {
		err := s.AuthStore.DeleteRoleTemplate(ctx, workspaceID, roleID, gone)
		used, ok := errors.AsType[*auth.RoleInUseError](err)
		if !ok || s.ContentStore == nil {
			return err
		}
		archived := false
		for _, id := range used.Projects() {
			p, err := s.ContentStore.GetProject(ctx, id)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				gone = append(gone, id)
				delete(used.Members, id)
				delete(used.Bindings, id)
			case err != nil:
				return fmt.Errorf("read project %s: %w", id, err)
			default:
				archived = archived || p.Archived
			}
		}
		if len(used.Projects()) > 0 {
			return &roleInUse{used, archived}
		}
	}
}

// roleInUseSentence says how many memberships and group bindings name a role. A
// person knows a group as a team.
func roleInUseSentence(used *roleInUse) string {
	count := func(by map[string]int, one, many string) string {
		n := 0
		for _, k := range by {
			n += k
		}
		switch n {
		case 0:
			return ""
		case 1:
			return "1 " + one
		}
		return strconv.Itoa(n) + " " + many
	}
	who := slices.DeleteFunc([]string{
		count(used.Members, "project membership", "project memberships"),
		count(used.Bindings, "team assignment", "team assignments"),
	}, func(s string) bool { return s == "" })
	sentence := "this role is still in use by " + strings.Join(who, " and ") + ": give them another role before you delete it"
	if used.archived {
		sentence += ". Archived projects count too, because they can be restored"
	}
	return sentence
}

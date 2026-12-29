package server

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// An owner deletes a workspace with everything in it. The request closes the
// workspace for everybody at once (auth.DeleteWorkspace), and the worker deletes
// the rest and ends the subscription (package removal). Nobody can undo it, so
// the owner signs in themselves and types the name of the workspace.

const (
	codeNameDiffers = "name_differs"

	deleteOwnerOnlyMessage = "only an owner who is signed in can delete the workspace"
	nameDiffersMessage     = "type the name of the workspace to delete it"
)

// workspaceDeletionView is what goes with a workspace, for the page that asks for
// the confirmation.
type workspaceDeletionView struct {
	// Name is what the owner types.
	Name string `json:"name"`
	// Projects counts the archived ones too. OtherMembers leaves the caller out.
	Projects     int `json:"projects"`
	OtherMembers int `json:"other_members"`
	// Subscribed reports a subscription that the deletion ends.
	Subscribed bool `json:"subscribed"`
}

// HandleGetWorkspaceDeletion returns what a deletion of the workspace deletes.
// GET /api/v1/:ws/deletion
func (s *Server) HandleGetWorkspaceDeletion(c *echo.Context) error {
	w, err := s.workspaceToDelete(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	view := workspaceDeletionView{Name: deletionName(w)}
	if s.ContentStore != nil {
		active, err := s.ContentStore.ListWorkspaceProjects(ctx, w.ID)
		if err != nil {
			return serverErr(c, err)
		}
		archived, err := s.ContentStore.ListArchivedProjects(ctx, w.ID)
		if err != nil {
			return serverErr(c, err)
		}
		view.Projects = len(active) + len(archived)
	}
	members, err := s.AuthStore.ListMembers(ctx, w.ID)
	if err != nil {
		return serverErr(c, err)
	}
	view.OtherMembers = len(members) - 1
	if s.BillingStore != nil {
		sub, err := s.BillingStore.GetSubscription(ctx, w.ID)
		if err != nil && !noSuch(err) {
			return serverErr(c, err)
		}
		view.Subscribed = sub != nil && sub.StripeSubscriptionID != "" && sub.Status != "canceled"
	}
	return c.JSON(http.StatusOK, view)
}

// deleteWorkspaceRequest is the body of DELETE /api/v1/:ws.
type deleteWorkspaceRequest struct {
	Name string `json:"name"`
}

// HandleDeleteWorkspace deletes the workspace.
// DELETE /api/v1/:ws
func (s *Server) HandleDeleteWorkspace(c *echo.Context) error {
	w, err := s.workspaceToDelete(c)
	if err != nil {
		return err
	}
	var req deleteWorkspaceRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	if strings.TrimSpace(req.Name) != deletionName(w) {
		return c.JSON(http.StatusUnprocessableEntity, ErrorResponse{Error: nameDiffersMessage, Code: codeNameDiffers})
	}
	ctx := c.Request().Context()
	userID, _ := c.Get("user_id").(string)
	// A purchase that is on its way has the lock. The workspace closes after it,
	// so the subscription it starts is one that the worker ends.
	if s.BillingStore != nil {
		unlock, err := s.BillingStore.LockBilling(ctx, w.ID)
		if err != nil {
			return serverErr(c, fmt.Errorf("lock the billing of the workspace: %w", err))
		}
		defer unlock()
	}
	if err := s.AuthStore.DeleteWorkspace(ctx, w.ID, userID); err != nil {
		return notFoundOr(c, err, "workspace")
	}
	slog.InfoContext(ctx, "a workspace was deleted by its owner", "workspace", w.ID)
	return c.NoContent(http.StatusNoContent)
}

// workspaceToDelete returns the workspace of the request when the caller may
// delete it. It returns an error once it has written a response.
func (s *Server) workspaceToDelete(c *echo.Context) (*platauth.Workspace, error) {
	if s.AuthStore == nil {
		return nil, answered(apiErr(c, http.StatusServiceUnavailable, "auth not configured"))
	}
	if err := s.requireWorkspacePermission(c, platauth.PermManageProject); err != nil {
		return nil, err
	}
	if !actsAsOwner(c) || !requestActorOf(c).signedIn() {
		return nil, s.refuseOwnerOnly(c, deleteOwnerOnlyMessage)
	}
	return s.requestWorkspace(c)
}

// deletionName is what the owner types: the name of the workspace, or its address
// when it has no name.
func deletionName(w *platauth.Workspace) string {
	if name := strings.TrimSpace(w.Name); name != "" {
		return name
	}
	return w.Slug
}

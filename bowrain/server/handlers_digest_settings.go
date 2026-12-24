package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// HandleGetDigestSettings returns the digest settings for the current user.
func (s *Server) HandleGetDigestSettings(c *echo.Context) error {
	userID := c.Get("user_id").(string)
	wsID, _ := c.Get("workspace_id").(string)

	if s.DigestStore == nil {
		return c.JSON(http.StatusOK, bstore.DefaultDigestSettings(userID, c.Param("ws")))
	}

	settings, err := s.DigestStore.GetSettings(c.Request().Context(), userID, wsID)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to get digest settings")
	}
	settings.WorkspaceID = c.Param("ws")

	return c.JSON(http.StatusOK, settings)
}

// HandleUpdateDigestSettings updates the digest settings for the current user.
func (s *Server) HandleUpdateDigestSettings(c *echo.Context) error {
	userID := c.Get("user_id").(string)
	wsID, _ := c.Get("workspace_id").(string)

	if s.DigestStore == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "digest settings not available")
	}

	var req bstore.DigestSettings
	if err := c.Bind(&req); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid request body")
	}

	// Validate frequency.
	switch req.Frequency {
	case bstore.DigestDaily, bstore.DigestWeekly, bstore.DigestOff:
		// valid
	default:
		return echo.NewHTTPError(http.StatusBadRequest, "frequency must be daily, weekly, or off")
	}

	req.UserID = userID
	req.WorkspaceID = wsID

	if err := s.DigestStore.UpsertSettings(c.Request().Context(), &req); err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to save digest settings")
	}
	req.WorkspaceID = c.Param("ws")

	return c.JSON(http.StatusOK, &req)
}

// digestRecipient reads who gets the digest of the workspace with the id: nil
// for a person who is no longer in it, or a workspace that is gone.
func (s *Server) digestRecipient(ctx context.Context, userID, workspaceID string) (*event.DigestRecipient, error) {
	ws, err := s.AuthStore.GetWorkspace(ctx, workspaceID)
	if err == nil {
		_, err = s.AuthStore.GetMembership(ctx, ws.ID, userID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u, err := s.AuthStore.GetUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &event.DigestRecipient{Email: u.Email, WorkspaceSlug: ws.Slug, WorkspaceName: ws.Name}, nil
}

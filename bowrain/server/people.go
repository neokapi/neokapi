package server

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// personName is the name to show for the user userID names
// (platauth.ShownName), or "" when there is none to show. It never answers
// the id: a route that lists people sends the empty name, and each client
// says in its own words that the person has none. A deleted account is
// platauth.FormerMember, which the clients show in the language of the reader.
func (s *Server) personName(ctx context.Context, userID string) string {
	if userID == "" || userID == "system" || s.AuthStore == nil {
		return ""
	}
	u, err := s.AuthStore.GetUser(ctx, userID)
	if err != nil || u == nil {
		if deleted, err := s.AuthStore.AccountDeleted(ctx, userID); err == nil && deleted {
			return platauth.FormerMember
		}
		return ""
	}
	handle := ""
	if strings.TrimSpace(u.Name) == "" {
		handle = s.personHandle(ctx, u.ID)
	}
	return platauth.ShownName(u, handle)
}

// personInProse is personName for a sentence the server writes itself, which
// says "Someone" for a person with no name to show.
func (s *Server) personInProse(ctx context.Context, userID string) string {
	if name := s.personName(ctx, userID); name != "" {
		return name
	}
	return "Someone"
}

// ledgerName is the name the context log records a member under and tells
// two members apart by. A log entry has no field for the member's id, so a
// member with no name to show is recorded under the id.
func (s *Server) ledgerName(ctx context.Context, userID string) string {
	if name := s.personName(ctx, userID); name != "" {
		return name
	}
	return userID
}

// personHandle is the slug of the user's personal workspace, or "" when they
// have none yet.
func (s *Server) personHandle(ctx context.Context, userID string) string {
	workspaces, err := s.AuthStore.ListWorkspaces(ctx, userID)
	if err != nil {
		return ""
	}
	if w := platauth.PersonalWorkspace(workspaces); w != nil {
		return w.Slug
	}
	return ""
}

// meResponse is the signed-in user as GET and PATCH /auth/me return them:
// the account, plus the name to show while they have set none and their
// handle.
type meResponse struct {
	*platauth.User

	ShownName string `json:"shown_name"`
	Handle    string `json:"handle,omitempty"`
	// UsageData is absent on a server that keeps no answers, and when the
	// answer could not be read. An app then sends nothing and asks nothing.
	UsageData *usageDataView `json:"usage_data,omitempty"`
	// Terms is absent on a server without terms of service, and when the record could
	// not be read. An app then asks nothing. A purchase needs the record all the same.
	Terms *termsView `json:"terms,omitempty"`
}

// meResponseOf is the account of u for the sign-in sessionID.
func (s *Server) meResponseOf(ctx context.Context, u *platauth.User, sessionID string) meResponse {
	handle := s.personHandle(ctx, u.ID)
	usage, err := s.usageDataViewOf(ctx, u.ID, sessionID)
	if err != nil {
		slog.WarnContext(ctx, "the answer about usage data is left out of the account", "error", err)
	}
	terms, err := s.termsViewOf(ctx, u.ID)
	if err != nil {
		slog.WarnContext(ctx, "the terms of service are left out of the account", "error", err)
	}
	return meResponse{User: u, ShownName: platauth.ShownName(u, handle), Handle: handle, UsageData: usage, Terms: terms}
}

// updateMeRequest is the body of PATCH /auth/me. A field left out stays as
// it is.
type updateMeRequest struct {
	Name *string `json:"name"`
}

// HandleUpdateMe changes the signed-in user's own account. Name is the only
// field: an empty name clears it, and the person then shows under their
// handle.
func (s *Server) HandleUpdateMe(c *echo.Context) error {
	if s.AuthStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}
	userID, ok := c.Get("user_id").(string)
	if !ok || userID == "" {
		return apiErr(c, http.StatusUnauthorized, "not authenticated")
	}
	var req updateMeRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	ctx := c.Request().Context()
	u, err := s.AuthStore.GetUser(ctx, userID)
	if err != nil {
		return notFoundOr(c, err, "user")
	}
	if req.Name != nil {
		name, err := platauth.CleanPersonName(*req.Name)
		if err != nil {
			return apiErr(c, http.StatusBadRequest, err.Error())
		}
		u.Name = name
		if err := s.AuthStore.UpdateUser(ctx, u); err != nil {
			return serverErr(c, err)
		}
	}
	return c.JSON(http.StatusOK, s.meResponseOf(ctx, u, sessionOf(c)))
}

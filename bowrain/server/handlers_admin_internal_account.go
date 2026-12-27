package server

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
)

// adminUser is an account as the admin API returns it.
type adminUser struct {
	*platauth.User
	// InternalAccount is the mark "Internal or test account"
	// (auth.InternalAccountStore). No response outside the admin API has it.
	InternalAccount bool `json:"internal_account"`
}

// internalAccounts returns those of the accounts that have the mark.
func (s *Server) internalAccounts(ctx context.Context, userIDs ...string) (map[string]bool, error) {
	store, ok := s.AuthStore.(auth.InternalAccountStore)
	if !ok || len(userIDs) == 0 {
		return nil, nil
	}
	return store.InternalAccounts(ctx, userIDs)
}

type markInternalAccountRequest struct {
	InternalAccount *bool `json:"internal_account"`
}

// HandleAdminMarkInternalAccount sets or removes the mark of an account:
// PUT /api/admin/users/:id/internal-account {internal_account}. PostHog gets a
// change of the mark when the person said yes to usage data.
func (s *Server) HandleAdminMarkInternalAccount(c *echo.Context) error {
	store, ok := s.AuthStore.(auth.InternalAccountStore)
	if !ok {
		return apiErr(c, http.StatusServiceUnavailable, "this server keeps no mark of an account")
	}
	var req markInternalAccountRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	if req.InternalAccount == nil {
		return apiErr(c, http.StatusBadRequest, "internal_account is required: true or false")
	}
	internal := *req.InternalAccount
	user, err := s.AuthStore.GetUser(c.Request().Context(), c.Param("id"))
	if err != nil {
		return notFoundOr(c, err, "user")
	}

	ctx, audit := s.stageAudit(c.Request().Context(), c, auditEvent{
		Type:         platev.EventInternalAccountChanged,
		ResourceType: "user",
		ResourceID:   user.ID,
		Before:       map[string]string{"internal_account": strconv.FormatBool(!internal)},
		After:        map[string]string{"internal_account": strconv.FormatBool(internal)},
	})
	changed, err := store.MarkInternalAccount(ctx, user.ID, internal)
	if err != nil {
		audit.done(err)
		return serverErr(c, err)
	}
	// An account that had the mark already is no change: nothing is recorded.
	if changed {
		audit.done(nil)
		s.PostHogClient.MarkInternalPerson(ctx, user.ID, internal)
	}
	return c.JSON(http.StatusOK, adminUser{User: user, InternalAccount: internal})
}

// reportInternalAccount sends the mark of a person who just said yes to usage
// data. It sends nothing for an account without the mark.
func (s *Server) reportInternalAccount(ctx context.Context, userID string) {
	if s.PostHogClient == nil {
		return
	}
	internal, err := s.internalAccounts(ctx, userID)
	if err != nil {
		slog.WarnContext(ctx, "the mark of an internal account could not be read", "error", err)
		return
	}
	if internal[userID] {
		s.PostHogClient.MarkInternalPerson(ctx, userID, true)
	}
}

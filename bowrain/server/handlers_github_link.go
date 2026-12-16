package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
)

// A member links their GitHub account by signing in to it through the GitHub
// App, the same sign-in that connects installations. The link lets Bowrain
// recognise the member in a GitHub event: a pull request label turns drafting
// on in a preview only when the person who added it is a member who manages
// the project (handleDraftLabel). The account is keyed by its GitHub id, so a
// renamed login still names the same person.

// githubLinkStatePrefix marks the state of an account link, so the web app's
// GitHub return page, which both sign-ins share, knows which one returned.
const githubLinkStatePrefix = "link."

// githubLinkTTL bounds how long a link started on the settings page may take.
const githubLinkTTL = 15 * time.Minute

// forgeAccounts returns the store of linked forge accounts, or nil when the
// server keeps none.
func (s *Server) forgeAccounts() auth.ForgeAccountStore {
	fa, _ := s.AuthStore.(auth.ForgeAccountStore)
	return fa
}

// GitHubAccountView is a member's linked GitHub account, as GET, POST and
// DELETE /auth/me/github return it. Linked is false when there is none, and
// Available is false when the server cannot link one.
type GitHubAccountView struct {
	Available bool   `json:"available"`
	Linked    bool   `json:"linked"`
	Login     string `json:"login,omitempty"`
	LinkedAt  string `json:"linked_at,omitempty"`
}

func (s *Server) githubLinkAvailable() bool {
	return s.forgeAccounts() != nil && s.GitHubApp != nil && s.GitHubApp.UserSignInEnabled() &&
		s.Config.AppPublicURL != "" && s.Config.JWTSecret != ""
}

func (s *Server) githubAccountView(ctx context.Context, userID string) (GitHubAccountView, error) {
	v := GitHubAccountView{Available: s.githubLinkAvailable()}
	fa := s.forgeAccounts()
	if fa == nil {
		return v, nil
	}
	a, err := fa.ForgeAccountOf(ctx, userID, auth.ForgeGitHub)
	if err != nil || a == nil {
		return v, err
	}
	v.Linked, v.Login, v.LinkedAt = true, a.Login, a.LinkedAt.UTC().Format(time.RFC3339)
	return v, nil
}

// HandleGetGitHubAccount answers the caller's linked GitHub account:
// GET /auth/me/github.
func (s *Server) HandleGetGitHubAccount(c *echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return apiErr(c, http.StatusUnauthorized, "not authenticated")
	}
	v, err := s.githubAccountView(c.Request().Context(), userID)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, v)
}

// HandleGitHubLinkURL answers the GitHub page where the caller signs in to
// link their account: GET /auth/me/github/link-url. The state names the
// caller, so the code GitHub returns links only to them.
func (s *Server) HandleGitHubLinkURL(c *echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" || requestActorOf(c).isTool() {
		return apiErr(c, http.StatusForbidden, "a person links their own GitHub account, not a tool")
	}
	if !s.githubLinkAvailable() {
		return apiErr(c, http.StatusServiceUnavailable, "this server cannot link GitHub accounts: the GitHub App sign-in is not configured")
	}
	state, err := platauth.GenerateGitHubLinkState(userID, s.Config.JWTSecret, githubLinkTTL)
	if err != nil {
		return serverErr(c, err)
	}
	u, err := s.GitHubApp.UserSignInURL(s.githubSignInRedirect(), githubLinkStatePrefix+state)
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"url": u})
}

// HandleLinkGitHubAccount links the GitHub account the caller signed in to:
// POST /auth/me/github {code, state}. The state must be the caller's own; the
// code proves they hold the account. An account another person linked stays
// theirs, and the answer says so.
func (s *Server) HandleLinkGitHubAccount(c *echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" || requestActorOf(c).isTool() {
		return apiErr(c, http.StatusForbidden, "a person links their own GitHub account, not a tool")
	}
	if !s.githubLinkAvailable() {
		return apiErr(c, http.StatusServiceUnavailable, "this server cannot link GitHub accounts: the GitHub App sign-in is not configured")
	}
	var req GitHubSignInRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	stateUser, err := platauth.ValidateGitHubLinkState(strings.TrimPrefix(req.State, githubLinkStatePrefix), s.Config.JWTSecret)
	if err != nil || stateUser != userID || req.Code == "" {
		s.emitAudit(c, auditEvent{
			Type: platev.EventAuthzDenied, ResourceType: "github_account", Effect: "deny",
			Data: map[string]string{"reason": "github_link_state_not_valid_for_user", "path": c.Path()},
		})
		return apiErr(c, http.StatusForbidden, "the GitHub sign-in link is no longer valid; start again")
	}
	ctx := c.Request().Context()
	acct, err := s.GitHubApp.SignedInAccount(ctx, req.Code, s.githubSignInRedirect())
	if err != nil {
		slog.WarnContext(ctx, "github account link: sign-in failed", "error", err)
		return apiErr(c, http.StatusBadGateway, "GitHub did not confirm the sign-in; start again")
	}
	err = s.forgeAccounts().LinkForgeAccount(ctx, auth.ForgeAccount{
		UserID: userID, Forge: auth.ForgeGitHub, AccountID: acct.ID, Login: acct.Login,
	})
	if errors.Is(err, auth.ErrForgeAccountLinked) {
		return apiErr(c, http.StatusConflict, "the GitHub account "+acct.Login+" is linked to another person")
	}
	if err != nil {
		return serverErr(c, err)
	}
	s.emitAudit(c, auditEvent{
		Type: platev.EventForgeAccountLinked, ResourceType: "github_account",
		ResourceID: strconv.FormatInt(acct.ID, 10), Effect: "allow",
		Data: map[string]string{"github_login": acct.Login},
	})
	v, err := s.githubAccountView(ctx, userID)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, v)
}

// HandleUnlinkGitHubAccount removes the caller's linked GitHub account:
// DELETE /auth/me/github. A label they add afterwards turns nothing on.
func (s *Server) HandleUnlinkGitHubAccount(c *echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" || requestActorOf(c).isTool() {
		return apiErr(c, http.StatusForbidden, "a person unlinks their own GitHub account, not a tool")
	}
	fa := s.forgeAccounts()
	if fa == nil {
		return c.JSON(http.StatusOK, GitHubAccountView{})
	}
	ctx := c.Request().Context()
	was, err := fa.ForgeAccountOf(ctx, userID, auth.ForgeGitHub)
	if err != nil {
		return serverErr(c, err)
	}
	removed, err := fa.UnlinkForgeAccount(ctx, userID, auth.ForgeGitHub)
	if err != nil {
		return serverErr(c, err)
	}
	if removed && was != nil {
		s.emitAudit(c, auditEvent{
			Type: platev.EventForgeAccountUnlinked, ResourceType: "github_account",
			ResourceID: strconv.FormatInt(was.AccountID, 10), Effect: "allow",
			Data: map[string]string{"github_login": was.Login},
		})
	}
	v, err := s.githubAccountView(ctx, userID)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, v)
}

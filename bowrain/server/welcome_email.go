package server

import (
	"context"
	"log/slog"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/applink"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/mailer"
)

// The greeting: the one message an account gets for coming into existence.
//
// It is sent at onboarding, not at sign-in. A signup has no workspace for the
// mail to point at, and sign-in cannot reliably tell a first visit from a
// second. At onboarding the account becomes a workspace.
//
// The marker users.onboarded_at keeps it to once per account:
// CompleteOnboarding reports the caller that flipped it from NULL. An account
// that already had a personal workspace never flips it, and so is never
// greeted twice.

// greetNewAccount mails the welcome email when this onboarding call is the one
// that provisioned the account's first workspace.
//
// Best-effort, and off the request: the workspace exists by the time this runs,
// and a mail server that is slow or absent must not turn a completed onboarding
// into a failed one.
func (s *Server) greetNewAccount(c *echo.Context, userID string, w *platauth.Workspace, firstWorkspace bool) {
	if !firstWorkspace || userID == "" || w == nil {
		return
	}
	if s.Mailer == nil || s.AuthStore == nil {
		return
	}
	origin := s.mailOrigin(c)
	s.goContained(context.WithoutCancel(c.Request().Context()), "welcome email", func(ctx context.Context) {
		s.sendWelcomeEmail(ctx, userID, w, origin)
	})
}

// sendWelcomeEmail renders and sends the greeting in the new member's own
// locale. Every failure is logged and swallowed: nothing downstream of a
// completed onboarding depends on the mail arriving.
func (s *Server) sendWelcomeEmail(ctx context.Context, userID string, w *platauth.Workspace, origin mailOrigin) {
	link := origin.linkFor(ctx, "welcome email", applink.Workspace(w.Slug), "user_id", userID)
	if link == "" {
		return
	}
	u, err := s.AuthStore.GetUser(ctx, userID)
	if err != nil || u == nil || u.Email == "" {
		slog.WarnContext(ctx, "welcome email: no address for the new account; it goes ungreeted",
			"user_id", userID, "error", err)
		return
	}
	data := mailer.WelcomeData{
		WorkspaceName: w.Name,
		WorkspaceURL:  link,
	}
	if err := s.Mailer.SendWelcome(ctx, u.Email, u.Locale, data); err != nil {
		slog.WarnContext(ctx, "welcome email failed", "user_id", userID, "error", err)
	}
}

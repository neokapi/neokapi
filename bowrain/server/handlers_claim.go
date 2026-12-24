package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/service"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
)

// AnonymousProjectRequest is the request body for creating an anonymous project.
type AnonymousProjectRequest struct {
	// ID is the project's own id when the connecting recipe carries one
	// (`id:` in kapi.yaml, as `kapi init` mints). The project keeps it, so it
	// is named the same way locally and here. An anonymous caller cannot be
	// handed a project that already exists under the id, so that is refused.
	ID string `json:"id,omitempty"`
	// ContextKey is the key the checkout records its context under, as
	// ProjectRequest.ContextKey.
	ContextKey            string   `json:"context_key,omitempty"`
	Name                  string   `json:"name"`
	DefaultSourceLanguage string   `json:"default_source_language"`
	TargetLanguages       []string `json:"target_languages"` // optional; empty = dynamic
	Email                 string   `json:"email"`            // optional; if set, server sends claim email
}

// AnonymousProjectResponse is the response body for anonymous project creation.
type AnonymousProjectResponse struct {
	ProjectID string `json:"project_id"`
	// ContextKey is the key the project's context is recorded under, which
	// the checkout adopts as its recipe's id.
	ContextKey string `json:"context_key,omitempty"`
	ClaimToken string `json:"claim_token"`
	ExpiresAt  string `json:"expires_at"`
}

// HandleCreateAnonymousProject creates an anonymous project with a claim token.
// No authentication required. target_languages is optional (empty = dynamic locales).
// If email is provided, the server sends a claim email to that address.
func (s *Server) HandleCreateAnonymousProject(c *echo.Context) error {
	if s.Services == nil || s.Services.Auth == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}

	var req AnonymousProjectRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}

	if req.Name == "" || req.DefaultSourceLanguage == "" {
		return apiErr(c, http.StatusBadRequest, "name and default_source_language are required")
	}
	if err := checkCreateKey(req.ID, req.ContextKey); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}

	ctx := c.Request().Context()
	if req.ID != "" && s.Services.Project != nil {
		if _, err := s.Services.Project.GetProject(ctx, req.ID); err == nil {
			return apiErr(c, http.StatusConflict,
				"a project with this id already exists on this server; sign in and connect to it with --project")
		}
	}
	// The content project is created first: its id is the project's primary
	// key, so a project created under the same id since the check above
	// refuses this one, and no claim token is minted for a project someone
	// else holds. A claim token exists only for a project this request
	// created, and a failed token insert removes that project again.
	projectID := req.ID
	if projectID == "" {
		projectID = id.New()
	}
	contextKey := req.ContextKey
	if s.Services.Project != nil {
		targetLocales := make([]model.LocaleID, len(req.TargetLanguages))
		for i, l := range req.TargetLanguages {
			targetLocales[i] = model.LocaleID(l)
		}
		p := &store.Project{
			ID:                    projectID,
			ContextKey:            req.ContextKey,
			Name:                  req.Name,
			DefaultSourceLanguage: model.LocaleID(req.DefaultSourceLanguage),
			TargetLanguages:       targetLocales,
		}
		if err := s.Services.Project.CreateProject(ctx, p); err != nil {
			if _, gerr := s.Services.Project.GetProject(ctx, projectID); gerr == nil {
				return apiErr(c, http.StatusConflict,
					"a project with this id already exists on this server; sign in and connect to it with --project")
			}
			return serverErr(c, fmt.Errorf("create content project: %w", err))
		}
		contextKey = p.ContextKey
		if err := s.equipProject(ctx, "", p); err != nil {
			slog.WarnContext(ctx, "a new project lacks a part; claiming it adds the part", "project", projectID, "error", err)
		}
	}

	_, claimToken, err := s.Services.Auth.CreateAnonymousProject(ctx, projectID, req.Name, req.DefaultSourceLanguage, req.TargetLanguages)
	if err != nil {
		if s.Services.Project != nil {
			if derr := s.Services.Project.DeleteProject(context.WithoutCancel(ctx), projectID); derr != nil {
				slog.ErrorContext(ctx, "could not remove the project of a failed anonymous create", "project", projectID, "error", derr)
			}
		}
		return serverErr(c, err)
	}

	// Send claim email if email is provided and SMTP is configured. The send is
	// additionally capped per client IP per hour: the route's IP throttle bounds
	// project-creation rate, but a single burst still under that limit could fan
	// claim emails to many recipients (spam relay). When the hourly cap is hit we
	// still create the project (returning the claim token in the response) but
	// skip the outbound email.
	if req.Email != "" && s.EmailSender != nil {
		if s.claimEmailLimiter == nil || s.claimEmailLimiter.Allow(c.RealIP()) {
			baseURL := requestBaseURL(c)
			s.goContained(context.WithoutCancel(ctx), "claim email", func(ctx context.Context) {
				s.sendClaimEmail(ctx, req.Email, projectID, claimToken, baseURL)
			})
		} else {
			slog.Warn("claim-email rate limit hit; project created but email suppressed",
				"ip", c.RealIP(), "project_id", projectID)
		}
	}

	return c.JSON(http.StatusCreated, AnonymousProjectResponse{
		ProjectID:  projectID,
		ContextKey: contextKey,
		ClaimToken: claimToken,
	})
}

// ClaimRequest is the request body for claiming an anonymous project.
type ClaimRequest struct {
	ClaimToken string `json:"claim_token"`
}

// ClaimResponse is the response body for a successful claim.
type ClaimResponse struct {
	ProjectID     string `json:"project_id"`
	WorkspaceSlug string `json:"workspace_slug"`
}

// errClaimedByAnother is a project that is in the workspace of somebody else.
var errClaimedByAnother = errors.New("the project is in another workspace")

// HandleClaimProject claims an anonymous project into the user's personal
// workspace. Requires JWT authentication.
//
// The project moves first, the token is spent last, and each step accepts that
// it is done already. So a claim that fails on the way answers 503 and can be
// made again with the same token, by the person whose workspace the project is
// in. From the move on the token opens nothing else (openClaim), and nobody
// else can claim with it.
func (s *Server) HandleClaimProject(c *echo.Context) error {
	if s.Services == nil || s.Services.Auth == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}
	if s.ContentStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "store not configured")
	}

	var req ClaimRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}

	if req.ClaimToken == "" {
		return apiErr(c, http.StatusBadRequest, "claim_token is required")
	}

	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return apiErr(c, http.StatusUnauthorized, "not authenticated")
	}

	ctx := c.Request().Context()
	claim, err := s.Services.Auth.ReadClaim(ctx, userID, req.ClaimToken)
	for _, refused := range []error{service.ErrClaimUnknown, service.ErrClaimExpired, service.ErrNoPersonalWorkspace} {
		if errors.Is(err, refused) {
			return apiErr(c, http.StatusBadRequest, refused.Error())
		}
	}
	if err != nil {
		return lookupFailed(c, codeClaimFailed, err)
	}

	// The edit holds the project's row, so of two people with one token only
	// the first gets the project.
	p, _, err := s.ContentStore.EditProject(ctx, claim.ProjectID, func(p *store.Project) (bool, error) {
		switch p.WorkspaceID {
		case claim.Workspace.ID:
			return false, nil
		case "":
			p.WorkspaceID = claim.Workspace.ID
			return true, nil
		}
		return false, errClaimedByAnother
	})
	switch {
	case errors.Is(err, errClaimedByAnother):
		return apiErr(c, http.StatusConflict, codeClaimedByAnother)
	case errors.Is(err, sql.ErrNoRows):
		return apiErr(c, http.StatusBadRequest, service.ErrClaimUnknown.Error())
	case err != nil:
		return lookupFailed(c, codeClaimFailed, fmt.Errorf("move the claimed project: %w", err))
	}

	// The member who redeemed the claim takes over the writer ids its claim
	// token pushed under.
	if writers, ok := store.ContextWriters(s.ContentStore); ok {
		if err := writers.RecordClaimRedeemer(ctx, claim.ProjectID, userID); err != nil {
			return lookupFailed(c, codeClaimFailed, err)
		}
	}
	if err := s.equipProject(ctx, userID, p); err != nil {
		return lookupFailed(c, codeClaimFailed, err)
	}
	if err := s.Services.Auth.SpendClaim(ctx, userID, claim); err != nil {
		return lookupFailed(c, codeClaimFailed, err)
	}

	return c.JSON(http.StatusOK, ClaimResponse{
		ProjectID:     claim.ProjectID,
		WorkspaceSlug: claim.Workspace.Slug,
	})
}

// claimURL builds the web claim link for a claim token. The web app serves the
// claim page at the path-form route /claim/<token> (bowrain/packages/app,
// route "claim/$token"), and the CLI prints the same path form on `kapi init`
// The emailed link must match, or the button lands on an unmatched route.
func claimURL(baseURL, claimToken string) string {
	return strings.TrimRight(baseURL, "/") + "/claim/" + url.PathEscape(claimToken)
}

// sendClaimEmail sends an HTML email with the claim token so the user can claim their project.
func (s *Server) sendClaimEmail(ctx context.Context, email, projectID, claimToken, baseURL string) {
	link := claimURL(baseURL, claimToken)

	subject := "Your Bowrain Project Claim Token"
	body := fmt.Sprintf(`<!DOCTYPE html>
<html>
<body style="font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif; max-width: 480px; margin: 0 auto; padding: 24px;">
<h2 style="margin-bottom: 8px;">Your Project is Ready</h2>
<p>Your project <strong>%s</strong> has been created on Bowrain.</p>
<p>To claim this project and link it to your account, click the button below:</p>
<p style="margin: 24px 0;">
  <a href="%s" style="display: inline-block; padding: 12px 24px; background-color: #2563eb; color: #ffffff; text-decoration: none; border-radius: 6px; font-weight: 500;">
    Claim Project
  </a>
</p>
<p style="color: #6b7280; font-size: 13px;">
  Or copy this link: <a href="%s">%s</a>
</p>
</body>
</html>`, projectID, link, link, link)

	if err := s.EmailSender.Send(ctx, email, subject, body); err != nil {
		slog.Info("failed to send claim email", "project", projectID, "error", err)
	}
}

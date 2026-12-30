// Package server — handlers_account.go
//
// Account-management handlers for the authenticated user: onboarding (handle
// + personal workspace) and the handle availability check.
package server

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// onboardingResponse describes whether the calling user still needs to
// complete onboarding (pick a handle and create a personal workspace).
type onboardingResponse struct {
	NeedsOnboarding bool   `json:"needs_onboarding"`
	SuggestedSlug   string `json:"suggested_slug,omitempty"`
	Email           string `json:"email"`
	DisplayName     string `json:"display_name,omitempty"`
}

// HandleGetOnboarding returns whether the user still needs onboarding plus
// a suggested slug derived from their email.
func (s *Server) HandleGetOnboarding(c *echo.Context) error {
	if s.AuthStore == nil || s.Services == nil || s.Services.Auth == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}
	userID, ok := c.Get("user_id").(string)
	if !ok || userID == "" {
		return apiErr(c, http.StatusUnauthorized, "not authenticated")
	}
	ctx := c.Request().Context()
	u, err := s.AuthStore.GetUser(ctx, userID)
	if err != nil {
		return notFoundOr(c, err, "user")
	}
	needs, err := s.Services.Auth.NeedsOnboarding(ctx, userID)
	if err != nil {
		return serverErr(c, err)
	}
	resp := onboardingResponse{
		NeedsOnboarding: needs,
		Email:           u.Email,
		DisplayName:     u.Name,
	}
	if needs {
		base := platauth.SuggestSlug(u.Email)
		if base != "" {
			suggested, err := s.Services.Auth.FindAvailableSlug(ctx, base)
			if err == nil {
				resp.SuggestedSlug = suggested
			} else {
				resp.SuggestedSlug = base
			}
		}
	}
	return c.JSON(http.StatusOK, resp)
}

// onboardingRequest is the body for POST /auth/me/onboarding.
type onboardingRequest struct {
	Slug        string `json:"slug"`
	DisplayName string `json:"display_name"`
	// TermsVersion is the version of the terms of service that the page showed beside
	// its button (termsView).
	TermsVersion string `json:"terms_version"`
}

// HandleCompleteOnboarding finalizes onboarding: creates the personal
// workspace with the chosen slug and marks the user onboarded.
func (s *Server) HandleCompleteOnboarding(c *echo.Context) error {
	if s.AuthStore == nil || s.Services == nil || s.Services.Auth == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}
	userID, ok := c.Get("user_id").(string)
	if !ok || userID == "" {
		return apiErr(c, http.StatusUnauthorized, "not authenticated")
	}
	// Signups gate (ctrl-managed): closing signups blocks new users from
	// finalizing onboarding. Users who are already onboarded pass through
	// (CompleteOnboarding is idempotent) so a freeze never locks out existing
	// accounts.
	if !s.PlatformConfig.SignupsOpen() {
		needs, err := s.Services.Auth.NeedsOnboarding(c.Request().Context(), userID)
		if err != nil {
			return serverErr(c, err)
		}
		if needs {
			return apiErr(c, http.StatusForbidden, "signups are currently closed")
		}
	}

	var req onboardingRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	req.Slug = strings.TrimSpace(strings.ToLower(req.Slug))
	if req.Slug == "" {
		return apiErr(c, http.StatusBadRequest, "slug is required")
	}
	if err := s.acceptTermsAtSignUp(c, userID, req.TermsVersion); err != nil {
		return serverErr(c, err)
	}
	done, err := s.Services.Auth.CompleteOnboarding(c.Request().Context(), userID, req.Slug, strings.TrimSpace(req.DisplayName))
	if err != nil {
		return addressRefused(c, err)
	}
	w := done.Workspace
	if done.Created {
		w = s.startPlan(c.Request().Context(), userID, w)
	}
	s.greetNewAccount(c, userID, w, done.First)
	w.Role = platauth.RoleOwner
	return c.JSON(http.StatusOK, w)
}

// slugCheckResponse is the body for GET /auth/check-slug.
type slugCheckResponse struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

// HandleCheckSlug reports whether a slug is available. Public — used by the
// onboarding form for live validation. Slug rules and reservations are
// enforced server-side; the client also runs format checks.
func (s *Server) HandleCheckSlug(c *echo.Context) error {
	if s.AuthStore == nil || s.Services == nil || s.Services.Auth == nil {
		return apiErr(c, http.StatusServiceUnavailable, "auth not configured")
	}
	slug := strings.TrimSpace(strings.ToLower(c.QueryParam("slug")))
	if slug == "" {
		return apiErr(c, http.StatusBadRequest, "slug is required")
	}
	avail, reason, err := s.Services.Auth.IsSlugAvailable(c.Request().Context(), slug)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, slugCheckResponse{Available: avail, Reason: reason})
}

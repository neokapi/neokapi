package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/auth"
)

// TermsConfig is the terms of service that people accept for an account on this server.
// The zero value is a server without terms, where nobody accepts any.
type TermsConfig struct {
	// URL and PrivacyURL are the pages of the terms and of the privacy policy.
	URL        string
	PrivacyURL string
	// Version stands for the text of the terms, such as its date. It is what the server
	// records when somebody accepts them.
	Version string
}

// CloudAppURL is the address of Bowrain Cloud.
const CloudAppURL = "https://app.bowrain.cloud"

// CloudTerms are the terms of service of Bowrain Cloud. The version is VERSION in
// bowrain/web/landing/legal/company.ts, the date of the published text.
var CloudTerms = TermsConfig{
	URL:        "https://bowrain.cloud/terms",
	PrivacyURL: "https://bowrain.cloud/privacy",
	Version:    "2 January 2027",
}

func (t TermsConfig) set() bool { return t != TermsConfig{} }

// Check reports settings that belong together and are not complete.
func (t TermsConfig) Check() error {
	if !t.set() {
		return nil
	}
	if t.Version == "" {
		return errors.New("the terms of service need a version")
	}
	for _, page := range []string{t.URL, t.PrivacyURL} {
		u, err := url.Parse(page)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return fmt.Errorf("the terms of service and the privacy policy each need a web address, not %q", page)
		}
	}
	return nil
}

// termsView is the terms of service as GET /auth/me returns them.
type termsView struct {
	URL        string `json:"url"`
	PrivacyURL string `json:"privacy_url"`
	Version    string `json:"version"`
	// Accepted is true for a person who accepted this version or an earlier one. A new
	// version applies after the notice that the terms describe, so nobody accepts twice.
	Accepted bool `json:"accepted"`
}

// terms returns the store of the accepted terms, or nil on a server without terms.
func (s *Server) terms() auth.TermsStore {
	if !s.Config.Terms.set() {
		return nil
	}
	store, _ := s.AuthStore.(auth.TermsStore)
	return store
}

func (s *Server) termsViewOf(ctx context.Context, userID string) (*termsView, error) {
	store := s.terms()
	if store == nil {
		return nil, nil
	}
	accepted, err := store.AcceptedTerms(ctx, userID)
	if err != nil {
		return nil, err
	}
	t := s.Config.Terms
	return &termsView{URL: t.URL, PrivacyURL: t.PrivacyURL, Version: t.Version, Accepted: accepted != nil}, nil
}

// HandleAcceptTerms records that the caller accepts the terms of service:
// POST /auth/me/terms {version}. The version is the one that they could read, so a
// request with another one is rejected.
func (s *Server) HandleAcceptTerms(c *echo.Context) error {
	userID, err := callerThemselves(c)
	if err != nil {
		return err
	}
	store := s.terms()
	if store == nil {
		return apiErr(c, http.StatusNotFound, "this server has no terms of service")
	}
	var req struct {
		Version string `json:"version"`
	}
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	if req.Version != s.Config.Terms.Version {
		return apiErr(c, http.StatusConflict, "The terms of service have changed. Open them again before you accept them.")
	}
	ctx := c.Request().Context()
	if err := store.AcceptTerms(ctx, userID, req.Version); err != nil {
		return serverErr(c, err)
	}
	v, err := s.termsViewOf(ctx, userID)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, v)
}

// acceptTermsAtSignUp records the terms that the welcome page showed. Without them, or
// with an earlier version, it records nothing, and the app then asks the person.
func (s *Server) acceptTermsAtSignUp(c *echo.Context, userID, version string) error {
	store := s.terms()
	if store == nil || version != s.Config.Terms.Version || !isCallerThemselves(c) {
		return nil
	}
	return store.AcceptTerms(c.Request().Context(), userID, version)
}

// termsAccepted rejects a purchase by somebody who has not accepted the terms of service.
func (s *Server) termsAccepted(c *echo.Context, userID string) error {
	store := s.terms()
	if store == nil {
		return nil
	}
	accepted, err := store.AcceptedTerms(c.Request().Context(), userID)
	if err != nil {
		return answered(serverErr(c, err))
	}
	if accepted == nil {
		return answered(apiErr(c, http.StatusForbidden, "Accept the terms of service first. Bowrain shows them when you open it in a browser."))
	}
	return nil
}

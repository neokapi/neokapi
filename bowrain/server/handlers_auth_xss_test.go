package server

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDesktopCallbackShowsNoProviderText pins that nothing of the callback's
// query string reaches the page.
//
// The page is reached by an unauthenticated GET on the app's own origin, and
// the identity provider's message arrives in the query string, so whoever sends
// the link writes it. The page says what happened in a sentence of its own.
func TestDesktopCallbackShowsNoProviderText(t *testing.T) {
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-secret"
	srv := shutdownOnCleanup(t, NewServer(cfg))
	initTestStores(t, srv)
	e := srv.GetEcho()

	tests := []struct {
		name  string
		param string
		value string
	}{
		{"error_description with markup", "error_description", `<script>alert(1)</script>`},
		{"error with markup", "error", `<img src=x onerror=alert(1)>`},
		{"attribute break-out", "error_description", `" onmouseover="alert(1)`},
		{"tag break-out", "error_description", `</p><script>alert(1)</script><p>`},
		{"svg vector", "error_description", `<svg/onload=alert(1)>`},
		{"plain words", "error_description", `Call this number to unlock your account`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := url.Values{tt.param: {tt.value}}
			req := httptest.NewRequest(http.MethodGet,
				"/api/v1/auth/desktop/callback?"+q.Encode(), nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			require.Equal(t, http.StatusBadRequest, rec.Code)
			body := rec.Body.String()

			assert.NotContains(t, body, tt.value, "the raw value must not reach the document")
			assert.NotContains(t, body, html.EscapeString(tt.value), "nor its text")
			assert.Contains(t, body, "Start ", "the page says what to do")

			// And the response is not a document that could act on the origin
			// even if something later slipped through.
			assert.Equal(t, defaultCSP, rec.Header().Get(headerCSP))
		})
	}
}

// TestDesktopCallbackSaysWhatHappened covers the two answers a person meets
// most: they cancelled, or the link is not whole.
func TestDesktopCallbackSaysWhatHappened(t *testing.T) {
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-secret"
	srv := shutdownOnCleanup(t, NewServer(cfg))
	initTestStores(t, srv)
	e := srv.GetEcho()

	q := url.Values{"error": {"access_denied"}, "error_description": {"The user denied the request"}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/desktop/callback?"+q.Encode(), nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Contains(t, rec.Body.String(), signInCancelled.text)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/desktop/callback", nil)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Contains(t, rec.Body.String(), signInIncomplete.text)
}

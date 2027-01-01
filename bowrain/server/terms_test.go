package server

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

var testTerms = TermsConfig{URL: "https://example.com/terms", PrivacyURL: "https://example.com/privacy", Version: "2 June 2026"}

func withTerms(cfg *Config) { cfg.Terms = testTerms }

func TestTermsConfig_Check(t *testing.T) {
	require.NoError(t, TermsConfig{}.Check())
	require.NoError(t, testTerms.Check())
	for name, change := range map[string]func(*TermsConfig){
		"no version":        func(c *TermsConfig) { c.Version = "" },
		"no privacy policy": func(c *TermsConfig) { c.PrivacyURL = "" },
		"no address":        func(c *TermsConfig) { c.URL = "" },
		"a script":          func(c *TermsConfig) { c.URL = "javascript:alert(1)" },
		"a path":            func(c *TermsConfig) { c.URL = "/terms" },
	} {
		c := testTerms
		change(&c)
		assert.Error(t, c.Check(), name)
	}
}

// The server records the version of the text that is published.
func TestCloudTerms_VersionOfThePublishedText(t *testing.T) {
	require.NoError(t, CloudTerms.Check())
	company, err := os.ReadFile("../web/landing/legal/company.ts")
	require.NoError(t, err)
	assert.Contains(t, string(company), `export const VERSION = "`+CloudTerms.Version+`"`)
}

func (s signUps) termsOf(t *testing.T, token string) any {
	t.Helper()
	code, me := callWithToken(t, s.Server, token, http.MethodGet, "/api/v1/auth/me", "")
	require.Equal(t, http.StatusOK, code)
	return me["terms"]
}

func shownTerms(accepted bool) map[string]any {
	return map[string]any{"url": testTerms.URL, "privacy_url": testTerms.PrivacyURL, "version": testTerms.Version, "accepted": accepted}
}

// The welcome page sends the version that it showed. An app that sent none, or an earlier
// one, asks the person later.
func TestTerms_AtSignUp(t *testing.T) {
	s := newSignUps(t, withTerms)
	for name, step := range map[string]struct {
		body     string
		accepted bool
	}{
		"ada": {`{"slug":"ada","terms_version":"2 June 2026"}`, true},
		"ola": {`{"slug":"ola"}`, false},
		"kim": {`{"slug":"kim","terms_version":"1 May 2026"}`, false},
	} {
		token := s.person(t, name)
		assert.Equal(t, shownTerms(false), s.termsOf(t, token))
		code, got := callWithToken(t, s.Server, token, http.MethodPost, "/api/v1/auth/me/onboarding", step.body)
		require.Equal(t, http.StatusOK, code, "%v", got)
		assert.Equal(t, shownTerms(step.accepted), s.termsOf(t, token), name)
	}
}

func TestTerms_Accept(t *testing.T) {
	s := newSignUps(t, withTerms)
	token := s.person(t, "ada")
	accept := func(token, version string) (int, map[string]any) {
		t.Helper()
		return callWithToken(t, s.Server, token, http.MethodPost, "/api/v1/auth/me/terms", `{"version":"`+version+`"}`)
	}
	code, _ := accept(token, "1 May 2026")
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, shownTerms(false), s.termsOf(t, token))

	plain := "bwt_terms12341234567890abcdef0123456789abcdef0123456789abcdef0123"
	hash := sha256.Sum256([]byte(plain))
	w := s.onboard(t, token, "ada")
	require.NoError(t, s.AuthStore.CreateAPIToken(t.Context(), &platauth.APIToken{
		UserID: "ada", WorkspaceID: w["id"].(string), Name: "ci", TokenPrefix: plain[:8], Scopes: `["*"]`,
	}, hex.EncodeToString(hash[:])))
	code, _ = accept(plain, testTerms.Version)
	assert.Equal(t, http.StatusForbidden, code, "an API token accepts nothing for the person")
	assert.Equal(t, shownTerms(false), s.termsOf(t, token))

	code, got := accept(token, testTerms.Version)
	require.Equal(t, http.StatusOK, code, "%v", got)
	assert.Equal(t, shownTerms(true), got)

	// A later version applies without a second acceptance.
	s.Config.Terms.Version = "3 July 2026"
	assert.Equal(t, true, s.termsOf(t, token).(map[string]any)["accepted"])
}

func TestTerms_ServerWithout(t *testing.T) {
	s := newSignUps(t)
	token := s.person(t, "ada")
	assert.Nil(t, s.termsOf(t, token))
	code, _ := callWithToken(t, s.Server, token, http.MethodPost, "/api/v1/auth/me/terms", `{"version":""}`)
	assert.Equal(t, http.StatusNotFound, code)
}

// Nobody buys anything before they have accepted the terms.
func TestTerms_BeforeAPurchase(t *testing.T) {
	s := newTwoAccounts(t, withTerms)
	s.openPayment(t)
	w := s.onboard(t, s.admin, "fernwell")
	code, got := s.billing(t, w, http.MethodPost, "/payments", teamForm)
	require.Equal(t, http.StatusForbidden, code, "%v", got)
	assert.Contains(t, got["message"], "Accept the terms of service first")
	code, got = callWithToken(t, s.Server, s.admin, http.MethodPost, "/api/v1/auth/me/terms", `{"version":"2 June 2026"}`)
	require.Equal(t, http.StatusOK, code, "%v", got)
	s.startTrial(t, w)
	assert.Equal(t, "trialing", s.subscription(t, w).Status)

	// Somebody else who may pay for the workspace accepts them too.
	other := s.person(t, "ola")
	require.NoError(t, s.AuthStore.AddMember(t.Context(), w["id"].(string), "ola", platauth.RoleOwner))
	s.admin = other
	code, _ = s.billing(t, w, http.MethodPost, "/payments", packForm)
	assert.Equal(t, http.StatusForbidden, code)
}

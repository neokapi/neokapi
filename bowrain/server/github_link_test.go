package server

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/forge"
)

// githubLinkServer is a test server whose GitHub App signs people in through
// fakeGitHubSignIn, where "octo" (id 583231) signs in with "good-code".
func githubLinkServer(t *testing.T) *Server {
	t.Helper()
	s, _ := newTestServer(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	app, err := forge.NewGitHubApp("1", string(pemBytes), "app-secret")
	require.NoError(t, err)
	revoked := 0
	gh := fakeGitHubSignIn(t, &revoked)
	t.Cleanup(gh.Close)
	require.NoError(t, app.SetAPIBase(gh.URL))
	app.SetOAuthBase(gh.URL)
	app.SetOAuthClient("client-id", "client-secret")
	s.GitHubApp = app
	s.Config.AppPublicURL = "https://app.example"
	require.NoError(t, s.AuthStore.CreateUser(t.Context(), &platauth.User{ID: "u-bob", Email: "bob@example.com", Name: "Bob"}))
	return s
}

// linkCall calls a link handler as userID.
func linkCall(t *testing.T, h func(*echo.Context) error, method, userID, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(r, rec)
	c.Set("user_id", userID)
	require.NoError(t, h(c))
	return rec
}

// A member links the GitHub account they sign in to. The state names the
// member who started the link, an account belongs to one person, and the
// member can unlink it.
func TestGitHubAccountLink(t *testing.T) {
	s := githubLinkServer(t)
	state := func(user string) string {
		st, err := platauth.GenerateGitHubLinkState(user, "test-secret", time.Hour)
		require.NoError(t, err)
		return githubLinkStatePrefix + st
	}
	link := func(user, code, st string) *httptest.ResponseRecorder {
		return linkCall(t, s.HandleLinkGitHubAccount, http.MethodPost, user,
			`{"code":`+strconv.Quote(code)+`,"state":`+strconv.Quote(st)+`}`)
	}
	view := func(rec *httptest.ResponseRecorder) GitHubAccountView {
		var v GitHubAccountView
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &v))
		return v
	}

	rec := linkCall(t, s.HandleGitHubLinkURL, http.MethodGet, "test-user", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct{ URL string }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	u, err := url.Parse(out.URL)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(u.Query().Get("state"), githubLinkStatePrefix))
	assert.Equal(t, "https://app.example/github/setup", u.Query().Get("redirect_uri"))

	assert.Equal(t, http.StatusForbidden, link("test-user", "good-code", state("u-bob")).Code, "another member's state")
	setupState, err := platauth.GenerateSetupState("test-ws", "test-secret", time.Hour)
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, link("test-user", "good-code", setupState).Code, "installation setup state")
	assert.Equal(t, http.StatusBadGateway, link("test-user", "bad-code", state("test-user")).Code)
	assert.False(t, view(linkCall(t, s.HandleGetGitHubAccount, http.MethodGet, "test-user", "")).Linked)

	rec = link("test-user", "good-code", state("test-user"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	v := view(rec)
	assert.True(t, v.Linked)
	assert.Equal(t, "octo", v.Login)
	acct, err := s.forgeAccounts().ForgeAccountByID(t.Context(), auth.ForgeGitHub, 583231)
	require.NoError(t, err)
	require.NotNil(t, acct)
	assert.Equal(t, "test-user", acct.UserID)

	assert.Equal(t, http.StatusConflict, link("u-bob", "good-code", state("u-bob")).Code, "the account is someone else's")

	rec = linkCall(t, s.HandleUnlinkGitHubAccount, http.MethodDelete, "test-user", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.False(t, view(rec).Linked)
	require.Equal(t, http.StatusOK, link("u-bob", "good-code", state("u-bob")).Code, "once unlinked, another person may link it")
}

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/analytics"
	venueauth "github.com/neokapi/neokapi/host/venue/auth"
)

// A person says yes to usage data, signs in again, and works in a workspace and a project
// that have names. Nothing PostHog receives holds a name, an email address or a
// word of a document.
func TestEventsHoldNoNames(t *testing.T) {
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-secret"
	cfg.AllowInsecureDeviceAuth = true
	s := shutdownOnCleanup(t, NewServer(cfg))
	initTestStores(t, s)
	sent := sentToPostHog(t, s)

	form := func(path string, values url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, req)
		return rec
	}
	signIn := func() string {
		t.Helper()
		start := decodeJSON[venueauth.DeviceAuthResponse](t, form("/api/v1/auth/device/start", url.Values{"client_id": {"kapi-cli"}}))
		verified := form("/api/v1/auth/device/verify", url.Values{
			"user_code": {start.UserCode}, "email": {"ottoline@lovelace.example"}, "name": {"Ottoline Lovelace"},
		})
		require.Equal(t, http.StatusFound, verified.Code, verified.Body.String())
		return decodeJSON[struct {
			AccessToken string `json:"access_token"`
		}](t, form("/api/v1/auth/device/poll", url.Values{"device_code": {start.DeviceCode}})).AccessToken
	}
	session := signIn()

	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+session)
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, req)
		require.Less(t, rec.Code, 300, "%s %s: %s", method, path, rec.Body.String())
		return rec
	}
	call(http.MethodPut, "/api/v1/auth/me/usage-data", `{"allowed":true}`)
	session = signIn()
	call(http.MethodPost, "/api/v1/workspaces", `{"name":"Northwind Traders","slug":"northwind","type":"team"}`)
	project := decodeJSON[struct {
		ID string `json:"id"`
	}](t, call(http.MethodPost, "/api/v1/northwind/projects",
		`{"name":"Merger with Fabrikam","default_source_language":"en","target_languages":["fr"]}`))
	pushBlocks(t, s, s.GetEcho(), "Bearer "+session, project.ID, []pushBlockItem{
		{ID: "b1", Text: "The merger closes on Friday", ItemName: "docs/price-list.md"},
	})
	call(http.MethodPost, "/api/v1/northwind/invites", `{"email":"bob@contoso.example","role":"member"}`)
	call(http.MethodPost, "/api/v1/northwind/tokens", `{"name":"token of Ottoline","scopes":["*"]}`)
	call(http.MethodDelete, "/api/v1/northwind/"+project.ID, "")

	events, err := json.Marshal(sent())
	require.NoError(t, err)
	got := string(events)
	for _, event := range []string{
		analytics.EventUserLogin, analytics.EventWorkspaceCreated,
		analytics.EventProjectCreated, analytics.EventContentPushed, analytics.EventMemberInvited, analytics.EventAPITokenCreated, analytics.EventProjectDeleted,
	} {
		assert.Contains(t, got, `"event":"`+event+`"`)
	}
	// Each word has a letter that a random id in hexadecimal cannot have.
	for _, name := range []string{"@", "ottoline", "lovelace", "northwind", "fabrikam", "contoso", "closes", "price-list"} {
		assert.NotContains(t, strings.ToLower(got), name)
	}
}

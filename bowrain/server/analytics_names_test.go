package server

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	venueauth "github.com/neokapi/neokapi/host/venue/auth"
)

// postHogStandIn is a server on this machine in the place of PostHog. received
// returns every request so far, its address and its body.
func postHogStandIn(t *testing.T) (address string, received func() string) {
	t.Helper()
	var mu sync.Mutex
	var all strings.Builder
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := io.Reader(r.Body)
		if r.Header.Get("Content-Encoding") == "gzip" {
			zr, err := gzip.NewReader(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			body = zr
		}
		raw, _ := io.ReadAll(body)
		mu.Lock()
		defer mu.Unlock()
		all.WriteString(r.URL.String() + " " + string(raw) + "\n")
		_, _ = w.Write([]byte(`{"status":1}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() string {
		mu.Lock()
		defer mu.Unlock()
		return all.String()
	}
}

// A person signs up, signs in again, and works in a workspace and a project
// that have names. Nothing PostHog receives holds a name, an email address or a
// word of a document.
func TestEventsHoldNoNames(t *testing.T) {
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-secret"
	cfg.AllowInsecureDeviceAuth = true
	s := shutdownOnCleanup(t, NewServer(cfg))
	db := pgtest.NewTestDB(t)
	initTestStoresOnDB(t, s, db)
	address, received := postHogStandIn(t)
	client, err := analytics.NewPostHogClient("phc_test", address)
	require.NoError(t, err)
	s.PostHogClient = client
	s.Services.SetEventTracker(client)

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
			"user_code": {start.UserCode}, "email": {"ada@lovelace.example"}, "name": {"Ada Lovelace"},
		})
		require.Equal(t, http.StatusFound, verified.Code, verified.Body.String())
		return decodeJSON[struct {
			AccessToken string `json:"access_token"`
		}](t, form("/api/v1/auth/device/poll", url.Values{"device_code": {start.DeviceCode}})).AccessToken
	}
	signIn()
	// The next sign-in is a day later, and no longer the first one.
	_, err = db.ExecContext(t.Context(), `UPDATE users SET created_at = created_at - INTERVAL '1 day'`)
	require.NoError(t, err)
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
	call(http.MethodPost, "/api/v1/workspaces", `{"name":"Northwind Traders","slug":"northwind","type":"team"}`)
	project := decodeJSON[struct {
		ID string `json:"id"`
	}](t, call(http.MethodPost, "/api/v1/northwind/projects",
		`{"name":"Merger with Fabrikam","default_source_language":"en","target_languages":["fr"]}`))
	pushBlocks(t, s, s.GetEcho(), "Bearer "+session, project.ID, []pushBlockItem{
		{ID: "b1", Text: "The merger closes on Friday", ItemName: "docs/price-list.md"},
	})
	call(http.MethodPost, "/api/v1/northwind/invites", `{"email":"bob@contoso.example","role":"member"}`)
	call(http.MethodPost, "/api/v1/northwind/tokens", `{"name":"token of Ada","scopes":["*"]}`)
	call(http.MethodDelete, "/api/v1/northwind/"+project.ID, "")

	require.NoError(t, client.Close())
	got := received()
	for _, event := range []string{
		analytics.EventUserSignup, analytics.EventUserLogin, analytics.EventWorkspaceCreated,
		analytics.EventProjectCreated, analytics.EventContentPushed, analytics.EventMemberInvited, analytics.EventAPITokenCreated, analytics.EventProjectDeleted,
	} {
		assert.Contains(t, got, `"event":"`+event+`"`)
	}
	for _, name := range []string{"@", "ada", "lovelace", "northwind", "fabrikam", "contoso", "closes", "price-list"} {
		assert.NotContains(t, strings.ToLower(got), name)
	}
}

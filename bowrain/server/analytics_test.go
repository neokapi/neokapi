package server

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/analytics"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

func TestTrackEventsWithoutAClient(t *testing.T) {
	s := &Server{}
	assert.NotPanics(t, func() {
		s.trackEvent("ws-1", "test_event", map[string]any{"key": "value"})
		s.trackPersonEvent(t.Context(), "user-1", "test_event", nil)
	})
}

// sentToPostHog gives the server an analytics client whose events go to a
// stand-in on this machine, and returns the events it received so far.
func sentToPostHog(t *testing.T, s *Server) func() []map[string]any {
	t.Helper()
	var mu sync.Mutex
	var bodies [][]byte
	standIn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		bodies = append(bodies, raw)
		_, _ = w.Write([]byte(`{"status":1}`))
	}))
	t.Cleanup(standIn.Close)
	connect := func() {
		client, err := analytics.NewPostHogClient("phc_test", standIn.URL, s.usageDataConsent)
		require.NoError(t, err)
		s.PostHogClient = client
		s.Services.SetEventTracker(client)
		if s.WebhookHandler != nil {
			s.WebhookHandler.SetEventTracker(client)
		}
	}
	connect()
	return func() []map[string]any {
		t.Helper()
		// Closing the client sends what is queued.
		require.NoError(t, s.PostHogClient.Close())
		connect()
		mu.Lock()
		defer mu.Unlock()
		var events []map[string]any
		for _, raw := range bodies {
			var batch struct {
				Batch []map[string]any `json:"batch"`
			}
			require.NoError(t, json.Unmarshal(raw, &batch))
			events = append(events, batch.Batch...)
		}
		bodies = nil
		return events
	}
}

// callWithToken sends a request with a bearer token and returns the status and the body.
func callWithToken(t *testing.T, s *Server, token, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.GetEcho().ServeHTTP(rec, req)
	var got map[string]any
	if rec.Body.Len() > 0 {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got), "body: %s", rec.Body.String())
	}
	return rec.Code, got
}

// The server sends what a person does only while their answer is yes, whether
// they use an app or an API token of theirs. The answer is read for each event,
// so a no counts at once.
func TestPersonEventsFollowTheAnswer(t *testing.T) {
	s, session := newTestServer(t)
	sent := sentToPostHog(t, s)

	apiToken := "bwt_usagedata123456789abcdef0123456789abcdef0123456789abcdef012345"
	hash := sha256.Sum256([]byte(apiToken))
	require.NoError(t, s.AuthStore.CreateAPIToken(t.Context(), &platauth.APIToken{
		UserID: "test-user", WorkspaceID: "test-ws", Name: "ci", TokenPrefix: apiToken[:8], Scopes: `["*"]`,
	}, hex.EncodeToString(hash[:])))

	// The person creates a project in an app, and a job with their token
	// archives it.
	createAndArchive := func() {
		t.Helper()
		code, got := callWithToken(t, s, session, http.MethodPost, "/api/v1/test/projects",
			`{"name":"P","default_source_language":"en","target_languages":["fr"]}`)
		require.Equal(t, http.StatusCreated, code, "%v", got)
		id, _ := got["id"].(string)
		code, got = callWithToken(t, s, apiToken, http.MethodDelete, "/api/v1/test/"+id, "")
		require.Less(t, code, 300, "%v", got)
	}
	answer := func(allowed string) {
		t.Helper()
		code, got := callWithToken(t, s, session, http.MethodPut, "/api/v1/auth/me/usage-data", `{"allowed":`+allowed+`}`)
		require.Equal(t, http.StatusOK, code, "%v", got)
	}

	createAndArchive()
	assert.Empty(t, sent(), "without an answer")

	answer("true")
	createAndArchive()
	events := sent()
	require.Len(t, events, 2)
	assert.Equal(t, analytics.EventProjectCreated, events[0]["event"])
	assert.Equal(t, analytics.EventProjectDeleted, events[1]["event"])
	for _, e := range events {
		assert.Equal(t, "test-user", e["distinct_id"])
	}

	answer("false")
	createAndArchive()
	s.trackEvent("test-ws", analytics.EventPaymentFailed, analytics.Props("test-ws", ""))
	events = sent()
	require.Len(t, events, 1, "after a no, only the event without a person")
	assert.Equal(t, analytics.EventPaymentFailed, events[0]["event"])
}

// GET /auth/me returns the answer and whether this sign-in may show the
// question. Showing it once in each of two sign-ins ends it.
func TestUsageDataQuestion(t *testing.T) {
	s, _ := newTestServer(t)
	user := &platauth.User{ID: "test-user", Email: "test@example.com", Name: "Test"}
	signIn := func(sid string) string {
		t.Helper()
		token, err := platauth.GenerateSessionToken(user, sid, s.Config.JWTSecret, time.Hour)
		require.NoError(t, err)
		return token
	}
	usage := func(token string) map[string]any {
		t.Helper()
		code, me := callWithToken(t, s, token, http.MethodGet, "/api/v1/auth/me", "")
		require.Equal(t, http.StatusOK, code)
		got, _ := me["usage_data"].(map[string]any)
		require.NotNil(t, got)
		return got
	}
	ask := func(token string) bool {
		t.Helper()
		code, got := callWithToken(t, s, token, http.MethodPost, "/api/v1/auth/me/usage-data/ask", "")
		require.Equal(t, http.StatusOK, code, "%v", got)
		return got["ask"] == true
	}

	first, second, third := signIn("s-1"), signIn("s-2"), signIn("s-3")
	assert.Equal(t, map[string]any{"allowed": nil, "ask": true, "server_sends": false}, usage(first))
	assert.True(t, ask(first))
	assert.Equal(t, false, usage(first)["ask"], "a second page of the same sign-in")
	assert.False(t, ask(first))
	assert.Equal(t, true, usage(second)["ask"])
	assert.True(t, ask(second))
	assert.Equal(t, false, usage(third)["ask"])
	assert.False(t, ask(third))

	sentToPostHog(t, s)
	assert.Equal(t, true, usage(third)["server_sends"])

	code, got := callWithToken(t, s, third, http.MethodPut, "/api/v1/auth/me/usage-data", `{"allowed":true}`)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, map[string]any{"allowed": true, "ask": false, "server_sends": true}, got)
	assert.Equal(t, got, usage(first), "the answer belongs to the account")

	code, _ = callWithToken(t, s, third, http.MethodPut, "/api/v1/auth/me/usage-data", `{}`)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Equal(t, true, usage(third)["allowed"])
}

// An API token never answers for the person it belongs to, nor does a session
// that was exchanged for one.
func TestUsageDataAnswerIsThePersonsOwn(t *testing.T) {
	s, session := newTestServer(t)
	plain := "bwt_answers1234567890abcdef0123456789abcdef0123456789abcdef0123456"
	hash := sha256.Sum256([]byte(plain))
	token := &platauth.APIToken{UserID: "test-user", WorkspaceID: "test-ws", Name: "ci", TokenPrefix: plain[:8], Scopes: `["*"]`}
	require.NoError(t, s.AuthStore.CreateAPIToken(t.Context(), token, hex.EncodeToString(hash[:])))
	exchanged, err := platauth.GenerateExchangedToken(&platauth.User{ID: "test-user"}, token, s.Config.JWTSecret, time.Hour)
	require.NoError(t, err)

	for _, bearer := range []string{plain, exchanged} {
		code, _ := callWithToken(t, s, bearer, http.MethodPut, "/api/v1/auth/me/usage-data", `{"allowed":true}`)
		assert.Equal(t, http.StatusForbidden, code)
		code, _ = callWithToken(t, s, bearer, http.MethodPost, "/api/v1/auth/me/usage-data/ask", "")
		assert.Equal(t, http.StatusForbidden, code)
	}
	_, me := callWithToken(t, s, session, http.MethodGet, "/api/v1/auth/me", "")
	assert.Equal(t, map[string]any{"allowed": nil, "ask": true, "server_sends": false}, me["usage_data"])
}

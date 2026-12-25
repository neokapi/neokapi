package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/mailer"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupTestServerWithStores(t *testing.T) *Server {
	t.Helper()
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-secret"
	srv := shutdownOnCleanup(t, NewServer(cfg))
	initTestStores(t, srv)

	// Wire up activity and task stores using the same PostgreSQL DB as ContentStore.
	pgStore := srv.ContentStore.(*bstore.PostgresStore)
	db := pgStore.SQLDB()
	srv.ActivityStore = bstore.NewActivityStore(db)
	srv.TaskStore = bstore.NewTaskStore(db)
	srv.PreferenceStore = bstore.NewPreferenceStore(db)
	for _, name := range []string{"demo", "other"} {
		storekeytest.Workspace(t, db, name, name)
	}

	return srv
}

// A read of the preferences and a write have one shape, and a write changes
// only the channels it names, in one workspace.
func TestHandleNotificationPreferences_RoundTrip(t *testing.T) {
	srv := setupTestServerWithStores(t)
	m, err := mailer.New(&recordingSender{})
	require.NoError(t, err)
	srv.Mailer = m
	srv.Config.AppPublicURL = "https://bowrain.test"

	type preference struct {
		Category   string          `json:"category"`
		Channels   map[string]bool `json:"channels"`
		SendsEmail bool            `json:"sends_email"`
	}
	call := func(handle func(*echo.Context) error, method, ws, body string) (int, map[string]preference) {
		req := httptest.NewRequest(method, "/api/v1/"+ws+"/notification-preferences", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		c := srv.GetEcho().NewContext(req, rec)
		c.SetPathValues(echo.PathValues{{Name: "ws", Value: ws}})
		c.Set("workspace_id", ws)
		c.Set("user_id", "user-1")
		require.NoError(t, handle(c))
		var resp struct {
			Preferences []preference `json:"preferences"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		out := map[string]preference{}
		for _, p := range resp.Preferences {
			out[p.Category] = p
		}
		return rec.Code, out
	}

	status, prefs := call(srv.HandleGetNotificationPreferences, http.MethodGet, "demo", "")
	assert.Equal(t, http.StatusOK, status)
	assert.Len(t, prefs, 7)
	assert.Equal(t, preference{"task", map[string]bool{"web": true, "email": true, "push": true, "desktop": true}, true}, prefs["task"])
	var switches []string
	for name, p := range prefs {
		if p.SendsEmail {
			switches = append(switches, name)
			assert.True(t, p.Channels["email"], "%s emails until the person turns it off", name)
		}
	}
	assert.ElementsMatch(t, []string{"task", "quality", "automation"}, switches)

	status, prefs = call(srv.HandleUpdateNotificationPreferences, http.MethodPut, "demo", `{"preferences":[{"category":"task","channels":{"email":false}}]}`)
	assert.Equal(t, http.StatusOK, status)
	want := map[string]bool{"web": true, "email": false, "push": true, "desktop": true}
	assert.Equal(t, want, prefs["task"].Channels, "the answer holds the change")
	_, prefs = call(srv.HandleGetNotificationPreferences, http.MethodGet, "demo", "")
	assert.Equal(t, want, prefs["task"].Channels, "and so does the next read")
	_, prefs = call(srv.HandleGetNotificationPreferences, http.MethodGet, "other", "")
	assert.True(t, prefs["task"].Channels["email"], "another workspace keeps its own")

	status, _ = call(srv.HandleUpdateNotificationPreferences, http.MethodPut, "demo", `{"preferences":[{"category":"news","channels":{"email":false}}]}`)
	assert.Equal(t, http.StatusBadRequest, status)

	srv.Config.AppPublicURL = ""
	_, prefs = call(srv.HandleGetNotificationPreferences, http.MethodGet, "demo", "")
	assert.False(t, prefs["quality"].SendsEmail, "a server that sends no email has no switch to offer")
}

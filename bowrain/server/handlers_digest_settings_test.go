package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupDigestTestServer(t *testing.T) *Server {
	t.Helper()
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-secret"
	srv := shutdownOnCleanup(t, NewServer(cfg))
	initTestStores(t, srv)

	pgStore := srv.ContentStore.(*bstore.PostgresStore)
	srv.DigestStore = bstore.NewDigestStore(pgStore.SQLDB())

	return srv
}

func TestHandleGetDigestSettings_Default(t *testing.T) {
	srv := setupDigestTestServer(t)
	e := srv.GetEcho()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/ws-1/digest-settings", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "ws-1"}})
	c.Set("user_id", "user-1")

	err := srv.HandleGetDigestSettings(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec.Code)

	var settings bstore.DigestSettings
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &settings))
	assert.Equal(t, bstore.DigestOff, settings.Frequency)
	assert.Equal(t, "user-1", settings.UserID)
	assert.Equal(t, "ws-1", settings.WorkspaceID)
	assert.Equal(t, "UTC", settings.Timezone)
}

func TestHandleGetDigestSettings_NilStore(t *testing.T) {
	cfg := DefaultConfig()
	srv := shutdownOnCleanup(t, NewServer(cfg))
	initTestStores(t, srv)
	// DigestStore is nil by default.

	e := srv.GetEcho()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ws-1/digest-settings", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "ws-1"}})
	c.Set("user_id", "user-1")

	err := srv.HandleGetDigestSettings(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec.Code)

	var settings bstore.DigestSettings
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &settings))
	assert.Equal(t, bstore.DigestOff, settings.Frequency)
}

func TestHandleUpdateDigestSettings_Valid(t *testing.T) {
	srv := setupDigestTestServer(t)
	e := srv.GetEcho()

	body := `{"frequency":"weekly","timezone":"America/New_York","quiet_start":"22:00","quiet_end":"08:00"}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/ws-1/digest-settings", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "ws-1"}})
	c.Set("user_id", "user-1")

	err := srv.HandleUpdateDigestSettings(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec.Code)

	var settings bstore.DigestSettings
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &settings))
	assert.Equal(t, bstore.DigestWeekly, settings.Frequency)
	assert.Equal(t, "America/New_York", settings.Timezone)
	assert.Equal(t, "22:00", settings.QuietStart)
	assert.Equal(t, "08:00", settings.QuietEnd)
	assert.Equal(t, "user-1", settings.UserID)
	assert.Equal(t, "ws-1", settings.WorkspaceID)
}

func TestHandleUpdateDigestSettings_InvalidFrequency(t *testing.T) {
	srv := setupDigestTestServer(t)
	e := srv.GetEcho()

	body := `{"frequency":"hourly"}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/ws-1/digest-settings", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "ws-1"}})
	c.Set("user_id", "user-1")

	err := srv.HandleUpdateDigestSettings(c)
	require.Error(t, err)

	var he *echo.HTTPError
	require.ErrorAs(t, err, &he)
	assert.Equal(t, http.StatusBadRequest, he.Code)
}

func TestHandleUpdateDigestSettings_Off(t *testing.T) {
	srv := setupDigestTestServer(t)
	e := srv.GetEcho()

	body := `{"frequency":"off"}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/ws-1/digest-settings", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "ws-1"}})
	c.Set("user_id", "user-1")

	err := srv.HandleUpdateDigestSettings(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec.Code)

	var settings bstore.DigestSettings
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &settings))
	assert.Equal(t, bstore.DigestOff, settings.Frequency)
}

func TestHandleUpdateDigestSettings_NilStore(t *testing.T) {
	cfg := DefaultConfig()
	srv := shutdownOnCleanup(t, NewServer(cfg))
	initTestStores(t, srv)
	// DigestStore is nil by default.

	e := srv.GetEcho()
	body := `{"frequency":"daily"}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/ws-1/digest-settings", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "ws-1"}})
	c.Set("user_id", "user-1")

	err := srv.HandleUpdateDigestSettings(c)
	require.Error(t, err)

	var he *echo.HTTPError
	require.ErrorAs(t, err, &he)
	assert.Equal(t, http.StatusServiceUnavailable, he.Code)
}

func TestHandleUpdateDigestSettings_Roundtrip(t *testing.T) {
	srv := setupDigestTestServer(t)
	e := srv.GetEcho()

	// Update settings.
	body := `{"frequency":"weekly","timezone":"Europe/Berlin","quiet_start":"23:00","quiet_end":"07:00"}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/ws-1/digest-settings", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "ws-1"}})
	c.Set("user_id", "user-1")

	err := srv.HandleUpdateDigestSettings(c)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec.Code)

	// Read back via GET.
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/ws-1/digest-settings", nil)
	rec2 := httptest.NewRecorder()
	c2 := e.NewContext(req2, rec2)
	c2.SetPathValues(echo.PathValues{{Name: "ws", Value: "ws-1"}})
	c2.Set("user_id", "user-1")

	err = srv.HandleGetDigestSettings(c2)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec2.Code)

	var settings bstore.DigestSettings
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &settings))
	assert.Equal(t, bstore.DigestWeekly, settings.Frequency)
	assert.Equal(t, "Europe/Berlin", settings.Timezone)
	assert.Equal(t, "23:00", settings.QuietStart)
	assert.Equal(t, "07:00", settings.QuietEnd)
}

func TestDigestGoesToAMemberOfTheWorkspace(t *testing.T) {
	srv, _ := newTestServer(t)
	ctx := t.Context()
	require.NoError(t, srv.AuthStore.CreateUser(ctx, &platauth.User{ID: "nils", Email: "nils@example.com", Name: "Nils"}))

	to, err := srv.digestRecipient(ctx, "test-user", "test-ws")
	require.NoError(t, err)
	assert.Equal(t, &event.DigestRecipient{Email: "test@example.com", WorkspaceSlug: "test", WorkspaceName: "Test"}, to)

	for name, args := range map[string][2]string{
		"not in the workspace":  {"nils", "test-ws"},
		"the workspace is gone": {"test-user", "gone"},
	} {
		t.Run(name, func(t *testing.T) {
			to, err := srv.digestRecipient(ctx, args[0], args[1])
			require.NoError(t, err)
			assert.Nil(t, to)
		})
	}
}

package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/observe"
)

// A cookie POST without the CSRF header is refused with a 403, and the request
// log records the status the client received, at the client-error level.
func TestCSRFDenialLogsTheStatusTheClientGets(t *testing.T) {
	user := &platauth.User{ID: "user-1", Email: "test@example.com", Name: "Test"}
	token, err := platauth.GenerateToken(user, testSecret, time.Hour)
	require.NoError(t, err)

	var log bytes.Buffer
	s := &Server{}
	e := echo.New()
	e.HTTPErrorHandler = s.httpErrorHandler
	e.Use(observe.RequestLogMiddleware(slog.New(slog.NewJSONHandler(&log, nil)), observe.RequestLogConfig{
		DefaultLevel: slog.LevelInfo, ClientErrorLevel: slog.LevelWarn, ServerErrorLevel: slog.LevelError,
	}))
	called := false
	e.POST("/api/v1/:ws/:id/context/sessions", func(c *echo.Context) error {
		called = true
		return c.NoContent(http.StatusOK)
	}, AuthMiddleware(testSecret, nil))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/acme/p1/context/sessions", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	require.False(t, called, "the handler must not run")
	require.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "missing CSRF header")

	var record struct {
		Level    string `json:"level"`
		Internal string `json:"internal"`
		Response struct {
			Status int `json:"status"`
		} `json:"response"`
	}
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(log.Bytes()), &record), log.String())
	assert.Equal(t, rec.Code, record.Response.Status, "the logged status is the one the client received")
	assert.Equal(t, "WARN", record.Level)
	assert.Equal(t, errAccessDenied.Error(), record.Internal)
}

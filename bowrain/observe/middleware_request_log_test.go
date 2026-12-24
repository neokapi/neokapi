package observe

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// loggedEcho is an Echo with RequestLogMiddleware logging JSON into log.
type loggedEcho struct {
	*echo.Echo
	log *bytes.Buffer
}

// serve serves one request and returns the JSON records logged for it and the
// response.
func (e loggedEcho) serve(t *testing.T, r *http.Request) ([]map[string]any, *httptest.ResponseRecorder) {
	t.Helper()
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, r)
	var records []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(e.log.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &m))
		records = append(records, m)
	}
	return records, rec
}

func newLoggedEcho() loggedEcho {
	buf := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(buf, nil))
	e := echo.New()
	e.Use(RequestIDMiddleware())
	e.Use(RequestLogMiddleware(logger, RequestLogConfig{
		DefaultLevel:     slog.LevelInfo,
		ClientErrorLevel: slog.LevelWarn,
		ServerErrorLevel: slog.LevelError,
		SkipPaths:        []string{"/health"},
	}))
	return loggedEcho{Echo: e, log: buf}
}

func group(t *testing.T, rec map[string]any, key string) map[string]any {
	t.Helper()
	g, ok := rec[key].(map[string]any)
	require.Truef(t, ok, "record has no %q group: %v", key, rec)
	return g
}

// The monitoring dashboard and the CloudWatch latency filters read
// request.route, request.path, response.latency (nanoseconds) and
// response.status off this record.
func TestRequestLog_RecordShape(t *testing.T) {
	e := newLoggedEcho()
	e.POST("/api/v1/:ws/projects", func(c *echo.Context) error {
		return c.JSON(http.StatusCreated, map[string]string{"ok": "yes"})
	})

	r := httptest.NewRequest(http.MethodPost, "/api/v1/acme/projects?x=1", strings.NewReader(`{"a":1}`))
	r.Header.Set(echo.HeaderXRequestID, "req-123")
	records, rec := e.serve(t, r)
	require.Equal(t, http.StatusCreated, rec.Code)
	require.Len(t, records, 1)
	got := records[0]

	assert.Equal(t, "Incoming request", got["msg"])
	assert.Equal(t, "INFO", got["level"])
	assert.Equal(t, "req-123", got["id"])

	req := group(t, got, "request")
	assert.Equal(t, http.MethodPost, req["method"])
	assert.Equal(t, "/api/v1/acme/projects", req["path"])
	assert.Equal(t, "x", req["query"])
	assert.Equal(t, "/api/v1/:ws/projects", req["route"])
	assert.Equal(t, map[string]any{"ws": "acme"}, req["params"])
	assert.NotContains(t, req, "ip", "the record carries no client address")
	assert.InDelta(t, 0, req["length"], 0, "the handler read none of the body")
	for _, k := range []string{"time", "host", "referer"} {
		assert.Contains(t, req, k)
	}

	res := group(t, got, "response")
	assert.InDelta(t, float64(http.StatusCreated), res["status"], 0)
	assert.Greater(t, res["latency"], float64(0), "latency is a duration in nanoseconds")
	assert.InDelta(t, float64(len(rec.Body.String())), res["length"], 0)
	assert.Contains(t, res, "time")
}

// A handler error with no HTTP status is answered here as a 500 through the
// error handler, and logged with that status at the server-error level.
func TestRequestLog_BareErrorIsAnsweredAs500(t *testing.T) {
	e := newLoggedEcho()
	var handled []error
	e.HTTPErrorHandler = func(c *echo.Context, err error) {
		handled = append(handled, err)
		if r, _ := echo.UnwrapResponse(c.Response()); r != nil && r.Committed {
			return
		}
		_ = c.NoContent(echo.StatusCode(err))
	}
	cause := errors.New("database is gone")
	e.GET("/x", func(*echo.Context) error { return cause })

	records, rec := e.serve(t, httptest.NewRequest(http.MethodGet, "/x", nil))
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Len(t, handled, 2, "answered by the log middleware, then found committed at the end of the chain")
	he, ok := errors.AsType[*echo.HTTPError](handled[0])
	require.True(t, ok, "the error handler gets a 500 *echo.HTTPError wrapping the cause")
	assert.Equal(t, http.StatusInternalServerError, he.Code)
	require.ErrorIs(t, he, cause)

	require.Len(t, records, 1)
	assert.Equal(t, "ERROR", records[0]["level"])
	assert.Equal(t, "Internal Server Error", records[0]["msg"])
	assert.Equal(t, "database is gone", records[0]["internal"])
	assert.InDelta(t, float64(http.StatusInternalServerError), group(t, records[0], "response")["status"], 0)
}

// A handler that writes its answer and then returns an error with no HTTP
// status, as a permission gate writes a 403, is logged with the status the
// client received, at the client-error level, and is not answered again.
func TestRequestLog_AnsweredErrorKeepsItsStatus(t *testing.T) {
	e := newLoggedEcho()
	var handled []error
	e.HTTPErrorHandler = func(c *echo.Context, err error) {
		handled = append(handled, err)
		if r, _ := echo.UnwrapResponse(c.Response()); r != nil && r.Committed {
			return
		}
		_ = c.NoContent(echo.StatusCode(err))
	}
	cause := errors.New("access denied")
	e.POST("/x", func(c *echo.Context) error {
		_ = c.JSON(http.StatusForbidden, map[string]string{"error": "missing CSRF header"})
		return cause
	})

	records, rec := e.serve(t, httptest.NewRequest(http.MethodPost, "/x", nil))
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "missing CSRF header")
	require.Len(t, handled, 1, "only the end of the chain sees the error, and finds it committed")
	he, ok := errors.AsType[*echo.HTTPError](handled[0])
	require.True(t, ok)
	assert.Equal(t, http.StatusForbidden, he.Code)
	require.ErrorIs(t, he, cause)

	require.Len(t, records, 1)
	assert.Equal(t, "WARN", records[0]["level"])
	assert.Equal(t, "Forbidden", records[0]["msg"])
	assert.Equal(t, "access denied", records[0]["internal"])
	assert.InDelta(t, float64(rec.Code), group(t, records[0], "response")["status"], 0)
}

// An error after a success status was written, such as a stream that broke
// midway, is still logged as a server error.
func TestRequestLog_ErrorAfterSuccessIsAServerError(t *testing.T) {
	e := newLoggedEcho()
	e.GET("/x", func(c *echo.Context) error {
		c.Response().WriteHeader(http.StatusOK)
		_, _ = c.Response().Write([]byte("partial"))
		return errors.New("stream broke")
	})

	records, _ := e.serve(t, httptest.NewRequest(http.MethodGet, "/x", nil))
	require.Len(t, records, 1)
	assert.Equal(t, "ERROR", records[0]["level"])
	assert.Equal(t, "stream broke", records[0]["internal"])
	assert.InDelta(t, float64(http.StatusInternalServerError), group(t, records[0], "response")["status"], 0)
}

// The router's own 404 is logged as a 404 with no route, at the client-error
// level, and returned for the error handler to answer.
func TestRequestLog_UnmatchedRoute(t *testing.T) {
	e := newLoggedEcho()
	e.GET("/known", func(c *echo.Context) error { return c.NoContent(http.StatusOK) })

	records, rec := e.serve(t, httptest.NewRequest(http.MethodGet, "/unknown", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	require.Len(t, records, 1)
	assert.Equal(t, "WARN", records[0]["level"])
	assert.Equal(t, "Not Found", records[0]["msg"])
	assert.Empty(t, group(t, records[0], "request")["route"])
	assert.Empty(t, group(t, records[0], "request")["params"])
	assert.InDelta(t, float64(http.StatusNotFound), group(t, records[0], "response")["status"], 0)
}

// A path served for another method is logged as a 405 with the route pattern
// and no parameters.
func TestRequestLog_MethodNotAllowed(t *testing.T) {
	e := newLoggedEcho()
	e.GET("/files/*", func(c *echo.Context) error { return c.NoContent(http.StatusOK) })

	records, rec := e.serve(t, httptest.NewRequest(http.MethodPost, "/files/a/b", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	require.Len(t, records, 1)
	assert.Equal(t, "Method Not Allowed", records[0]["msg"])
	assert.Equal(t, "/files/*", group(t, records[0], "request")["route"])
	assert.Empty(t, group(t, records[0], "request")["params"])
}

func TestRequestLog_SkipPaths(t *testing.T) {
	e := newLoggedEcho()
	e.GET("/health", func(c *echo.Context) error { return c.NoContent(http.StatusOK) })

	records, rec := e.serve(t, httptest.NewRequest(http.MethodGet, "/health", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, records)
}

// The request length counts the body bytes the handler read.
func TestRequestLog_RequestLength(t *testing.T) {
	e := newLoggedEcho()
	e.POST("/x", func(c *echo.Context) error {
		var v map[string]any
		if err := c.Bind(&v); err != nil {
			return err
		}
		return c.NoContent(http.StatusNoContent)
	})

	body := `{"name":"value"}`
	r := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(body))
	r.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	records, rec := e.serve(t, r)
	assert.Equal(t, http.StatusNoContent, rec.Code)
	require.Len(t, records, 1)
	assert.InDelta(t, float64(len(body)), group(t, records[0], "request")["length"], 0)
}

// Nothing a person wrote or was given in an address reaches the record: the
// words of a search, a one-time code, or the token in a referer.
func TestRequestLog_KeepsTheValuesOfAnAddressOut(t *testing.T) {
	newEcho := func() loggedEcho {
		e := newLoggedEcho()
		e.GET("/api/v1/:ws/terms", func(c *echo.Context) error { return c.NoContent(http.StatusOK) })
		e.GET("/api/v1/auth/callback", func(c *echo.Context) error { return c.NoContent(http.StatusOK) })
		e.POST("/api/v1/join/:code", func(c *echo.Context) error { return c.NoContent(http.StatusOK) })
		e.GET("/*", func(c *echo.Context) error { return c.NoContent(http.StatusOK) })
		return e
	}
	for name, tt := range map[string]struct {
		method, target, referer string
		// want holds the keys the record keeps, and what they say.
		want map[string]any
	}{
		"a search": {
			http.MethodGet, "/api/v1/acme/terms?q=secret%20merger&limit=20&q=secret+again",
			"https://app.example/acme/context/terms?q=secret%20merger#words=secret",
			map[string]any{
				"path": "/api/v1/acme/terms", "query": "q&limit", "params": map[string]any{"ws": "acme"},
				"referer": "https://app.example/acme/context/terms",
			},
		},
		"a sign-in": {
			http.MethodGet, "/api/v1/auth/callback?code=secret-code&state=secret-state",
			"https://secret-user:secret-password@id.example/authorize?token=secret-token",
			map[string]any{
				"path": "/api/v1/auth/callback", "query": "code&state", "params": map[string]any{},
				"referer": "https://id.example/authorize",
			},
		},
		"an invitation": {
			http.MethodPost, "/api/v1/join/secret-invite",
			"https://app.example/join/secret-invite",
			map[string]any{
				"path": "/api/v1/join/[code]", "query": "", "params": map[string]any{"code": "[code]"},
				"referer": "https://app.example/join/[code]",
			},
		},
		"a claim link": {
			http.MethodGet, "/claim/clm_secret",
			"https://app.example/claim/clm_secret",
			map[string]any{
				"path": "/claim/[code]", "query": "", "params": map[string]any{"*": "[code]"},
				"referer": "https://app.example/claim/[code]",
			},
		},
		"a value cut by its own ampersand": {
			http.MethodGet, "/api/v1/acme/terms?q=terms&secret&se%63ret=x",
			"secret text, not an address",
			map[string]any{
				"path": "/api/v1/acme/terms", "query": "q&?", "params": map[string]any{"ws": "acme"},
				"referer": "",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEcho()
			r := httptest.NewRequest(tt.method, tt.target, nil)
			r.Header.Set("Referer", tt.referer)
			records, rec := e.serve(t, r)
			require.Equal(t, http.StatusOK, rec.Code)
			require.Len(t, records, 1)
			req := group(t, records[0], "request")
			for key, want := range tt.want {
				assert.Equal(t, want, req[key], key)
			}
			assert.NotContains(t, e.log.String(), "secret")
			assert.NotContains(t, e.log.String(), "se%63ret")
		})
	}
}

// A request cannot make the record grow with names of its own.
func TestQueryNames_ListsABoundedNumber(t *testing.T) {
	var raw strings.Builder
	for i := range 1000 {
		raw.WriteString("n" + strconv.Itoa(i) + "=v&")
	}
	names := strings.Split(queryNames(raw.String()), "&")
	assert.Len(t, names, maxQueryNames+1)
	assert.Equal(t, "...", names[maxQueryNames])

	assert.Empty(t, queryNames(""))
	assert.Equal(t, "filter[a]&page.size&?", queryNames("filter[a]=1&&page.size=2&"+strings.Repeat("a", 41)+"=3"))
}

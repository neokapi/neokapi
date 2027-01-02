package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// A request its client ended is recorded with status 499 and leaves no line at
// ERROR, which the server_error_count alarm counts. A failure stays one: with
// the client still there, and with another cause when the client is gone.
func TestClientLeft_IsNoServerError(t *testing.T) {
	refused := errors.New("dial tcp: connection refused")
	stopped := fmt.Errorf("query block stats: %w", context.Canceled)
	unsent := fmt.Errorf("write the tree: %w", &net.OpError{Op: "write", Net: "tcp", Err: os.NewSyscallError("write", syscall.EPIPE)})
	lookup := func(store *stubAuthStore) func(c *echo.Context) error {
		return func(c *echo.Context) error {
			c.SetPathValues(echo.PathValues{{Name: "ws", Value: "acme"}})
			c.Set("user_id", "u-1")
			return WorkspaceAccessMiddleware(store)(func(*echo.Context) error { return nil })(c)
		}
	}
	for _, tc := range []struct {
		name   string
		stays  bool
		answer echo.HandlerFunc
		status int
	}{
		{"a read stops", false, func(c *echo.Context) error { return serverErr(c, stopped) }, statusClientClosed},
		{"a read stops under a 503", false, func(c *echo.Context) error { return serverErrStatus(c, http.StatusServiceUnavailable, stopped) }, statusClientClosed},
		{"a transaction was rolled back", false, func(c *echo.Context) error { return fmt.Errorf("commit: %w", sql.ErrTxDone) }, statusClientClosed},
		{"the workspace lookup stops", false, lookup(&stubAuthStore{workspaceErr: stopped}), statusClientClosed},
		{"the permission lookup stops", false, func(c *echo.Context) error { return permissionsUnavailable(c, stopped) }, statusClientClosed},
		{"a stream stops", false, func(c *echo.Context) error {
			_ = c.String(http.StatusOK, "partial")
			return stopped
		}, http.StatusOK},

		{"the answer cannot be written", false, func(c *echo.Context) error {
			_ = c.String(http.StatusOK, "partial")
			return unsent
		}, http.StatusOK},
		{"another connection breaks", true, func(c *echo.Context) error { return serverErr(c, unsent) }, http.StatusInternalServerError},
		{"the database is gone", false, func(c *echo.Context) error { return serverErr(c, refused) }, http.StatusInternalServerError},
		{"a handler panics", false, func(*echo.Context) error { panic("handler exploded") }, http.StatusInternalServerError},
		{"the server stops a read of its own", true, func(c *echo.Context) error { return serverErr(c, stopped) }, http.StatusInternalServerError},
		{"the workspace lookup fails", true, lookup(&stubAuthStore{workspaceErr: refused}), http.StatusServiceUnavailable},
		{"the permission lookup fails", true, func(c *echo.Context) error { return permissionsUnavailable(c, refused) }, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })

			ctx, leave := context.WithCancel(t.Context())
			defer leave()
			e := wireEcho(t)
			e.GET("/test/left", func(c *echo.Context) error {
				if !tc.stays {
					leave()
				}
				return tc.answer(c)
			})
			buf.Reset()
			rec, _ := serveWire(e, httptest.NewRequestWithContext(ctx, http.MethodGet, "/test/left", nil))
			assert.Equal(t, tc.status, rec.Code)

			failures, recorded := 0, 0
			for line := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
				var r struct {
					Level    string
					Response struct{ Status int }
				}
				require.NoError(t, json.Unmarshal([]byte(line), &r))
				if r.Level == "ERROR" {
					failures++
				}
				if r.Response.Status != 0 {
					recorded = r.Response.Status
				}
			}
			assert.Equal(t, tc.status, recorded, "the request log records the status")
			assert.Equal(t, tc.status >= http.StatusInternalServerError, failures > 0, buf.String())
		})
	}
}

// The driver's error for a query that ends with its request is one clientLeft
// recognizes, while the query runs in PostgreSQL.
func TestClientLeft_StopsAQueryOfPostgres(t *testing.T) {
	s, _ := newTestServer(t)
	db := s.ContentStore.(*bstore.PostgresStore).DB()
	const query = "SELECT pg_sleep(60) /* TestClientLeft_StopsAQueryOfPostgres */"
	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	c := echo.New().NewContext(httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil), httptest.NewRecorder())
	ended := make(chan error, 1)
	go func() {
		_, err := db.ExecContext(ctx, query)
		ended <- err
	}()
	require.Eventually(t, func() bool {
		var n int
		err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM pg_stat_activity WHERE query = $1 AND state = 'active'", query).Scan(&n)
		return err == nil && n == 1
	}, 10*time.Second, 10*time.Millisecond)
	leave()
	err := <-ended
	require.Error(t, err)
	assert.True(t, clientLeft(c, err), "%T %v", err, err)
}

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A stream route asked about a stream or tag that does not exist, in a project
// that does not exist either, answers 404 with its own words, and the store's
// "no rows" error stays out of the answer. A write gets the same answer as a
// read.
func TestStreamRoutes_AMissingStreamIsNotFound(t *testing.T) {
	srv, token := newTestServer(t)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/test/no-such-project/streams/feature"},
		{http.MethodPatch, "/api/v1/test/no-such-project/streams/feature"},
		{http.MethodDelete, "/api/v1/test/no-such-project/streams/feature"},
		{http.MethodPost, "/api/v1/test/no-such-project/streams/feature/merge"},
		{http.MethodGet, "/api/v1/test/no-such-project/streams/feature/diff"},
		{http.MethodGet, "/api/v1/test/no-such-project/tags/v1"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			srv.GetEcho().ServeHTTP(rec, req)
			assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
			assert.NotContains(t, rec.Body.String(), "sql:")
			assert.NotContains(t, rec.Body.String(), "scan ")
		})
	}
}

// A connector fetch or publish that names no project is the caller's mistake:
// 400, not the service's "project ID is required" as a server failure.
func TestConnectorTransfer_NoProjectIsABadRequest(t *testing.T) {
	srv, token := newTestServer(t)
	for _, path := range []string{
		"/api/v1/test/connectors/c1/fetch",
		"/api/v1/test/connectors/c1/publish",
	} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			srv.GetEcho().ServeHTTP(rec, req)
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), "project_id")
		})
	}
}

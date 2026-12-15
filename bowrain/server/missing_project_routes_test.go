package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A project route asked about a project that does not exist, deleted or
// never created, answers 404 rather than failing with the store's
// "no rows" error.
func TestProjectRoutes_AMissingProjectIsNotFound(t *testing.T) {
	srv, token := newTestServer(t)
	for _, path := range []string{
		"/api/v1/test/no-such-project/terms/suggestions",
		"/api/v1/test/no-such-project/voice/suggestions",
		"/api/v1/test/no-such-project/context/pinned",
		"/api/v1/test/no-such-project/context/pinned/c1/review",
		"/api/v1/test/no-such-project/streams/feature/diff",
	} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			srv.GetEcho().ServeHTTP(rec, req)
			assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
		})
	}
}

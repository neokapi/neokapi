package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
)

// A claim token is good until it expires. Past its expiry it is refused at
// authentication with the answer an unknown token gets, though the purge job
// has not yet deleted it.
func TestClaimToken_AnExpiredTokenIsRefused(t *testing.T) {
	s, _ := newTestServer(t)
	pid, claim := anonymousProject(t, s, "")
	ref := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+pid+"/sync/main/ref", nil)
		req.Header.Set("Authorization", "ClaimToken "+claim)
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, req)
		return rec
	}

	live := ref()
	require.NotEqual(t, http.StatusUnauthorized, live.Code, "a live claim token authenticates: %s", live.Body.String())

	pg, ok := s.AuthStore.(*auth.PostgresAuthStore)
	require.True(t, ok)
	_, err := pg.DB().ExecContext(t.Context(),
		`UPDATE unclaimed_projects SET expires_at = $2 WHERE project_id = $1`, pid, time.Now().Add(-time.Minute))
	require.NoError(t, err)

	expired := ref()
	assert.Equal(t, http.StatusUnauthorized, expired.Code, expired.Body.String())
	assert.Contains(t, expired.Body.String(), "invalid claim token")
}

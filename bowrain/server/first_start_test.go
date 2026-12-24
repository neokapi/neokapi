package server

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// A server started on a database that holds nothing serves its first person:
// no workspace has a store of its own yet, and every table has to be there.
func TestFirstStartOnAnEmptyDatabase(t *testing.T) {
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-secret"
	cfg.DatabaseURL = pgtest.NewEmptyDatabase(t)
	srv := shutdownOnCleanup(t, NewServer(cfg))
	require.NoError(t, srv.StartupError())

	ada := &platauth.User{ID: "ada", Email: "ada@fernwell.test", Name: "Ada"}
	require.NoError(t, srv.AuthStore.CreateUser(t.Context(), ada))
	token, err := platauth.GenerateToken(ada, cfg.JWTSecret, time.Hour)
	require.NoError(t, err)

	code, body := postJSON(t, srv.GetEcho(), token, "/api/v1/auth/me/onboarding", `{"slug":"ada"}`)
	assert.Equal(t, http.StatusOK, code, "the workspace of one's own: %v", body)
	for slug, want := range map[string]int{"fernwell": http.StatusCreated, "ada": http.StatusBadRequest} {
		code, body = postJSON(t, srv.GetEcho(), token, "/api/v1/workspaces", fmt.Sprintf(`{"name":"New","slug":%q}`, slug))
		assert.Equal(t, want, code, "a workspace at %s: %v", slug, body)
	}
}

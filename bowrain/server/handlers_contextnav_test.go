package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
)

// The navigation routes read through the project group, so they answer what
// its siblings answer to a caller who may not see the project: nothing.
func TestContextNavRoutes(t *testing.T) {
	s, ownerToken := newTestServer(t)
	attackerToken := addWorkspaceWithOwner(t, s, "attacker-ws", "attacker", "attacker-user", "attacker@example.com")
	require.NoError(t, s.ContentStore.CreateProject(t.Context(), &platstore.Project{
		ID: "nav-proj", Name: "Nav", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: "test-ws",
	}))
	storeItemBlock(t, s.ContentStore, "nav-proj", "en.json", model.NewBlock("b1", "Departing soon"))

	get := func(path, token string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, req)
		return rec
	}

	t.Run("the owner reads the map", func(t *testing.T) {
		rec := get("/api/v1/test/nav-proj/context/map", ownerToken)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var m contextnav.MapSummary
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &m))
		assert.Equal(t, 1, m.Blocks)
		require.Len(t, m.Tiles, 1)
		require.NotNil(t, m.Tiles[0].Health.Stale, "the server grades its decisions per file")
		assert.Equal(t, 0, *m.Tiles[0].Health.Stale)
	})

	t.Run("the owner walks from the file to its block", func(t *testing.T) {
		rec := get("/api/v1/test/nav-proj/context/neighbours?node=document:en.json", ownerToken)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var n contextnav.NeighboursAnswer
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &n))
		require.NotEmpty(t, n.Shelves)
		assert.Equal(t, 1, n.Shelves[0].Total)
		assert.Equal(t, "Departing soon", n.Shelves[0].Items[0].Text)
	})

	t.Run("a member of another workspace reads nothing", func(t *testing.T) {
		for _, path := range []string{
			"/api/v1/attacker/nav-proj/context/map",
			"/api/v1/attacker/nav-proj/context/neighbours?node=document:en.json",
			"/api/v1/attacker/nav-proj/context/similar?block=x&mode=point",
		} {
			assert.Equal(t, http.StatusNotFound, get(path, attackerToken).Code, path)
		}
	})

	t.Run("an anonymous request reads nothing", func(t *testing.T) {
		assert.Equal(t, http.StatusUnauthorized, get("/api/v1/test/nav-proj/context/map", "").Code)
	})

	t.Run("a malformed or unknown node is refused", func(t *testing.T) {
		assert.Equal(t, http.StatusBadRequest, get("/api/v1/test/nav-proj/context/neighbours?node=nonsense", ownerToken).Code)
		assert.Equal(t, http.StatusBadRequest, get("/api/v1/test/nav-proj/context/similar?block=x&mode=fuzzy", ownerToken).Code)
		assert.Equal(t, http.StatusNotFound, get("/api/v1/test/nav-proj/context/neighbours?node=block:missing", ownerToken).Code)
	})
}

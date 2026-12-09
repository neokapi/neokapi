package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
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

	t.Run("a slice filters to the files on no value of an axis", func(t *testing.T) {
		rec := get("/api/v1/test/nav-proj/context/map?group_by=file&where="+url.QueryEscape("market="), ownerToken)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var m contextnav.MapSummary
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &m))
		assert.Equal(t, []contextnav.AxisFilter{{Axis: "market", Value: ""}}, m.Where)
		require.Len(t, m.Tiles, 1, "a project with no governance places its file on no market")
		assert.Equal(t, "en.json", m.Tiles[0].Value)
	})

	t.Run("a slice asked wrongly is the caller's mistake", func(t *testing.T) {
		for _, q := range []string{
			"group_by=" + url.QueryEscape("Not An Axis"),
			"group_by=file&where=" + url.QueryEscape("collection="),
			"group_by=file&where=market",
		} {
			rec := get("/api/v1/test/nav-proj/context/map?"+q, ownerToken)
			assert.Equal(t, http.StatusBadRequest, rec.Code, "%s: %s", q, rec.Body.String())
		}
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

	t.Run("explain before any push carried governance names what it cannot trace", func(t *testing.T) {
		rec := get("/api/v1/test/nav-proj/context/explain?path=en.json", ownerToken)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var e contextnav.ExplainAnswer
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &e))
		statuses := map[string]string{}
		for _, a := range e.Aspects {
			statuses[a.Aspect] = a.Status
			assert.NotEmpty(t, a.Note, "%s says why", a.Aspect)
		}
		assert.Equal(t, map[string]string{
			contextnav.AspectVoice:       contextnav.AspectUnavailable,
			contextnav.AspectTerms:       contextnav.AspectUnavailable,
			contextnav.AspectConstraints: contextnav.AspectUnavailable,
			contextnav.AspectSpanRules:   contextnav.AspectUnavailable,
		}, statuses)
		assert.Equal(t, http.StatusBadRequest, get("/api/v1/test/nav-proj/context/explain", ownerToken).Code)
	})

	t.Run("the decision context of a project with no governance document reports the decision and no reconstruction", func(t *testing.T) {
		ds, ok := s.ContentStore.(platstore.DecisionStore)
		require.True(t, ok)
		_, err := ds.UpsertUnitDecisions(t.Context(), "nav-proj", "main", []venue.UnitDecision{{
			ItemName: "en.json", Unit: "b1", Variant: "fr", Status: string(model.TargetStatusEstablished),
			ReviewState: venue.ReviewStateApproved, DecidedAt: "2026-11-01T10:00:00Z", GoverningFingerprint: "fp-1",
		}})
		require.NoError(t, err)
		id := url.QueryEscape("decision:" + contextnav.DecisionRefID("en.json", "b1", "fr"))
		rec := get("/api/v1/test/nav-proj/context/decision?decision="+id, ownerToken)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var d contextnav.DecisionContextAnswer
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &d))
		assert.Equal(t, "fp-1", d.Decision.GoverningFingerprint)
		assert.Equal(t, contextnav.CheckUnavailable, d.Check)
		assert.Nil(t, d.Then)
		assert.NotEmpty(t, d.Notes)

		missing := url.QueryEscape(contextnav.DecisionRefID("en.json", "b2", "fr"))
		assert.Equal(t, http.StatusNotFound, get("/api/v1/test/nav-proj/context/decision?decision="+missing, ownerToken).Code)
		assert.Equal(t, http.StatusBadRequest, get("/api/v1/test/nav-proj/context/decision?decision=x", ownerToken).Code)
	})

	t.Run("a member of another workspace reads nothing", func(t *testing.T) {
		for _, path := range []string{
			"/api/v1/attacker/nav-proj/context/explain?path=en.json",
			"/api/v1/attacker/nav-proj/context/decision?decision=" + url.QueryEscape(contextnav.DecisionRefID("en.json", "b1", "fr")),
			"/api/v1/attacker/nav-proj/context/map",
			"/api/v1/attacker/nav-proj/context/neighbours?node=document:en.json",
			"/api/v1/attacker/nav-proj/context/similar?block=x&mode=point",
		} {
			assert.Equal(t, http.StatusNotFound, get(path, attackerToken).Code, path)
		}
	})

	t.Run("an anonymous request reads nothing", func(t *testing.T) {
		assert.Equal(t, http.StatusUnauthorized, get("/api/v1/test/nav-proj/context/map", "").Code)
		assert.Equal(t, http.StatusUnauthorized, get("/api/v1/test/nav-proj/context/explain?path=en.json", "").Code)
		assert.Equal(t, http.StatusUnauthorized, get("/api/v1/test/nav-proj/context/decision?decision="+url.QueryEscape(contextnav.DecisionRefID("en.json", "b1", "fr")), "").Code)
	})

	t.Run("a malformed or unknown node is refused", func(t *testing.T) {
		assert.Equal(t, http.StatusBadRequest, get("/api/v1/test/nav-proj/context/neighbours?node=nonsense", ownerToken).Code)
		assert.Equal(t, http.StatusBadRequest, get("/api/v1/test/nav-proj/context/similar?block=x&mode=fuzzy", ownerToken).Code)
		assert.Equal(t, http.StatusNotFound, get("/api/v1/test/nav-proj/context/neighbours?node=block:missing", ownerToken).Code)
	})
}

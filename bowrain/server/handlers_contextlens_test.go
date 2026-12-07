package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// The lenses read through the project group: the owner reads them, and a
// member of another workspace and an anonymous caller read nothing. Each
// lens reads and writes nothing.
func TestContextLensRoutes(t *testing.T) {
	s, ownerToken := newTestServer(t)
	attackerToken := addWorkspaceWithOwner(t, s, "attacker-ws", "attacker", "attacker-user", "attacker@example.com")
	ctx := t.Context()
	require.NoError(t, s.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "lens-proj", Name: "Lens", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: "test-ws",
	}))
	storeItemBlock(t, s.ContentStore, "lens-proj", "en.json", model.NewBlock("b1", "Departing soon"))
	storeItemBlock(t, s.ContentStore, "lens-proj", "de.json", model.NewBlock("b2", "Arriving soon"))
	ds, ok := s.ContentStore.(platstore.DecisionStore)
	require.True(t, ok)
	_, err := ds.UpsertUnitDecisions(ctx, "lens-proj", "main", []venue.UnitDecision{
		{ItemName: "en.json", Unit: "b1", Variant: "fr", Status: string(model.TargetStatusEstablished),
			ReviewState: venue.ReviewStateApproved, DecidedBy: "ana", DecidedAt: "2026-12-01T10:00:00Z"},
		{ItemName: "de.json", Unit: "b2", Variant: "fr", Status: string(model.TargetStatusEstablished),
			DecidedBy: "ana", DecidedAt: "2026-12-03T09:00:00Z", Assignee: "ben"},
		// One by the workspace's own member, and one by a user of another
		// workspace, whose name the lens must not reveal.
		{ItemName: "en.json", Unit: "b1", Variant: "nb", Status: string(model.TargetStatusEstablished),
			DecidedBy: "test-user", DecidedAt: "2026-12-03T10:00:00Z"},
		{ItemName: "de.json", Unit: "b2", Variant: "nb", Status: string(model.TargetStatusEstablished),
			DecidedBy: "attacker-user", DecidedAt: "2026-12-03T11:00:00Z"},
	})
	require.NoError(t, err)
	s.ActivityStore = bstore.NewActivityStore(auditTestDB(t, s))
	require.NoError(t, s.ActivityStore.Create(ctx, &bstore.Activity{
		ID: "push-1", WorkspaceID: "test-ws", ProjectID: "lens-proj", Type: "sync.push", Kind: bstore.FeedKindPush,
		Summary: "pushed", CreatedAt: time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC),
	}))
	require.NoError(t, s.ActivityStore.Create(ctx, &bstore.Activity{
		ID: "push-other", WorkspaceID: "attacker-ws", ProjectID: "other-proj", Type: "sync.push", Kind: bstore.FeedKindPush,
		Summary: "pushed elsewhere", CreatedAt: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC),
	}))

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
	lens := func(query string) contextnav.LensSummary {
		t.Helper()
		rec := get("/api/v1/test/lens-proj/context/lens?"+query, ownerToken)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var l contextnav.LensSummary
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &l))
		return l
	}
	decisions, err := ds.ListUnitDecisions(ctx, "lens-proj", "main")
	require.NoError(t, err)

	t.Run("people are sized by the decisions they recorded, with the reviews waiting on them", func(t *testing.T) {
		l := lens("lens=people&group_by=kind")
		sizes, waiting := map[string]int{}, map[string]int{}
		for _, tile := range l.Tiles {
			sizes[tile.Ref.ID] = tile.Size
			require.NotNil(t, tile.Shade.Waiting, "the server assigns reviews")
			waiting[tile.Ref.ID] = *tile.Shade.Waiting
		}
		assert.Equal(t, 2, sizes["ana"])
		assert.Equal(t, 1, waiting["ben"], "the unreviewed decision assigned to ben waits on him")
		assert.Equal(t, 0, waiting["ana"])
		require.Len(t, l.Groups, 3)
	})

	t.Run("a person is named only when they are a member of the workspace", func(t *testing.T) {
		labels := map[string]string{}
		for _, tile := range lens("lens=people").Tiles {
			labels[tile.Ref.ID] = tile.Ref.Label
		}
		require.Contains(t, labels, "attacker-user")
		assert.Empty(t, labels["attacker-user"], "a user of another workspace is never named")
		assert.Equal(t, "Test", labels["test-user"], "a member is named")
	})

	t.Run("a file filter narrows the people lens", func(t *testing.T) {
		l := lens("lens=people&where=file=en.json")
		require.True(t, l.Filtered)
		assert.Equal(t, 1, l.Files)
		for _, tile := range l.Tiles {
			if tile.Ref.ID == "ana" {
				assert.Equal(t, 1, tile.Size)
			}
			if tile.Ref.ID == "ben" {
				assert.Equal(t, 0, *tile.Shade.Waiting, "ben's review sits in the other file")
			}
		}
	})

	t.Run("the time strip counts decisions and pushes by day", func(t *testing.T) {
		l := lens("lens=time&periods=7&until=2026-12-04T12:00:00Z")
		require.Len(t, l.Tiles, 7)
		byDay := map[string]map[string]int{}
		for _, tile := range l.Tiles {
			byDay[tile.Ref.ID] = tile.Kinds
		}
		assert.Equal(t, 1, byDay["2026-12-01"][contextnav.OpKindDecision])
		assert.Equal(t, 3, byDay["2026-12-03"][contextnav.OpKindDecision], "ana's, the member's and the outsider's")
		if s.ActivityStore != nil {
			assert.Equal(t, 1, byDay["2026-12-02"][contextnav.OpKindPush])
		}
		assert.Equal(t, "2026-12-04", l.Tiles[6].Ref.ID)
	})

	t.Run("the terms and voices lenses answer with what the server holds", func(t *testing.T) {
		terms := lens("lens=terms&group_by=status")
		require.Len(t, terms.Groups, 4)
		voices := lens("lens=voices")
		assert.NotNil(t, voices.Tiles)
	})

	t.Run("a bad lens, grouping or period is a bad request", func(t *testing.T) {
		for _, q := range []string{"lens=colour", "lens=", "lens=places", "lens=terms&group_by=kind", "lens=time&period=month", "lens=time&until=yesterday", "lens=people&where=nonsense"} {
			assert.Equal(t, http.StatusBadRequest, get("/api/v1/test/lens-proj/context/lens?"+q, ownerToken).Code, q)
		}
	})

	t.Run("a member of another workspace and an anonymous caller read nothing", func(t *testing.T) {
		assert.Equal(t, http.StatusNotFound, get("/api/v1/attacker/lens-proj/context/lens?lens=people", attackerToken).Code)
		assert.Equal(t, http.StatusUnauthorized, get("/api/v1/test/lens-proj/context/lens?lens=people", "").Code)
	})

	t.Run("the lenses wrote nothing", func(t *testing.T) {
		after, err := ds.ListUnitDecisions(ctx, "lens-proj", "main")
		require.NoError(t, err)
		assert.Equal(t, decisions, after)
	})
}

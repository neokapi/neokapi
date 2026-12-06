package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
)

// The block, person and decision pages on the server read the decision ledger,
// the block's text in every language and the block's previous answers, each
// through a bounded read, and write nothing.
func TestContextNavShelves_ReadTheLedgerTextAndVersions(t *testing.T) {
	s, token := newTestServer(t)
	ctx := t.Context()
	require.NoError(t, s.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "shelf-proj", Name: "Shelves", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr", "nb"}, WorkspaceID: "test-ws",
	}))
	long := strings.Repeat("word ", contextnav.ContentRunes/5+40)
	blk := model.NewBlock("b1", "Departing soon. "+long)
	blk.SetTargetText("fr", "Départ imminent")
	blk.SetTargetText("nb", "Avgang snart")
	storeItemBlock(t, s.ContentStore, "shelf-proj", "en.json", blk)
	other := model.NewBlock("b2", "Arriving soon")
	require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, "shelf-proj", "main", "en.json", []*model.Block{blk, other}))

	ds, ok := s.ContentStore.(platstore.DecisionStore)
	require.True(t, ok)
	_, err := ds.UpsertUnitDecisions(ctx, "shelf-proj", "main", []venue.UnitDecision{
		{ItemName: "en.json", Unit: "b1", Variant: "fr", Status: string(model.TargetStatusEstablished),
			ReviewState: venue.ReviewStateApproved, DecidedBy: "ana", DecidedAt: "2026-11-01T10:00:00Z"},
		{ItemName: "en.json", Unit: "b1", Variant: "nb", Status: string(model.TargetStatusEstablished),
			ReviewState: venue.ReviewStateApproved, DecidedBy: "ana", DecidedAt: "2026-11-03T10:00:00Z"},
		{ItemName: "en.json", Unit: "b2", Variant: "fr", Status: string(model.TargetStatusEstablished),
			ReviewState: venue.ReviewStateRejected, DecidedBy: "bo", DecidedAt: "2026-11-02T10:00:00Z"},
	})
	require.NoError(t, err)

	// The block's earlier answer, approved before its source was edited, and
	// an answer another project recorded under the same structural key.
	tm, err := s.wsStores.getMemory(ctx, "test-ws")
	require.NoError(t, err)
	at := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	for _, e := range []memory.Entry{
		{ID: "prior-b1", ProjectID: "shelf-proj", Unit: "b1", HintSrcLang: "en", Variants: map[model.LocaleID][]model.Run{
			"en": {model.TextR("Leaving soon")}, "fr": {model.TextR("Départ bientôt")},
		}, CreatedAt: at, UpdatedAt: at},
		{ID: "elsewhere-b1", ProjectID: "another-proj", Unit: "b1", HintSrcLang: "en", Variants: map[model.LocaleID][]model.Run{
			"en": {model.TextR("Unrelated")}, "fr": {model.TextR("Sans rapport")},
		}, CreatedAt: at, UpdatedAt: at},
	} {
		require.NoError(t, tm.Add(ctx, e))
	}

	neighbours := func(node string, query ...string) contextnav.NeighboursAnswer {
		t.Helper()
		path := "/api/v1/test/shelf-proj/context/neighbours?" + strings.Join(append([]string{"node=" + url.QueryEscape(node)}, query...), "&")
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var n contextnav.NeighboursAnswer
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &n))
		return n
	}
	shelf := func(n contextnav.NeighboursAnswer, relation string) contextnav.Shelf {
		t.Helper()
		for _, sh := range n.Shelves {
			if sh.Relation == relation {
				return sh
			}
		}
		t.Fatalf("no %s shelf in %+v", relation, n.Shelves)
		return contextnav.Shelf{}
	}

	before := ledgerDigest(t, s, "shelf-proj")
	doc := neighbours("document:en.json")
	key := ""
	for _, it := range shelf(doc, "holds").Items {
		if it.Ref.Label == "b1" {
			key = it.Ref.ID
		}
	}
	require.NotEmpty(t, key, "the file lists block b1")
	page := neighbours("block:" + key)

	t.Run("the block carries its source and each translation, capped", func(t *testing.T) {
		require.NotNil(t, page.Content)
		assert.Equal(t, contextnav.ContentRunes, page.Content.Cap)
		assert.Equal(t, "en", page.Content.Source.Locale)
		assert.True(t, page.Content.Source.Truncated, "a source over the cap is cut and says so")
		assert.Len(t, []rune(page.Content.Source.Text), contextnav.ContentRunes)
		assert.True(t, strings.HasPrefix(page.Content.Source.Text, "Departing soon."))
		targets := map[string]string{}
		for _, tt := range page.Content.Targets {
			targets[tt.Locale] = tt.Text
			assert.False(t, tt.Truncated)
		}
		assert.Equal(t, map[string]string{"fr": "Départ imminent", "nb": "Avgang snart"}, targets)
	})

	t.Run("the block lists its decisions from the ledger", func(t *testing.T) {
		decided := shelf(page, "blessed_by")
		assert.Empty(t, decided.Note, "the server reads its ledger here")
		assert.Equal(t, 2, decided.Total)
		var locales []string
		for _, it := range decided.Items {
			locales = append(locales, it.Locale)
			assert.Equal(t, "en.json", it.Document)
		}
		assert.Equal(t, []string{"fr", "nb"}, locales)
	})

	t.Run("the block lists its previous answers for this project only", func(t *testing.T) {
		prev := shelf(page, "previous_versions")
		require.Equal(t, 1, prev.Total, "%+v", prev)
		assert.Equal(t, contextnav.KindVersion, prev.Kind)
		it := prev.Items[0]
		assert.Equal(t, "Leaving soon", it.Text)
		assert.Equal(t, "Départ bientôt", it.Target)
		assert.Equal(t, "fr", it.Locale)
		require.NotNil(t, it.At)
	})

	t.Run("a person's page lists what they decided, the newest first", func(t *testing.T) {
		ana := neighbours("person:ana", "limit=1")
		decided := shelf(ana, "decided")
		assert.Equal(t, 2, decided.Total)
		require.Len(t, decided.Items, 1, "a page of one")
		assert.Equal(t, "nb", decided.Items[0].Locale, "the newest first")
		assert.Equal(t, 2, ana.Subject.Weight)
	})

	t.Run("a decision's page names who decided it", func(t *testing.T) {
		d := neighbours("decision:" + contextnav.DecisionRefID("en.json", "b2", "fr"))
		by := shelf(d, "decided_by")
		require.Len(t, by.Items, 1)
		assert.Equal(t, "bo", by.Items[0].Ref.ID)
	})

	assert.Equal(t, before, ledgerDigest(t, s, "shelf-proj"), "navigation wrote nothing")
}

// ledgerDigest is what a navigation read must leave as it found it: the
// project's blocks and its decisions.
func ledgerDigest(t *testing.T, s *Server, projectID string) [2]int {
	t.Helper()
	blocks, err := s.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: projectID, Stream: "main"})
	require.NoError(t, err)
	ds, ok := s.ContentStore.(platstore.DecisionStore)
	require.True(t, ok)
	decisions, err := ds.ListUnitDecisions(t.Context(), projectID, "main")
	require.NoError(t, err)
	return [2]int{len(blocks), len(decisions)}
}

// The map reports the blocks over a limit per file from the project-wide
// check's tallies, and a tally recorded before the count was kept says
// nothing about its file.
func TestContextNavMap_OverLimitFromTheCheckTallies(t *testing.T) {
	s, token := newTestServer(t)
	ctx := t.Context()
	require.NoError(t, s.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "limit-proj", Name: "Limits", DefaultSourceLanguage: "en", WorkspaceID: "test-ws",
	}))
	require.NoError(t, s.ContentStore.CreateCollection(ctx, &platstore.Collection{
		ID: "limit-ui", ProjectID: "limit-proj", Name: "ui", Kind: platstore.CollectionUploaded, Stream: "main",
	})) //nolint:exhaustruct // name and stream place it
	for name, text := range map[string]string{"a.json": "A rather long button label", "b.json": "Short"} {
		require.NoError(t, s.ContentStore.StoreItem(ctx, "limit-proj", "main", &platstore.Item{
			ProjectID: "limit-proj", Name: name, Format: "json", ItemType: "file", CollectionID: "limit-ui",
		}))
		require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, "limit-proj", "main", name, []*model.Block{model.NewBlock("k-"+name, text)}))
	}
	tallies, ok := platstore.ItemCheckTallies(s.ContentStore)
	require.True(t, ok)
	itemID := func(name string) string {
		it, err := s.ContentStore.GetItem(ctx, "limit-proj", "main", name)
		require.NoError(t, err)
		return it.ID
	}
	two := 2
	require.NoError(t, tallies.PutItemCheckTally(ctx, platstore.ItemCheckTally{
		ProjectID: "limit-proj", Stream: "main", ItemID: itemID("a.json"), Findings: 2, OverLimit: &two,
	}))
	require.NoError(t, tallies.PutItemCheckTally(ctx, platstore.ItemCheckTally{
		ProjectID: "limit-proj", Stream: "main", ItemID: itemID("b.json"), Findings: 0,
	}))
	got, err := tallies.ListItemCheckTallies(ctx, "limit-proj", "main")
	require.NoError(t, err)
	require.Len(t, got, 2)

	mapOf := func(query string) contextnav.MapSummary {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/test/limit-proj/context/map"+query, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var m contextnav.MapSummary
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &m))
		return m
	}
	m := mapOf("")
	for _, u := range m.Unavailable {
		assert.NotContains(t, u, "over_limit")
	}
	require.Len(t, m.Tiles, 1)
	require.NotNil(t, m.Tiles[0].Health.OverLimit)
	assert.Equal(t, 2, *m.Tiles[0].Health.OverLimit)

	zoom := mapOf("?zoom=true&point=")
	byDoc := map[string]*int{}
	for _, tile := range zoom.Tiles {
		byDoc[tile.Ref.ID] = tile.Health.OverLimit
	}
	require.NotNil(t, byDoc["a.json"])
	assert.Equal(t, 2, *byDoc["a.json"])
	assert.Nil(t, byDoc["b.json"], "a tally recorded before the count was kept says nothing")
}

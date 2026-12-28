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
	fwproject "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The impact route evaluates an added term rule over the server's own
// governance and ledger, grades approvals by the fingerprint each recorded,
// says it cannot evaluate a recipe change, and writes nothing.
func TestContextImpactRoute(t *testing.T) {
	s, ownerToken := newTestServer(t)
	attackerToken := addWorkspaceWithOwner(t, s, "attacker-ws", "attacker", "attacker-user", "attacker@example.com")
	ctx := t.Context()
	require.NoError(t, s.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "imp-proj", Name: "Impact", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: "test-ws",
	}))
	require.NoError(t, s.ContentStore.CreateCollection(ctx, &platstore.Collection{
		ID: "imp-docs", ProjectID: "imp-proj", Name: "Docs", Kind: platstore.CollectionUploaded, Stream: "main",
		Context: map[string]string{fwproject.ProductAxis: "support", fwproject.ChannelAxis: "docs"},
		Owner:   venue.ContextOwnerRecipe,
	})) //nolint:exhaustruct // the impact reads name, context and stream
	require.NoError(t, s.ContentStore.StoreItem(ctx, "imp-proj", "main", &platstore.Item{
		Name: "guide.md", Format: "txt", ItemType: "file", CollectionID: "imp-docs",
	}))
	require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, "imp-proj", "main", "guide.md", []*model.Block{
		model.NewBlock("b1", "The berth is ready."), model.NewBlock("b2", "Departing soon."), model.NewBlock("b3", "Arriving."),
	}))
	ds, ok := s.ContentStore.(platstore.DecisionStore)
	require.True(t, ok)
	_, err := ds.UpsertUnitDecisions(ctx, "imp-proj", "main", []venue.UnitDecision{
		{ItemName: "guide.md", Unit: "b1", Variant: "fr", Status: "established", ReviewState: venue.ReviewStateApproved, GoverningFingerprint: ""},
		{ItemName: "guide.md", Unit: "b2", Variant: "fr", Status: "established", ReviewState: venue.ReviewStateApproved, GoverningFingerprint: "an-older-context"},
	})
	require.NoError(t, err)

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
	before, err := ds.ListUnitDecisions(ctx, "imp-proj", "main")
	require.NoError(t, err)

	t.Run("an added term rule re-governs the collection", func(t *testing.T) {
		rec := get("/api/v1/test/imp-proj/context/impact?kind=term_rule&term=berth&replacement=quai&locale=fr", ownerToken)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var ans contextnav.ImpactAnswer
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &ans))
		require.True(t, ans.Evaluated)
		require.Len(t, ans.Scopes, 1)
		sc := ans.Scopes[0]
		assert.Equal(t, "Docs", sc.Collection)
		assert.Equal(t, "support/docs", sc.Before.Point)
		assert.True(t, sc.Changed)
		assert.Equal(t, 3, sc.Translatable)
		assert.Positive(t, sc.SourceTokens)
		require.Len(t, sc.Locales, 1)
		fr := sc.Locales[0]
		assert.Empty(t, fr.Fingerprint.Before, "nothing governs the project yet")
		assert.NotEmpty(t, fr.Fingerprint.After)
		assert.Equal(t, 1, fr.Unstamped, "an approval with no basis is reported, never staled")
		assert.Equal(t, 1, fr.AlreadyStale)
		assert.Nil(t, fr.Drafts, "the server grades approvals only")
	})

	t.Run("a rule scoped elsewhere changes nothing", func(t *testing.T) {
		rec := get("/api/v1/test/imp-proj/context/impact?kind=term_rule&term=berth&replacement=quai&scope=app", ownerToken)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var ans contextnav.ImpactAnswer
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &ans))
		assert.Zero(t, ans.Totals.Collections)
	})

	t.Run("a recipe change is not evaluable without the governance document and the log", func(t *testing.T) {
		for _, q := range []string{"kind=move&collection=Docs&to=support/web", "kind=voice&profile=support&voice=plain"} {
			rec := get("/api/v1/test/imp-proj/context/impact?"+q, ownerToken)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var ans contextnav.ImpactAnswer
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &ans))
			assert.False(t, ans.Evaluated, q)
			assert.Contains(t, ans.Unsupported, "no governance document and operation log", q)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		assert.Equal(t, http.StatusBadRequest, get("/api/v1/test/imp-proj/context/impact?kind=term_rule&term=berth", ownerToken).Code)
		assert.Equal(t, http.StatusNotFound, get("/api/v1/attacker/imp-proj/context/impact?kind=term_rule&term=a&replacement=b", attackerToken).Code)
		assert.Equal(t, http.StatusUnauthorized, get("/api/v1/test/imp-proj/context/impact?kind=term_rule&term=a&replacement=b", "").Code)
	})

	after, err := ds.ListUnitDecisions(ctx, "imp-proj", "main")
	require.NoError(t, err)
	assert.Equal(t, before, after, "impact wrote nothing to the ledger")
}

// The impact route prices the approvals that a rule makes stale with the
// requests of a run, which contain the instructions.
func TestContextImpactRoute_PricesTheRequests(t *testing.T) {
	s, token := newTestServer(t)
	ctx := t.Context()
	require.NoError(t, s.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "price-proj", Name: "Price", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: "test-ws",
	}))
	require.NoError(t, s.ContentStore.CreateCollection(ctx, &platstore.Collection{
		ID: "price-docs", ProjectID: "price-proj", Name: "Docs", Kind: platstore.CollectionUploaded, Stream: "main",
	}))
	require.NoError(t, s.ContentStore.StoreItem(ctx, "price-proj", "main", &platstore.Item{
		Name: "guide.md", Format: "txt", ItemType: "file", CollectionID: "price-docs",
	}))
	require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, "price-proj", "main", "guide.md", []*model.Block{
		model.NewBlock("b1", "The berth is ready."), model.NewBlock("b2", "Departing soon."),
	}))
	terms, err := s.wsStores.getTerms(ctx, "test")
	require.NoError(t, err)
	require.NoError(t, terms.AddConcept(ctx, termtypes.Concept{ID: "quay", Terms: []termtypes.Term{
		{Text: "quay", Locale: "en", Status: model.TermPreferred}, {Text: "quai", Locale: "fr", Status: model.TermPreferred},
	}}))
	impact := func() contextnav.ImpactScope {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/test/price-proj/context/impact?kind=term_rule&term=berth&replacement=poste&locale=fr", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var ans contextnav.ImpactAnswer
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &ans))
		require.Len(t, ans.Scopes, 1)
		require.Len(t, ans.Scopes[0].Locales, 1)
		return ans.Scopes[0]
	}
	before := impact()
	require.NotEmpty(t, before.Locales[0].Fingerprint.Before, "the term is in force")
	assert.Zero(t, before.Locales[0].TokenEstimate)
	ds, ok := s.ContentStore.(platstore.DecisionStore)
	require.True(t, ok)
	_, err = ds.UpsertUnitDecisions(ctx, "price-proj", "main", []venue.UnitDecision{
		{ItemName: "guide.md", Unit: "b1", Variant: "fr", Status: "established", ReviewState: venue.ReviewStateApproved, GoverningFingerprint: before.Locales[0].Fingerprint.Before},
	})
	require.NoError(t, err)

	after := impact()
	assert.Equal(t, 1, after.Locales[0].WouldStale)
	assert.Greater(t, after.Locales[0].TokenEstimate, 100, "the instructions of the request")
	assert.Less(t, after.SourceTokens, 20, "the source of the texts alone")
}

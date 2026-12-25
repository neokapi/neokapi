//go:build integration

package server

import (
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEditorLookupTermsForBlock_TargetTerms drives the term-matches lookup
// against the Postgres terms store the server opens for a workspace. A matched
// concept answers its usable fr terms as target_terms, the preferred one first;
// a matched concept with none answers nil.
func TestEditorLookupTermsForBlock_TargetTerms(t *testing.T) {
	ctx := t.Context()
	db := pgtest.NewTestDB(t)

	cs := sqlitetest.NewStore(t, "content.db")
	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
		ID:                    "p1",
		Name:                  "Proj",
		DefaultSourceLanguage: "en",
		TargetLanguages:       []model.LocaleID{"fr"},
	}))
	require.NoError(t, cs.StoreItem(ctx, "p1", "main", &platstore.Item{Name: "about-us.html", Format: "html", ItemType: "file"}))
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText("Turn on encryption from the Acme dashboard")
	require.NoError(t, cs.StoreBlocksForItem(ctx, "p1", "main", "about-us.html", []*model.Block{b}))

	storekeytest.Workspace(t, db, "ws-1", "acme")
	tb, err := sqlterms.NewPostgresStoreFromDB(db, storekeytest.Of(t, db, "ws-1"))
	require.NoError(t, err)
	for _, c := range []termtypes.Concept{
		{ID: "c-enc", Domain: "security", Terms: []termtypes.Term{
			{Text: "encryption", Locale: "en", Status: model.TermApproved},
			{Text: "cryptage", Locale: "fr", Status: model.TermForbidden},
			{Text: "codage", Locale: "fr", Status: model.TermDeprecated},
			{Text: "chiffrement", Locale: "fr", Status: model.TermApproved},
			{Text: "chiffrage", Locale: "fr", Status: model.TermPreferred},
		}},
		{ID: "c-dash", Domain: "ui", Terms: []termtypes.Term{
			{Text: "dashboard", Locale: "en", Status: model.TermApproved},
		}},
		{ID: "c-acme", DoNotTranslate: true, Terms: []termtypes.Term{
			{Text: "Acme", Locale: "en", Status: model.TermApproved},
		}},
	} {
		require.NoError(t, tb.AddConcept(ctx, c))
	}

	// Without a lookup of addresses, the stores take the workspace's id for one.
	wsStores := newWorkspaceStores()
	wsStores.pgDB = db

	blocks, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "p1", Stream: "main", ItemName: "about-us.html"})
	require.NoError(t, err)
	require.Len(t, blocks, 1)

	got, err := editorLookupTermsForBlock(ctx, cs, wsStores, "ws-1", "p1", "main", blocks[0].Block.ID, "fr")
	require.NoError(t, err)
	require.Len(t, got, 3)

	bySource := map[string]BlockTermMatchResponse{}
	for _, m := range got {
		bySource[m.SourceTerm] = m
	}
	assert.Equal(t, []string{"chiffrage", "chiffrement"}, bySource["encryption"].TargetTerms,
		"the preferred term first, and no forbidden or deprecated term")
	assert.Nil(t, bySource["dashboard"].TargetTerms)
	assert.Equal(t, "c-dash", bySource["dashboard"].ConceptID)
	assert.False(t, bySource["dashboard"].DoNotTranslate)
	assert.True(t, bySource["Acme"].DoNotTranslate)
}

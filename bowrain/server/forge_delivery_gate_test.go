package server

import (
	"context"
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedDeliveryBlocks stores one item (locales/en/app.json) with the given blocks
// under proj1/main for the forge delivery-gate tests.
func seedDeliveryBlocks(t *testing.T, s *Server, blocks []*model.Block) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, s.ContentStore.StoreItem(ctx, "proj1", "main", &platstore.Item{
		ID: "item1", ProjectID: "proj1", Name: "locales/en/app.json", Format: "json",
	}))
	require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, "proj1", "main", "locales/en/app.json", blocks))
}

// TestMaterializeDelivery_GovernedShipsApprovedOnly (RV-A): a governed project
// delivers only established targets; a non-governed one (workflow off)
// keeps the kapi-drafts-ship semantics and delivers any committed target.
func TestMaterializeDelivery_GovernedShipsApprovedOnly(t *testing.T) {
	s, _ := newForgeTestServer(t, "conn1", "proj1", "s3cret")
	ctx := context.Background()

	// Block A: fr established, de translated (unreviewed draft).
	bA := model.NewBlock("a", "Hello")
	bA.SetTargetText("fr", "Bonjour")
	bA.SetEditionStatus(model.Variant("fr"), model.Status(model.TargetStatusEstablished))
	bA.SetTargetText("de", "Hallo")
	// Block B: fr translated (unreviewed draft).
	bB := model.NewBlock("b", "Bye")
	bB.SetTargetText("fr", "Au revoir")
	seedDeliveryBlocks(t, s, []*model.Block{bA, bB})

	proj, err := s.ContentStore.GetProject(ctx, "proj1")
	require.NoError(t, err)

	// Governed (workflow_enabled unset → governed): only the approved fr block
	// ships; de has no approved block, so it is skipped as empty.
	items, err := s.materializeDelivery(ctx, proj, "main")
	require.NoError(t, err)
	require.Len(t, items, 1, "governed: only fr, and only its one approved block")
	assert.Equal(t, model.LocaleID("fr"), items[0].Locale)
	assert.Equal(t, []string{"Bonjour"}, shippedTexts(items[0]))
	assert.Len(t, items[0].Texts, 2, "the text with nothing to ship goes along without a translation")

	// Non-governed: any committed target ships. materializeDelivery reads
	// governance off the passed project, so mutating it in memory is enough.
	proj.Properties = map[string]string{"workflow_enabled": "false"}
	items, err = s.materializeDelivery(ctx, proj, "main")
	require.NoError(t, err)
	byLocale := map[model.LocaleID][]string{}
	for _, it := range items {
		byLocale[it.Locale] = shippedTexts(it)
	}
	assert.Len(t, byLocale["fr"], 2, "non-governed fr: draft + approved both ship")
	assert.Equal(t, []string{"Hallo"}, byLocale["de"], "non-governed de: the draft ships")
}

// TestMaterializeDelivery_GovernedFullyDraftDeliversNothing (RV-A): a governed
// project whose targets are all unreviewed delivers nothing.
func TestMaterializeDelivery_GovernedFullyDraftDeliversNothing(t *testing.T) {
	s, _ := newForgeTestServer(t, "conn1", "proj1", "s3cret")
	ctx := context.Background()

	b := model.NewBlock("a", "Hello")
	b.SetTargetText("fr", "Bonjour") // translated, unreviewed
	b.SetTargetText("de", "Hallo")   // translated, unreviewed
	seedDeliveryBlocks(t, s, []*model.Block{b})

	proj, err := s.ContentStore.GetProject(ctx, "proj1")
	require.NoError(t, err)
	items, err := s.materializeDelivery(ctx, proj, "main")
	require.NoError(t, err)
	assert.Empty(t, items, "governed project with zero approved targets delivers nothing")
}

// TestMaterializeDelivery_EachLocaleShipsItsOwnTranslation: every delivered
// locale carries its own translation, whatever locale is processed last.
func TestMaterializeDelivery_EachLocaleShipsItsOwnTranslation(t *testing.T) {
	s, _ := newForgeTestServer(t, "conn1", "proj1", "s3cret")
	ctx := context.Background()

	b := model.NewBlock("a", "Hello")
	b.SetTargetText("fr", "Bonjour")
	b.SetTargetText("de", "Hallo")
	b.SetTargetText("nb", "Hei")
	seedDeliveryBlocks(t, s, []*model.Block{b})

	proj, err := s.ContentStore.GetProject(ctx, "proj1")
	require.NoError(t, err)
	proj.TargetLanguages = []model.LocaleID{"fr", "de", "nb"}
	proj.Properties = map[string]string{"workflow_enabled": "false"}

	want := map[model.LocaleID]string{"fr": "Bonjour", "de": "Hallo", "nb": "Hei"}
	for range 2 {
		items, err := s.materializeDelivery(ctx, proj, "main")
		require.NoError(t, err)
		require.Len(t, items, len(want))
		for _, it := range items {
			assert.Equal(t, []string{want[it.Locale]}, shippedTexts(it), "locale %s delivers its own translation", it.Locale)
		}
	}

	stored, err := s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{
		ProjectID: "proj1", Stream: "main", ItemName: "locales/en/app.json",
	})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Equal(t, "Hello", stored[0].Block.SourceText(), "delivery leaves the stored source alone")
}

// A delivery takes the translations made for the text as it stands, and those
// that say nothing of what they were made for, which it marks. A translation of
// other words is left out.
func TestMaterializeDelivery_LeavesOutTheTranslationOfAnotherText(t *testing.T) {
	s, _ := newForgeTestServer(t, "conn1", "proj1", "s3cret")
	fr := model.Variant("fr")
	block := func(id, text string, madeFrom func(b *model.Block) string) *model.Block {
		b := model.NewBlock(id, text)
		b.SourceLocale = "en"
		b.SetTargetText("fr", "fr "+text)
		if madeFrom != nil {
			require.True(t, b.SetDerivation(fr, &model.Derivation{From: model.Variant("en"), Rev: madeFrom(b)}))
		}
		return b
	}
	now := func(b *model.Block) string { return b.SourceRevisions("en")[0] }
	earlier := func(*model.Block) string { return now(model.NewBlock("x", "Another text")) }
	seedDeliveryBlocks(t, s, []*model.Block{
		block("a", "present", now), block("b", "changed since", earlier), block("c", "not recorded", nil),
	})
	assert.Equal(t, map[string]bool{"fr present": true, "fr not recorded": false}, shippedInFrench(t, s, "false"))
}

// An approval is given for a text. It ends when the text changes, and one given
// for the changed text counts, though nobody wrote the translation again.
func TestMaterializeDelivery_AnApprovalCountsForItsText(t *testing.T) {
	s, _ := newForgeTestServer(t, "conn1", "proj1", "s3cret")
	store := func(text string, made bool) {
		b := model.NewBlock("a", text)
		b.SourceLocale = "en"
		if made {
			b.SetTargetText("fr", "Bonjour")
			b.SetDerivation(model.Variant("fr"), &model.Derivation{From: model.Variant("en"), Rev: enSourceRevision(text)})
		}
		seedDeliveryBlocks(t, s, []*model.Block{b})
	}
	ledger, ok := platstore.Capability[platstore.DecisionStore](s.ContentStore)
	require.True(t, ok)
	approve := func(text, at string) {
		_, err := ledger.UpsertUnitDecisions(t.Context(), "proj1", "main", []venue.UnitDecision{{
			ItemName: "locales/en/app.json", Unit: "a", Variant: "fr", Revision: textRevision("fr", "Bonjour"),
			Basis: enSourceRevision(text), Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
			DecidedBy: "reviewer-1", Updated: at,
		}})
		require.NoError(t, err)
	}

	store("Hello", true)
	assert.Empty(t, shippedInFrench(t, s, "true"), "nobody approved it")
	approve("Hello", "2026-01-01T00:00:00Z")
	assert.Equal(t, map[string]bool{"Bonjour": true}, shippedInFrench(t, s, "true"))
	store("Hello there", false)
	assert.Empty(t, shippedInFrench(t, s, "true"), "it was approved for another text")
	assert.Empty(t, shippedInFrench(t, s, "false"), "it was made for another text")
	approve("Hello there", "2026-01-02T00:00:00Z")
	assert.Equal(t, map[string]bool{"Bonjour": true}, shippedInFrench(t, s, "true"))
}

// shippedInFrench are the French translations a delivery takes, by whether it
// knows each as one of the present text. review is the project's setting.
func shippedInFrench(t *testing.T, s *Server, review string) map[string]bool {
	t.Helper()
	proj, err := s.ContentStore.GetProject(t.Context(), "proj1")
	require.NoError(t, err)
	proj.TargetLanguages, proj.Properties = []model.LocaleID{"fr"}, map[string]string{"workflow_enabled": review}
	docs, err := s.materializeDelivery(t.Context(), proj, "main")
	require.NoError(t, err)
	shipped := map[string]bool{}
	for _, doc := range docs {
		for _, text := range doc.Texts {
			if len(text.Translation) > 0 {
				shipped[model.RunsText(text.Translation)] = text.Current
			}
		}
	}
	return shipped
}

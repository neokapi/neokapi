package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// The governor holds one entry per block and variant: a language's own edition
// and each of its tone and channel variants, named by the revision a decision
// on that variant names.
func TestPushGovernor_IndexesEachVariantOfALanguage(t *testing.T) {
	text := func(s string) []model.Run { return []model.Run{model.TextR(s)} }
	fr, formal := model.Variant("fr"), model.EditionKey{Locale: "fr", Tone: "formal"}
	withVariants := func(own, formalText string) *model.Block {
		b := model.NewBlock("row-1", "Save")
		b.SourceLocale = "en"
		b.SetEdition(fr, model.Edition{Runs: text(own), Status: model.Status(model.TargetStatusEstablished)})
		b.SetEdition(formal, model.Edition{Runs: text(formalText), Status: model.Status(model.TargetStatusTranslated)})
		return b
	}
	g, err := newPushGovernor(t.Context(), nil, "p1", "main", "ws1", "en", "actor", nil, nil, nil, nil)
	require.NoError(t, err)
	g.indexRows("ui.json", []*venue.StoredBlock{{Block: withVariants("Enregistrer", "Veuillez enregistrer")}})
	g.indexPushedTargets([]stagedGroup{{ItemName: "ui.json", Blocks: []*model.Block{withVariants("Enregistrer", "Enregistrez")}}})

	own := targetRef{blockID: "row-1", variant: "fr"}
	tone := targetRef{blockID: "row-1", variant: variantText(formal)}
	assert.Equal(t, heldTranslation{status: model.TargetStatusEstablished, revision: model.RunsRevision(fr, text("Enregistrer"))}, g.held[own])
	assert.Equal(t, heldTranslation{status: model.TargetStatusTranslated, revision: model.RunsRevision(formal, text("Veuillez enregistrer"))}, g.held[tone])
	assert.False(t, g.bringsNewRevision(own))
	assert.True(t, g.bringsNewRevision(tone))
	current, ok := g.currentTargetRevision(tone)
	assert.True(t, ok)
	assert.Equal(t, model.RunsRevision(formal, text("Enregistrez")), current)
}

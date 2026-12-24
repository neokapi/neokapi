package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A translation is scored against the workspace's word rules in its language. A
// block with no text in the language has no score, and no voice scores nothing.
func TestVoiceScorer(t *testing.T) {
	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "teamwork", Terms: []termtypes.Term{
		{Text: "travail d'équipe", Locale: "fr", Status: model.TermPreferred},
		{Text: "synergy", Locale: "fr", Status: model.TermForbidden},
	}}))
	words, err := voicescope.WordRules(t.Context(), tb, "fr")
	require.NoError(t, err)
	profile := &coreprofile.VoiceProfile{ID: "acme-voice", Name: "Voice"}
	scorer := NewVoiceScorer(profile, words)

	clean := model.NewBlock("b-clean", "Hello")
	clean.SetTargetText("fr", "Bonjour")
	score, ok := scorer.Score(clean, "fr")
	require.True(t, ok)
	assert.Equal(t, 100, score.Overall)

	offBrand := model.NewBlock("b-off", "Teamwork wins")
	offBrand.SetTargetText("fr", "La synergy des équipes gagne")
	score, ok = scorer.Score(offBrand, "fr")
	require.True(t, ok)
	assert.Less(t, score.Overall, coreprofile.DefaultMinScore, "a forbidden word takes it below the default bar")
	assert.NotEmpty(t, score.Findings)

	_, ok = scorer.Score(offBrand, "de")
	assert.False(t, ok, "no text in the language")
	_, ok = NewVoiceScorer(nil, words).Score(clean, "fr")
	assert.False(t, ok, "no voice")
}

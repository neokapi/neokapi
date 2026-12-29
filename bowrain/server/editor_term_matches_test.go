package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A term beside a line break is found, and its offsets index the text of the
// block, where the break has no width.
func TestTermMatchesIn_ATermBesideALineBreak(t *testing.T) {
	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c-enc", Terms: []termtypes.Term{
		{Text: "encryption", Locale: "en", Status: model.TermApproved},
		{Text: "chiffrement", Locale: "fr", Status: model.TermApproved},
	}}))
	source := []model.Run{
		model.TextR("Turn on"),
		model.PhR(model.PlaceholderRun{ID: "1", Type: "struct:break", Data: "<br>"}),
		model.TextR("encryption now"),
	}
	got, err := termMatchesIn(t.Context(), tb, &platstore.Project{DefaultSourceLanguage: "en"}, source, "fr")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "encryption", model.RunsText(source)[got[0].Start:got[0].End])
	assert.Equal(t, []string{"chiffrement"}, got[0].TargetTerms)
}

// The editor shows the wordings that the check accepts in the target language:
// the word of the region, else the one of its language.
func TestTermMatchesIn_Region(t *testing.T) {
	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c-basket", Terms: []termtypes.Term{
		{Text: "basket", Locale: "en", Status: model.TermPreferred},
		{Text: "corbeille", Locale: "fr", Status: model.TermAdmitted},
		{Text: "panier", Locale: "fr", Status: model.TermPreferred},
		{Text: "chariot", Locale: "fr-CA", Status: model.TermPreferred},
	}}))
	for _, tt := range []struct {
		source, target model.LocaleID
		want           []string
	}{
		{"en", "fr-CA", []string{"chariot"}},
		{"en", "fr-BE", []string{"panier", "corbeille"}},
		{"en-GB", "fr-BE", []string{"panier", "corbeille"}},
		{"en", "de", nil},
	} {
		got, err := termMatchesIn(t.Context(), tb, &platstore.Project{DefaultSourceLanguage: tt.source},
			[]model.Run{model.TextR("Your basket is empty")}, tt.target)
		require.NoError(t, err)
		require.Len(t, got, 1, "%s into %s", tt.source, tt.target)
		assert.Equal(t, tt.want, got[0].TargetTerms, "%s into %s", tt.source, tt.target)
	}
}

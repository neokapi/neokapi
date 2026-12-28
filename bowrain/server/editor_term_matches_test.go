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

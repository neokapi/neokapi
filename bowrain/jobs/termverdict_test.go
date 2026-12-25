package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	fwterms "github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The next draft of a text reads why the last one was refused. So the reason
// says which word to write, where the terms name one.
func TestBlockTermVerdict_SaysWhatToWrite(t *testing.T) {
	tests := []struct {
		name  string
		terms []termtypes.Term
		want  string
	}{
		{"the terms name a word", []termtypes.Term{
			{Text: "brikke", Locale: "nb", Status: model.TermPreferred},
			{Text: "dings", Locale: "nb", Status: model.TermForbidden},
		}, `"dings" is not to be used in nb; use "brikke"`},
		{"a note names it", []termtypes.Term{
			{Text: "dings", Locale: "nb", Status: model.TermForbidden, Note: fwterms.ReplacementNote("brikke")},
		}, `"dings" is not to be used in nb; use "brikke"`},
		{"nothing names one", []termtypes.Term{
			{Text: "dings", Locale: "nb", Status: model.TermForbidden},
		}, `"dings" is not to be used in nb`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tb := fwterms.NewInMemoryStore()
			require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c-chip", Terms: tc.terms}))
			b := model.NewBlock("b1", "The key is a chip.")
			b.SetTargetText("nb", "Nøkkelen er en dings.")
			got, tally := BlockTermVerdict(t.Context(), b, "en", "nb", tb, nil, nil)
			assert.Equal(t, store.TermComplianceViolation, got)
			assert.Equal(t, tc.want, tally.Message)
		})
	}
}

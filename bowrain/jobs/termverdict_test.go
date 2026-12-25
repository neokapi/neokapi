package jobs

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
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
			got, tally, err := BlockTermVerdict(t.Context(), b, "en", "nb", tb, nil, nil)
			require.NoError(t, err)
			assert.Equal(t, store.TermComplianceViolation, got)
			assert.Equal(t, tc.want, tally.Message)
		})
	}
}

// brokenTerms is a terms store whose reads fail.
type brokenTerms struct{ *fwterms.InMemoryStore }

var errTermsDown = errors.New("the terms are down")

func (brokenTerms) Concepts(context.Context) ([]termtypes.Concept, error) { return nil, errTermsDown }

func (brokenTerms) LookupAll(context.Context, string, fwterms.LookupOptions) ([]fwterms.TermMatch, error) {
	return nil, errTermsDown
}

// Terms that cannot be read vouch for nothing. A translation they govern does
// not pass, with a voice bound and without one, and is not drafted again for
// it.
func TestCheckAtPoint_TermsThatCannotBeReadPassNothing(t *testing.T) {
	b := model.NewBlock("b1", "The key is a chip.")
	b.Translatable = true
	b.SetEdition(model.Variant("nb"), model.Edition{
		Runs: []model.Run{model.TextR("Nøkkelen er en brikke.")}, Origin: model.Origin{Kind: model.OriginAI},
	})
	for name, voice := range map[string]*coreprofile.VoiceProfile{"with a voice": {ID: "v", Name: "V"}, "without a voice": nil} {
		t.Run(name, func(t *testing.T) {
			checks := PointChecks{TargetLocale: "nb", SourceLocale: "en", Terms: brokenTerms{fwterms.NewInMemoryStore()}, Voice: voice}
			v := CheckAtPoint(t.Context(), b, checks)
			assert.Equal(t, "the project's term rules, which could not run", v.Failing)
			assert.Contains(t, v.Message, errTermsDown.Error())
			assert.Equal(t, store.TermComplianceUnchecked, v.Terms)
			_, owed, blocked := CheckRedraftOwed(t.Context(), b, checks)
			assert.False(t, owed, "a new draft would answer nothing")
			assert.False(t, blocked)
		})
	}
}

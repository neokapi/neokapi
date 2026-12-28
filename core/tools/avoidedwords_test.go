package tools_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

func cartStore(t *testing.T, concepts ...termtypes.Concept) terms.Terminology {
	t.Helper()
	store := terms.NewInMemoryStore()
	for _, c := range concepts {
		c.Source = termtypes.TermSourceTerminology
		require.NoError(t, store.AddConcept(t.Context(), c))
	}
	return store
}

func cartConcept(advisory bool, list ...termtypes.Term) termtypes.Concept {
	return termtypes.Concept{ID: "cart", Advisory: advisory, Terms: append([]termtypes.Term{
		{Text: "cart", Locale: "en", Status: model.TermPreferred},
		{Text: "basket", Locale: "en", Status: model.TermForbidden},
		{Text: "panier", Locale: "fr", Status: model.TermPreferred},
	}, list...)}
}

func TestAvoidedWords(t *testing.T) {
	t.Parallel()
	forbidden := termtypes.Term{Text: "panier d'achat", Locale: "fr", Status: model.TermForbidden}
	type want struct {
		text, message, suggestion string
		fails                     bool
	}
	for _, tt := range []struct {
		name    string
		concept termtypes.Concept
		locale  model.LocaleID
		text    string
		want    []want
	}{
		{
			"a forbidden term that contains the preferred one", cartConcept(false, forbidden), "fr", "Votre panier d'achat est vide",
			[]want{{"panier d'achat", `Forbidden term "panier d'achat" found (fr)`, `Use "panier" instead`, true}},
		},
		{"the preferred term", cartConcept(false, forbidden), "fr", "Votre panier est vide", nil},
		{
			"an advisory concept reports", cartConcept(true, forbidden), "fr", "Votre panier d'achat est vide",
			[]want{{"panier d'achat", `Forbidden term "panier d'achat" found (fr)`, `Use "panier" instead`, false}},
		},
		{
			"a retired term reports", cartConcept(false, termtypes.Term{Text: "caddie", Locale: "fr", Status: model.TermDeprecated}), "fr", "Votre Caddie est vide",
			[]want{{"Caddie", `Retired term "caddie" found (fr)`, `Use "panier" instead`, false}},
		},
		{
			"a competitor's name fails", cartConcept(false, termtypes.Term{Text: "FlashCart", Locale: "fr", CompetitorTerm: true}), "fr", "Comme FlashCart",
			[]want{{"FlashCart", `Competitor term "FlashCart" found (fr)`, `Use "panier" instead`, true}},
		},
		{
			"a rule of the language applies in its regions", cartConcept(false, forbidden), "fr-CA", "Votre panier d'achat est vide",
			[]want{{"panier d'achat", `Forbidden term "panier d'achat" found (fr-CA)`, `Use "panier" instead`, true}},
		},
		{"a rule of one region leaves another alone", cartConcept(false, termtypes.Term{Text: "panier d'achat", Locale: "fr-CA", Status: model.TermForbidden}), "fr-FR", "Votre panier d'achat est vide", nil},
		{"a word to avoid in the source language", cartConcept(false, forbidden), "fr", "Le mot basket est anglais", nil},
		{
			"a preferred term that contains the forbidden one",
			termtypes.Concept{ID: "cart", Terms: []termtypes.Term{
				{Text: "panier d'achat", Locale: "fr", Status: model.TermPreferred}, {Text: "panier", Locale: "fr", Status: model.TermForbidden},
			}},
			"fr", "Votre panier d'achat est vide", nil,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			words, err := tools.NewAvoidedWords(t.Context(), cartStore(t, tt.concept), "en", tt.locale)
			require.NoError(t, err)
			runs := []model.Run{model.TextR(tt.text)}
			got, err := words.Findings(t.Context(), nil, runs)
			require.NoError(t, err)
			require.Len(t, got, len(tt.want), "%+v", got)
			for i, f := range got {
				found := want{f.OriginalText, f.Message, f.Suggestion, f.Fails}
				assert.Equal(t, tt.want[i], found)
				assert.Equal(t, tt.want[i].text, f.Position.TextIn(runs), "the position is over the translation")
				assert.Equal(t, string(tt.locale), f.Metadata["language"])
				assert.Equal(t, "cart", f.Metadata["concept_id"])
			}
		})
	}
}

// A plural is read form by form, and the text around it once.
func TestAvoidedWords_ReadsEachFormOnce(t *testing.T) {
	t.Parallel()
	words, err := tools.NewAvoidedWords(t.Context(), cartStore(t, cartConcept(false, termtypes.Term{Text: "panier d'achat", Locale: "fr", Status: model.TermForbidden})), "en", "fr")
	require.NoError(t, err)
	runs := []model.Run{
		model.TextR("Votre panier d'achat : "),
		plural(map[model.PluralForm]string{model.PluralOne: "# article dans le panier d'achat", model.PluralOther: "# articles dans le panier"}),
	}

	got, err := words.Findings(t.Context(), nil, runs)
	require.NoError(t, err)
	require.Len(t, got, 2, "%+v", got)
	assert.Equal(t, `Forbidden term "panier d'achat" found (fr)`, got[0].Message)
	assert.Empty(t, got[0].Position.Path)
	assert.Equal(t, `Forbidden term "panier d'achat" found (fr) (in the one form)`, got[1].Message)
	assert.Equal(t, "panier d'achat", got[1].Position.TextIn(runs))
	assert.NotEmpty(t, got[1].Position.Path)
}

// With no word to avoid in the language there is no check, and a nil check
// reports nothing.
func TestNewAvoidedWords_NoneInTheLanguage(t *testing.T) {
	t.Parallel()
	for name, store := range map[string]terms.Terminology{"no store": nil, "none in French": cartStore(t, cartConcept(false))} {
		words, err := tools.NewAvoidedWords(t.Context(), store, "en", "fr")
		require.NoError(t, err, name)
		assert.Nil(t, words, name)
		assert.Empty(t, words.Canaries(), name)
		found, err := words.Findings(t.Context(), nil, []model.Run{model.TextR("basket")})
		require.NoError(t, err, name)
		assert.Empty(t, found, name)
	}
}

// Findings reports its own canaries.
func TestAvoidedWords_Canaries(t *testing.T) {
	t.Parallel()
	words, err := tools.NewAvoidedWords(t.Context(), cartStore(t, cartConcept(false, termtypes.Term{Text: "panier d'achat", Locale: "fr", Status: model.TermForbidden})), "en", "fr")
	require.NoError(t, err)
	require.NotEmpty(t, words.Canaries())
	for _, c := range words.Canaries() {
		found, err := words.Findings(t.Context(), nil, c.Block.SourceRuns())
		require.NoError(t, err)
		assert.NotEmpty(t, found, c.Name)
	}
}

func TestTermCheckOverlaysBeside(t *testing.T) {
	t.Parallel()
	words, err := tools.NewAvoidedWords(t.Context(), cartStore(t, cartConcept(false, termtypes.Term{Text: "panier d'achat", Locale: "fr", Status: model.TermForbidden})), "en", "fr")
	require.NoError(t, err)
	cfg := &tools.TermCheckConfig{
		TermRules:    []coreprofile.TermRule{{Term: "cart", Replacement: "panier", ConceptID: "cart"}},
		SourceLocale: "en", TargetLocale: "fr",
	}
	source := []model.Run{model.TextR("Your cart is empty")}
	for _, tt := range []struct {
		name, target string
		// rendered are the texts of the spans over the translation.
		rendered           []string
		satisfied, avoided string
	}{
		{"only inside a word to avoid", "Votre panier d'achat est vide", nil, "false", "true"},
		{"beside a word to avoid", "Votre panier (panier d'achat) est vide", []string{"panier"}, "true", ""},
		{"with none", "Votre panier est vide", []string{"panier"}, "true", ""},
		{"missing", "Votre chariot est vide", nil, "false", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			target := []model.Run{model.TextR(tt.target)}
			avoided, err := words.Findings(t.Context(), nil, target)
			require.NoError(t, err)
			ovs := tools.TermCheckOverlaysBeside(cfg, source, target, avoided)
			require.NotEmpty(t, ovs)
			require.Len(t, ovs[0].Spans, 1)
			assert.Equal(t, tt.satisfied, ovs[0].Spans[0].Props["satisfied"])
			assert.Equal(t, tt.avoided, ovs[0].Spans[0].Props["avoided"])
			var rendered []string
			for _, o := range ovs[1:] {
				for _, s := range o.Spans {
					rendered = append(rendered, s.Range.TextIn(target))
				}
			}
			assert.Equal(t, tt.rendered, rendered)
		})
	}
}

// Where the original and the translation share their terms, a word to avoid
// that the original uses is a finding on the original, and one that only the
// translation uses is a finding on the translation.
func TestAvoidedWords_SharedWithTheOriginal(t *testing.T) {
	t.Parallel()
	words, err := tools.NewAvoidedWords(t.Context(), cartStore(t, cartConcept(false)), "en", "en-GB")
	require.NoError(t, err)
	target := []model.Run{model.TextR("Your basket is empty")}
	for source, want := range map[string]int{"Your basket is empty": 0, "Your cart is empty": 1} {
		got, err := words.Findings(t.Context(), []model.Run{model.TextR(source)}, target)
		require.NoError(t, err)
		assert.Len(t, got, want, source)
	}
}

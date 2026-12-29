package jobs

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

// drafted is a block with a French translation a model wrote.
func drafted(source, target string, status model.TargetStatus) *model.Block {
	b := model.NewBlock("b1", source)
	b.Translatable = true
	b.SetEdition(model.Variant("fr"), model.Edition{
		Runs:   []model.Run{model.TextR(target)},
		Status: model.Status(status),
		Origin: model.Origin{Kind: model.OriginAI},
	})
	return b
}

// A translation that is its source's text fails, unless the project settles
// that: a person approved the pair, or the project's terms keep the text.
func TestFailsChecks_ATranslationThatIsItsSourcesText(t *testing.T) {
	kept := terms.NewInMemoryStore()
	require.NoError(t, kept.AddConcept(t.Context(), termtypes.Concept{
		ID: "c-fernwell", DoNotTranslate: true,
		Terms: []termtypes.Term{{Text: "Fernwell", Locale: "en", Status: model.TermPreferred}},
	}))
	for name, tc := range map[string]struct {
		source string
		status model.TargetStatus
		checks PointChecks
		fails  bool
	}{
		"a sentence":                         {source: "Open the invoice", fails: true},
		"one word":                           {source: "Status", fails: true},
		"approved":                           {source: "Status", status: model.TargetStatusEstablished},
		"a do-not-translate term":            {source: "Fernwell", checks: PointChecks{DNT: []string{"Fernwell"}}},
		"a term the workspace keeps":         {source: "Fernwell", checks: PointChecks{SourceLocale: "en", Terms: kept}},
		"a term the recipe keeps":            {source: "Fernwell", checks: PointChecks{TermRules: []coreprofile.TermRule{{Term: "Fernwell", Replacement: "Fernwell"}}}},
		"a text the caller resolved as kept": {source: "Fernwell", checks: PointChecks{Kept: []string{"Fernwell"}}},
		"a sentence with a kept term":        {source: "Open Fernwell", checks: PointChecks{DNT: []string{"Fernwell"}}, fails: true},
		"a placeholder alone":                {source: "{name}"},
		"a placeholder with a word":          {source: "{count} files", fails: true},
		"a number":                           {source: "409"},
		"a version":                          {source: "1.5.0"},
		"a number with a word":               {source: "3 files", fails: true},
		"an e-mail address":                  {source: "user@example.com"},
		"a web address":                      {source: "https://example.com/a"},
		"a web address with a word":          {source: "See https://example.com/a", fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			tc.checks.TargetLocale = "fr"
			status := tc.status
			if status == "" {
				status = model.TargetStatusDraft
			}
			b := drafted(tc.source, tc.source, status)
			assert.Equal(t, tc.fails, FailsChecks(t.Context(), b, tc.checks))
			found, err := StandardFindings(t.Context(), b, tc.checks)
			require.NoError(t, err)
			var got []string
			for _, f := range found {
				got = append(got, f.Category)
			}
			if tc.fails {
				assert.Equal(t, []string{tools.TargetSameAsSourceCategory}, got)
			} else {
				assert.Empty(t, got)
			}
		})
	}
}

// A model that returned the source's text is not asked again: the translation
// waits for a person. Another failure of the same draft is drafted once more.
func TestCheckRedraftOwed_TheSourcesTextWaitsForAPerson(t *testing.T) {
	checks := PointChecks{TargetLocale: "fr"}
	same := drafted("Berlin", "Berlin", model.TargetStatusDraft)
	require.True(t, FailsChecks(t.Context(), same, checks))
	_, owed, _ := CheckRedraftOwed(t.Context(), same, checks, nil)
	assert.False(t, owed)
	assert.False(t, Redraftable(t.Context(), same, checks))

	lost := drafted("Due on {date}", "À payer", model.TargetStatusDraft)
	v, owed, _ := CheckRedraftOwed(t.Context(), lost, checks, nil)
	assert.True(t, owed)
	assert.Contains(t, v.Message, "{date}")
}

// A draft into a region that fails only for words of the language beneath is
// drafted again when that is asked for, and an approved translation is not. A
// word of the region itself, or another failed check, needs no request.
func TestCheckRedraftOwed_WordsOfTheLanguageWaitForARequest(t *testing.T) {
	term := func(locale model.LocaleID, text string, status model.TermStatus) termtypes.Term {
		return termtypes.Term{Locale: locale, Text: text, Status: status}
	}
	concept := func(id string, list ...termtypes.Term) termtypes.Concept {
		return termtypes.Concept{ID: id, Terms: list}
	}
	basket := concept("basket", term("en", "basket", model.TermPreferred), term("fr", "panier", model.TermPreferred))
	inQuebec := concept("basket", term("en", "basket", model.TermPreferred), term("fr", "panier", model.TermPreferred), term("fr-CA", "chariot", model.TermPreferred))
	checkout := concept("checkout", term("en", "checkout", model.TermPreferred), term("fr-CA", "caisse", model.TermPreferred))
	avoided := func(locale model.LocaleID) termtypes.Concept {
		return concept("crate", term("en", "basket", model.TermPreferred), term(locale, "籃子", model.TermForbidden))
	}
	for name, tc := range map[string]struct {
		concepts       []termtypes.Concept
		locale         model.LocaleID
		source, target string
		status         model.TargetStatus
		// owed and asked are whether the draft is owed a redraft without a
		// request and with one, and about is what the request is about.
		owed, asked bool
		about       []string
	}{
		"a word of the language":                     {[]termtypes.Concept{basket}, "fr-CA", "Your basket", "Votre sac", model.TargetStatusDraft, false, true, []string{"basket"}},
		"the same in an approved translation":        {[]termtypes.Concept{basket}, "fr-CA", "Your basket", "Votre sac", model.TargetStatusEstablished, false, false, nil},
		"a word of the region":                       {[]termtypes.Concept{inQuebec}, "fr-CA", "Your basket", "Votre sac", model.TargetStatusDraft, true, true, nil},
		"a word of the language in the language":     {[]termtypes.Concept{basket}, "fr", "Your basket", "Votre sac", model.TargetStatusDraft, true, true, nil},
		"one of the language and one of the region":  {[]termtypes.Concept{basket, checkout}, "fr-CA", "Basket and checkout", "Sac et sortie", model.TargetStatusDraft, true, true, nil},
		"one of the language beside a lost variable": {[]termtypes.Concept{basket}, "fr-CA", "Your basket, {name}", "Votre sac", model.TargetStatusDraft, true, true, nil},
		"a word to avoid in the script":              {[]termtypes.Concept{avoided("zh-Hant")}, "zh-Hant-TW", "Your basket", "您的籃子", model.TargetStatusDraft, false, true, []string{"crate"}},
		"a word to avoid in the language":            {[]termtypes.Concept{avoided("zh")}, "zh-Hant-TW", "Your basket", "您的籃子", model.TargetStatusDraft, true, true, nil},
		"nothing is missing":                         {[]termtypes.Concept{basket}, "fr-CA", "Your basket", "Votre panier", model.TargetStatusDraft, false, false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			tb := terms.NewInMemoryStore()
			for _, c := range tc.concepts {
				require.NoError(t, tb.AddConcept(t.Context(), c))
			}
			b := model.NewBlock("b1", tc.source)
			b.Translatable = true
			b.SetEdition(model.Variant(tc.locale), model.Edition{
				Runs: []model.Run{model.TextR(tc.target)}, Status: model.Status(tc.status), Origin: model.Origin{Kind: model.OriginAI},
			})
			checks := PointChecks{SourceLocale: "en", TargetLocale: tc.locale, Terms: tb}
			assert.Equal(t, name != "nothing is missing", FailsChecks(t.Context(), b, checks))

			_, owed, _ := CheckRedraftOwed(t.Context(), b, checks, nil)
			assert.Equal(t, tc.owed, owed, "without a request")
			var about []string
			_, owed, _ = CheckRedraftOwed(t.Context(), b, checks, func(concepts []string) bool {
				about = concepts
				return true
			})
			assert.Equal(t, tc.asked, owed, "with a request")
			assert.Equal(t, tc.about, about)
		})
	}
}

// A translation that lost an inline code of its source fails, and one that
// holds the codes in the plural forms its language writes passes.
func TestFailsChecks_InlineCodes(t *testing.T) {
	bold := func(text string) []model.Run {
		return []model.Run{
			model.PcOpenR(model.PcOpenRun{ID: "1", Type: "bold"}), model.TextR(text), model.PcCloseR(model.PcCloseRun{ID: "1", Type: "bold"}),
		}
	}
	files := func(noun string, forms ...model.PluralForm) []model.Run {
		p := &model.PluralRun{Pivot: "count", Forms: map[model.PluralForm][]model.Run{}}
		for _, form := range forms {
			p.Forms[form] = []model.Run{model.PhR(model.PlaceholderRun{ID: "1", Type: "variable", Equiv: "{count}"}), model.TextR(" " + noun)}
		}
		return []model.Run{{Plural: p}}
	}
	// one names its number in words, and every other form writes it.
	inWords := func(one, noun string) []model.Run {
		runs := files(noun, model.PluralOther)
		runs[0].Plural.Forms[model.PluralOne] = []model.Run{model.TextR(one)}
		return runs
	}
	for name, tc := range map[string]struct {
		source, target []model.Run
		fails          bool
		locale         model.LocaleID
	}{
		"kept":                 {bold("Save"), bold("Enregistrer"), false, "fr"},
		"lost":                 {bold("Save"), []model.Run{model.TextR("Enregistrer")}, true, "fr"},
		"fewer plural forms":   {files("files", model.PluralOne, model.PluralOther), files("fichiers", model.PluralOther), false, "fr"},
		"further plural forms": {files("files", model.PluralOne, model.PluralOther), files("fichiers", model.PluralOne, model.PluralFew, model.PluralMany, model.PluralOther), false, "fr"},
		"one is 1 alone":       {files("files", model.PluralOne, model.PluralOther), inWords("Eine Datei", "Dateien"), false, "de"},
		"one is 0 and 1":       {files("files", model.PluralOne, model.PluralOther), inWords("Un fichier", "fichiers"), true, "fr"},
	} {
		t.Run(name, func(t *testing.T) {
			b := model.NewRunsBlock("b1", tc.source)
			b.SetTargetRuns(tc.locale, tc.target)
			assert.Equal(t, tc.fails, FailsChecks(t.Context(), b, PointChecks{TargetLocale: tc.locale}))
		})
	}
}

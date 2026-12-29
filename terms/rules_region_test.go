package terms_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func preferred(locale model.LocaleID, text string) termtypes.Term {
	return termtypes.Term{Locale: locale, Text: text, Status: model.TermPreferred}
}

func withStatus(locale model.LocaleID, text string, status model.TermStatus) termtypes.Term {
	return termtypes.Term{Locale: locale, Text: text, Status: status}
}

// required is what a set of rules requires, "basket: panier, corbeille" for a word
// with two renderings and "Compass: kept" for a name that stays as it is.
func required(rules []profile.TermRule) []string {
	var out []string
	for _, r := range rules {
		var words []string
		if r.DoNotTranslate {
			words = append(words, "kept")
		}
		for _, a := range r.Renderings() {
			words = append(words, a.Text)
		}
		out = append(out, r.Term+": "+strings.Join(words, ", "))
	}
	return out
}

// A region takes its words from the language beneath it, on both sides of a
// translation. A word of its own comes first, and a word to avoid there is not
// required there.
func TestRuleForConcept_Regions(t *testing.T) {
	basket := func(terms ...termtypes.Term) termtypes.Concept {
		return termtypes.Concept{ID: "basket", Terms: terms}
	}
	name := func(terms ...termtypes.Term) termtypes.Concept {
		return termtypes.Concept{ID: "compass", DoNotTranslate: true, Terms: terms}
	}
	tests := []struct {
		name           string
		concept        termtypes.Concept
		source, target model.LocaleID
		want           string
	}{
		{"the source region uses the terms of its language",
			basket(preferred("en", "basket"), preferred("fr", "panier")), "en-US", "fr", "basket: panier"},
		{"a name of the language is kept in a region",
			name(preferred("en", "Compass")), "en-US", "fr", "Compass: kept"},
		{"the target region uses the word of its language",
			basket(preferred("en", "basket"), preferred("fr", "panier")), "en", "fr-CA", "basket: panier"},
		{"both sides are regions",
			basket(preferred("en", "basket"), preferred("fr", "panier")), "en-US", "fr-CA", "basket: panier"},
		{"the other wordings of the language are accepted too",
			basket(preferred("en", "basket"), preferred("fr", "panier"), withStatus("fr", "corbeille", model.TermAdmitted)), "en", "fr-CA", "basket: panier, corbeille"},

		{"the word of the region applies alone",
			basket(preferred("en", "basket"), preferred("fr", "panier"), preferred("fr-CA", "chariot")), "en", "fr-CA", "basket: chariot"},
		{"an admitted word of the region applies alone",
			basket(preferred("en", "basket"), preferred("fr", "panier"), withStatus("fr-CA", "chariot", model.TermAdmitted)), "en", "fr-CA", "basket: chariot"},
		{"the source word of the region comes first",
			basket(preferred("en", "basket"), preferred("en-US", "cart"), preferred("fr", "panier")), "en-US", "fr", "cart: panier"},
		{"a source word to avoid in the region leaves the word of the language",
			basket(preferred("en", "basket"), withStatus("en-US", "cart", model.TermForbidden), preferred("fr", "panier")), "en-US", "fr", "basket: panier"},
		{"a word nobody approved for the region leaves the word of the language",
			basket(preferred("en", "basket"), preferred("fr", "panier"), withStatus("fr-CA", "chariot", model.TermProposed)), "en", "fr-CA", "basket: panier"},

		{"a word forbidden in the region is not required there",
			basket(preferred("en", "basket"), preferred("fr", "panier"), withStatus("fr-CA", "Panier", model.TermForbidden)), "en", "fr-CA", ""},
		{"a word retired in the region is not required there",
			basket(preferred("en", "basket"), preferred("fr", "panier"), withStatus("fr-CA", "panier", model.TermDeprecated)), "en", "fr-CA", ""},
		{"a competitor's word in the region is not required there",
			basket(preferred("en", "basket"), preferred("fr", "panier"), termtypes.Term{Locale: "fr-CA", Text: "panier", Status: model.TermForbidden, CompetitorTerm: true}), "en", "fr-CA", ""},
		{"a competitor's word in the language is not required in the region",
			basket(preferred("en", "basket"), termtypes.Term{Locale: "fr", Text: "panier", Status: model.TermApproved, CompetitorTerm: true}), "en", "fr-CA", ""},
		{"the next word of the language takes the place of a forbidden one",
			basket(preferred("en", "basket"), preferred("fr", "panier"), withStatus("fr", "corbeille", model.TermAdmitted), withStatus("fr-CA", "panier", model.TermForbidden)), "en", "fr-CA", "basket: corbeille"},
		{"a word forbidden in the language is not required in the region",
			basket(preferred("en", "basket"), withStatus("fr", "panier", model.TermForbidden)), "en", "fr-CA", ""},

		{"a language takes no word from a region",
			basket(preferred("en", "basket"), preferred("fr-CA", "chariot")), "en", "fr", ""},
		{"a region takes no word from another region",
			basket(preferred("en", "basket"), preferred("fr-FR", "panier")), "en", "fr-CA", ""},
		{"a source region uses no term of another region",
			basket(preferred("en-GB", "basket"), preferred("fr", "panier")), "en-US", "fr", ""},

		{"Taiwan uses the words of traditional Chinese",
			basket(preferred("en", "basket"), preferred("zh-Hant", "購物籃")), "en", "zh-TW", "basket: 購物籃"},
		{"with the script in the tag",
			basket(preferred("en", "basket"), preferred("zh-Hant", "購物籃")), "en", "zh-Hant-TW", "basket: 購物籃"},
		{"Hong Kong uses the words of traditional Chinese",
			basket(preferred("en", "basket"), preferred("zh-Hant", "購物籃")), "en", "zh-HK", "basket: 購物籃"},
		{"and none of the words in the other script",
			basket(preferred("en", "basket"), preferred("zh", "购物篮")), "en", "zh-TW", ""},
		{"China uses the words of simplified Chinese",
			basket(preferred("en", "basket"), preferred("zh", "购物篮")), "en", "zh-CN", "basket: 购物篮"},
		{"Serbian in Latin script takes no word in Cyrillic",
			basket(preferred("en", "basket"), preferred("sr", "корпа")), "en", "sr-Latn-RS", ""},

		{"British text takes no word from the original's language",
			basket(preferred("en", "color")), "en", "en-GB", ""},
		{"British text uses the words of en-GB",
			basket(preferred("en", "color"), preferred("en-GB", "colour")), "en", "en-GB", "color: colour"},
		{"from one region to another, the original's terms are those of the language",
			basket(preferred("en", "color"), preferred("en-GB", "colour")), "en-US", "en-GB", "color: colour"},
		{"from one region to another, a word of the language is not required",
			basket(preferred("en", "color")), "en-US", "en-GB", ""},
		{"from a region to its language, a word is no translation of itself",
			basket(preferred("en", "color")), "en-GB", "en", ""},
		{"from a region to its language",
			basket(preferred("en", "color"), preferred("en-GB", "colour")), "en-GB", "en", "colour: color"},
		{"a name is kept between regions",
			name(preferred("en", "Compass")), "en-US", "en-GB", "Compass: kept"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var want []string
			if tt.want != "" {
				want = []string{tt.want}
			}
			var got []profile.TermRule
			if rule, ok := terms.RuleForConcept(tt.concept, tt.source, tt.target); ok {
				got = append(got, rule)
			}
			assert.Equal(t, want, required(got))
			list := terms.RulesFromConcepts([]termtypes.Concept{tt.concept}, tt.source, tt.target)
			if len(list) > 0 && len(got) > 0 {
				list = list[len(list)-1:]
			}
			assert.Equal(t, got, list, "the list derives the rule of a concept as the concept alone does")
		})
	}
}

// Of several concepts for one source word, those with a word in the nearest
// language apply. The words of two languages would otherwise both be required.
func TestRulesFromConcepts_TheNearestLanguageAppliesAlone(t *testing.T) {
	concept := func(id string, terms ...termtypes.Term) termtypes.Concept {
		return termtypes.Concept{ID: id, Terms: terms}
	}
	name := concept("name", preferred("en", "Basket"))
	name.DoNotTranslate = true

	tests := []struct {
		name           string
		concepts       []termtypes.Concept
		source, target model.LocaleID
		want           []string
	}{
		{"a source word to avoid in the region is translated with the concept's word too", []termtypes.Concept{
			concept("a", preferred("en", "basket"), withStatus("en-US", "cart", model.TermForbidden), preferred("fr", "panier")),
		}, "en-US", "fr", []string{"cart: panier", "basket: panier"}},
		{"the word of the region",
			[]termtypes.Concept{
				concept("fr", preferred("en", "basket"), preferred("fr", "panier")),
				concept("ca", preferred("en", "Basket"), preferred("fr-CA", "chariot")),
				concept("ship", preferred("en", "ship"), preferred("fr", "navire")),
			}, "en", "fr-CA", []string{"Basket: chariot", "ship: navire"}},
		{"in the language itself, the word of the region is left out",
			[]termtypes.Concept{
				concept("fr", preferred("en", "basket"), preferred("fr", "panier")),
				concept("ca", preferred("en", "basket"), preferred("fr-CA", "chariot")),
			}, "en", "fr", []string{"basket: panier"}},
		{"two words of one language are both required, as they are in the language",
			[]termtypes.Concept{
				concept("a", preferred("en", "basket"), preferred("fr", "panier")),
				concept("b", preferred("en", "basket"), preferred("fr", "corbeille")),
			}, "en", "fr-CA", []string{"basket: panier", "basket: corbeille"}},
		{"the source word of the region",
			[]termtypes.Concept{
				concept("en", preferred("en", "basket"), preferred("fr", "panier")),
				concept("us", preferred("en-US", "basket"), preferred("fr", "chariot")),
			}, "en-US", "fr", []string{"basket: chariot"}},
		{"the word of the target region comes before that of the source region",
			[]termtypes.Concept{
				concept("en", preferred("en", "basket"), preferred("fr-CA", "chariot")),
				concept("us", preferred("en-US", "basket"), preferred("fr", "panier")),
			}, "en-US", "fr-CA", []string{"basket: chariot"}},
		{"a name and a word of the region",
			[]termtypes.Concept{
				name,
				concept("us", preferred("en-US", "basket"), preferred("fr", "panier")),
			}, "en-US", "fr", []string{"basket: panier"}},
		{"a name and a word of the language",
			[]termtypes.Concept{
				name,
				concept("fr", preferred("en", "basket"), preferred("fr", "panier")),
			}, "en", "fr-CA", []string{"Basket: kept"}},
		{"a name and a word in the languages themselves are both required",
			[]termtypes.Concept{
				name,
				concept("fr", preferred("en", "basket"), preferred("fr", "panier")),
			}, "en", "fr", []string{"Basket: kept", "basket: panier"}},
		{"a word that another concept forbids in the region",
			[]termtypes.Concept{
				concept("fr", preferred("en", "basket"), preferred("fr", "panier"), withStatus("fr", "corbeille", model.TermAdmitted)),
				concept("avoid", withStatus("fr-CA", "panier", model.TermForbidden)),
			}, "en", "fr-CA", []string{"basket: corbeille"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, required(terms.RulesFromConcepts(tt.concepts, tt.source, tt.target)))
		})
	}
}

// A word to avoid applies in the regions of its language and in those of its
// script.
func TestSourceWordRules_Regions(t *testing.T) {
	avoid := func(locale model.LocaleID) []termtypes.Concept {
		return []termtypes.Concept{{ID: "avoid", Terms: []termtypes.Term{withStatus(locale, "籃子", model.TermForbidden)}}}
	}
	tests := []struct {
		recorded, text model.LocaleID
		want           int
	}{
		{"fr", "fr-CA", 1},
		{"fr-CA", "fr", 0},
		{"zh-Hant", "zh-Hant-TW", 1},
		{"zh-Hant", "zh-TW", 1},
		{"zh-Hant", "zh-HK", 1},
		{"zh-Hant", "zh-CN", 0},
		{"zh-Hans", "zh-CN", 1},
		{"zh", "zh-Hant-TW", 1},
		{"sr-Latn", "sr-Latn-RS", 1},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s in %s", tt.recorded, tt.text), func(t *testing.T) {
			assert.Len(t, terms.SourceWordRules(avoid(tt.recorded), tt.text), tt.want)
		})
	}
}

// ownLanguageRule is the rule of a concept from the terms of the two languages
// themselves, without the languages beneath them.
func ownLanguageRule(c termtypes.Concept, source, target model.LocaleID) (profile.TermRule, bool) {
	src := c.HeadTerm(source)
	if src == nil {
		return profile.TermRule{}, false
	}
	rule := profile.TermRule{Term: src.Text, ConceptID: c.ID}
	if c.DoNotTranslate {
		rule.DoNotTranslate = true
		return rule, true
	}
	use := c.PreferredTerm(target)
	if use == nil {
		return profile.TermRule{}, false
	}
	rule.Replacement = use.Text
	for _, t := range c.Terms {
		if t.Locale == target && t.UsableForTranslation() && !strings.EqualFold(t.Text, use.Text) {
			rule.Accepted = append(rule.Accepted, profile.Rendering{Text: t.Text})
		}
	}
	return rule, true
}

// The languages beneath a language only add rules. A source word for which the
// two languages have a rule of their own keeps exactly those rules.
func TestRulesFromConcepts_ARuleOfTheLanguagesThemselvesStays(t *testing.T) {
	rnd := rand.New(rand.NewPCG(5730, 1))
	languages := []model.LocaleID{"en", "en-US", "en-GB", "fr", "fr-CA", "fr-FR", "zh", "zh-Hant", "zh-TW", "zh-Hant-TW"}
	statuses := []model.TermStatus{model.TermPreferred, model.TermPreferred, model.TermApproved, model.TermAdmitted, model.TermProposed, model.TermDeprecated, model.TermForbidden, ""}
	words := []string{"basket", "Basket", "cart", "panier", "chariot"}
	added := 0
	for range 20000 {
		concepts := make([]termtypes.Concept, 1+rnd.IntN(4))
		for i := range concepts {
			concepts[i] = termtypes.Concept{ID: fmt.Sprintf("c%d", i), DoNotTranslate: rnd.IntN(6) == 0}
			for range 1 + rnd.IntN(5) {
				concepts[i].Terms = append(concepts[i].Terms, withStatus(languages[rnd.IntN(len(languages))], words[rnd.IntN(len(words))], statuses[rnd.IntN(len(statuses))]))
			}
		}
		source, target := languages[rnd.IntN(len(languages))], languages[rnd.IntN(len(languages))]

		var own []profile.TermRule
		for _, c := range concepts {
			if rule, ok := ownLanguageRule(c, source, target); ok {
				own = append(own, rule)
			}
		}
		rules := terms.RulesFromConcepts(concepts, source, target)
		require.Equal(t, own, slices.Clip(append([]profile.TermRule(nil), profile.OwnTermRules(rules)...)),
			"%s to %s in %+v", source, target, concepts)
		if len(rules) > len(own) {
			added++
		}
	}
	assert.Greater(t, added, 1000, "sets with a rule from a language beneath")
}

func regionStore(t *testing.T, concepts ...termtypes.Concept) terms.Terminology {
	t.Helper()
	store := terms.NewInMemoryStore()
	for _, c := range concepts {
		require.NoError(t, store.AddConcept(t.Context(), c))
	}
	return store
}

// The terms that apply to a text in a region are its own and those of its
// language, each use found once.
func TestLookupApplying(t *testing.T) {
	store := regionStore(t,
		termtypes.Concept{ID: "basket", Terms: []termtypes.Term{preferred("en", "basket"), preferred("fr", "panier")}},
		termtypes.Concept{ID: "gift", Terms: []termtypes.Term{preferred("en", "basket"), preferred("fr-CA", "bourriche")}},
		termtypes.Concept{ID: "sale", Terms: []termtypes.Term{preferred("en", "sale"), preferred("en-US", "sale")}},
		termtypes.Concept{ID: "us", Terms: []termtypes.Term{preferred("en-US", "cart")}},
		termtypes.Concept{ID: "gb", Terms: []termtypes.Term{preferred("en-GB", "trolley")}},
	)
	found := func(source, target model.LocaleID) (out []string) {
		const text = "basket, sale, cart, trolley"
		matches, err := terms.LookupApplying(t.Context(), store, text, terms.LookupOptions{SourceLocale: source, TargetLocale: target})
		require.NoError(t, err)
		for _, m := range matches {
			assert.Equal(t, m.Term.Text, text[m.Position.Start:m.Position.End])
			out = append(out, fmt.Sprintf("%s %s %s", m.Concept.ID, m.Term.Locale, m.Term.Text))
		}
		return out
	}
	assert.Equal(t, []string{"basket en basket", "sale en-US sale", "us en-US cart"}, found("en-US", ""))
	assert.Equal(t, []string{"basket en basket", "sale en sale"}, found("en", ""))
	assert.Equal(t, []string{"gift en basket", "sale en-US sale", "us en-US cart"}, found("en-US", "fr-CA"),
		"the concept with a word of the region")
}

// The terms tools and the overlay show and check the words that apply in a
// region.
func TestTermTools_Regions(t *testing.T) {
	store := regionStore(t,
		termtypes.Concept{ID: "basket", Terms: []termtypes.Term{
			preferred("en", "basket"), preferred("fr", "panier"), withStatus("fr-CA", "couffin", model.TermForbidden),
		}},
		termtypes.Concept{ID: "sale", Terms: []termtypes.Term{preferred("en", "sale"), preferred("fr", "soldes")}},
		termtypes.Concept{ID: "sale-ca", Terms: []termtypes.Term{preferred("en", "sale"), preferred("fr-CA", "rabais")}},
	)
	block := func(target string) *model.Block {
		b := model.NewBlock("b1", "A basket on sale")
		b.SetTargetText("fr-CA", target)
		return b
	}
	enforce := terms.NewTermEnforceTool(store, terms.TermEnforceConfig{SourceLocale: "en-US", TargetLocale: "fr-CA"})
	for target, want := range map[string][]string{
		"Un panier en rabais":  nil,
		"Un chariot en rabais": {"basket: [panier]"},
		"Un panier en soldes":  {"sale: [rabais]"},
	} {
		var got []string
		for _, v := range terms.ViolationsFromBlock(processBlock(t, enforce, block(target))) {
			got = append(got, fmt.Sprintf("%s: %v", v.SourceTerm, v.Expected))
		}
		assert.Equal(t, want, got, target)
	}

	overlay, err := terms.LocateOverlay(t.Context(), store, block("").SourceRuns(), "en-US", "fr-CA")
	require.NoError(t, err)
	require.NotNil(t, overlay)
	assert.Equal(t, "panier", overlay.Spans[0].Props["target"])
}

// A region that takes the source term of its language takes the term's forms and
// its exact marking with it.
func TestRuleForConcept_RegionKeepsTheExactMarking(t *testing.T) {
	word := preferred("en", "flow")
	word.Forms, word.Exact = []string{"flows"}, true
	concept := termtypes.Concept{ID: "flow", Terms: []termtypes.Term{word, preferred("fr", "flux")}}
	for _, source := range []model.LocaleID{"en", "en-US"} {
		rule, ok := terms.RuleForConcept(concept, source, "fr-CA")
		require.True(t, ok, source)
		assert.Equal(t, []string{"flows"}, rule.Forms, source)
		assert.True(t, rule.Exact, source)
	}
}

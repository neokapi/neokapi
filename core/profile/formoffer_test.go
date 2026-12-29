package profile

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOfferForms(t *testing.T) {
	tests := []struct {
		name string
		rule TermRule
		used []string
		want []FormOffer
	}{
		{"a noun", TermRule{Term: "client", Replacement: "guest"}, nil, []FormOffer{{"client", "clients", "guests"}}},
		{"endings that differ", TermRule{Term: "company", Replacement: "business"}, nil, []FormOffer{{"company", "companies", "businesses"}}},
		{
			"a word that is spelled as a verb", TermRule{Term: "utilize", Replacement: "use"}, nil,
			[]FormOffer{{"utilize", "utilizes", "uses"}, {"utilize", "utilized", "used"}, {"utilize", "utilizing", "using"}},
		},
		{"a verb that no text has as one", TermRule{Term: "commence", Replacement: "start"}, nil, []FormOffer{{"commence", "commences", "starts"}}},
		{
			"a verb that a text has in one form", TermRule{Term: "commence", Replacement: "start"}, []string{"commencing"},
			[]FormOffer{{"commence", "commences", "starts"}, {"commence", "commenced", "started"}, {"commence", "commencing", "starting"}},
		},
		{
			"an irregular word to use", TermRule{Term: "purchase", Replacement: "buy"}, []string{"purchased"},
			[]FormOffer{{"purchase", "purchases", "buys"}, {"purchase", "purchased", ""}, {"purchase", "purchasing", "buying"}},
		},
		{"an irregular word to avoid", TermRule{Term: "lead", Replacement: "guide"}, []string{"lead", "led", "leading"}, []FormOffer{{"lead", "leads", "guides"}, {"lead", "leading", "guiding"}}},
		{"an irregular plural", TermRule{Term: "child", Replacement: "pupil"}, []string{"children"}, nil},
		{"no word to use", TermRule{Term: "synergy"}, nil, []FormOffer{{Word: "synergy", Form: "synergies"}}},
		{"a word to use without a plural", TermRule{Term: "programme", Replacement: "software"}, nil, []FormOffer{{Word: "programme", Form: "programmes"}}},
		{
			"two words to avoid", TermRule{Term: "client", Forms: []string{"customer"}, Replacement: "guest"}, nil,
			[]FormOffer{{"client", "clients", "guests"}, {"customer", "customers", "guests"}},
		},
		{"a form that is listed", TermRule{Term: "client", Forms: []string{"clients"}, Replacement: "guest", ReplacementForms: []string{"guests"}}, nil, nil},
		{"the word to use is the plural", TermRule{Term: "setting", Replacement: "settings"}, []string{"settings"}, nil},
		{"a noun in -ing", TermRule{Term: "meeting", Replacement: "session"}, []string{"meetings"}, []FormOffer{{"meeting", "meetings", "sessions"}}},
		{"a phrase", TermRule{Term: "team member", Replacement: "teammate"}, nil, []FormOffer{{"team member", "team members", "teammates"}}},

		{"a phrase with a particle", TermRule{Term: "log in", Replacement: "sign in"}, []string{"logs in"}, nil},
		{"an adjective", TermRule{Term: "simple", Replacement: "plain"}, nil, nil},
		{"a name to write", TermRule{Term: "quickcasts", Replacement: "Quickcast"}, nil, nil},
		{"a name to avoid", TermRule{Term: "QuickCast"}, []string{"quickcasts"}, nil},
		{"a competitor", TermRule{Term: "globex", Competitor: true}, nil, nil},
		{"a word to keep", TermRule{Term: "kapi", DoNotTranslate: true}, nil, nil},
		{"no word", TermRule{Replacement: "guest"}, nil, nil},
		{"a rule marked exact", TermRule{Term: "client", Replacement: "guest", Exact: true}, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			used := func(form string) bool { return slices.Contains(tt.used, form) }
			got := OfferForms(tt.rule, used, nil)
			assert.Equal(t, tt.want, got)

			// A rule that takes the offer finds each form, writes what the offer
			// shows, and gets no further offer.
			rule := tt.rule
			for _, o := range got {
				rule.Forms = append(rule.Forms, o.Form)
				if o.Replacement != "" && !slices.Contains(rule.ReplacementForms, o.Replacement) {
					rule.ReplacementForms = append(rule.ReplacementForms, o.Replacement)
				}
			}
			for _, o := range got {
				if len(tt.rule.Forms) == 0 {
					assert.Equal(t, o.Replacement, rule.ReplacementFor(o.Form))
				}
			}
			assert.Empty(t, OfferForms(rule, used, nil))
		})
	}
}

// Without the project's texts, only the likely forms are offered.
func TestOfferForms_NoTexts(t *testing.T) {
	assert.Equal(t, []FormOffer{{"commence", "commences", "starts"}}, OfferForms(TermRule{Term: "commence", Replacement: "start"}, nil, nil))
	assert.Empty(t, OfferForms(TermRule{Term: "meeting", Replacement: "session"}, nil, nil))
}

// A form that is a word of another rule is not offered.
func TestOfferForms_Taken(t *testing.T) {
	taken := func(form string) bool { return form == "clients" }
	rule := TermRule{Term: "client", Forms: []string{"customer"}, Replacement: "guest"}
	assert.Equal(t, []FormOffer{{"customer", "customers", "guests"}}, OfferForms(rule, nil, taken))
}

func TestAcceptForms(t *testing.T) {
	rule := TermRule{Term: "utilize", Replacement: "use"}
	accepted := AcceptForms(rule, []FormOffer{
		{"utilize", "utilizing", "using"},
		{"utilize", "utilizes", "uses"},
		{"utilize", "utilized", "applied"},  // shown with another replacement
		{"utilize", "utilization", "usage"}, // never offered
		{"client", "clients", "guests"},     // a word of another rule
	})
	assert.Equal(t, []FormOffer{{"utilize", "utilizes", "uses"}, {"utilize", "utilizing", "using"}}, accepted)
	assert.Empty(t, AcceptForms(rule, nil))
	assert.Equal(t, []FormOffer{{"commence", "commenced", "started"}},
		AcceptForms(TermRule{Term: "commence", Replacement: "start"}, []FormOffer{{"commence", "commenced", "started"}}),
		"a form that was offered for a text is accepted without that text")
}

func TestTermRule_WithReplacement(t *testing.T) {
	rule := TermRule{Term: "purchase", Replacement: "order", WordForms: []FormOffer{{"purchase", "purchases", "orders"}, {"purchase", "purchased", "ordered"}}}
	got := rule.WithReplacement("buy")
	assert.Equal(t, "buy", got.Replacement)
	assert.Equal(t, []FormOffer{{"purchase", "purchases", "buys"}, {"purchase", "purchased", ""}}, got.WordForms)
	assert.Equal(t, "orders", rule.WordForms[0].Replacement, "the rule itself stays")
}

func TestTermRule_WithListedForms(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rule  TermRule
		words []string
		forms []FormOffer
	}{
		{"a word and its plural", TermRule{Term: "client", Forms: []string{"clients"}, Replacement: "guest"}, []string{"client"}, []FormOffer{{"client", "clients", "guests"}}},
		{"the plural first", TermRule{Term: "clients", Forms: []string{"client"}, Replacement: "guest"}, []string{"client"}, []FormOffer{{"client", "clients", "guests"}}},
		{"the plural alone", TermRule{Term: "clients", Replacement: "guest"}, []string{"client"}, []FormOffer{{"client", "clients", "guests"}}},
		{"the plural of a word in -y", TermRule{Term: "companies", Replacement: "firm"}, []string{"company"}, []FormOffer{{"company", "companies", "firms"}}},
		{
			"two words with their plurals", TermRule{Term: "clients", Forms: []string{"client", "customer", "customers"}, Replacement: "guest"},
			[]string{"client", "customer"},
			[]FormOffer{{"client", "clients", "guests"}, {"customer", "customers", "guests"}},
		},
		{
			"the forms of a verb", TermRule{Term: "utilize", Forms: []string{"utilizing", "utilized"}, Replacement: "use"}, []string{"utilize"},
			[]FormOffer{{"utilize", "utilized", "used"}, {"utilize", "utilizing", "using"}},
		},
		{"a past form of an irregular word to use", TermRule{Term: "purchase", Forms: []string{"purchased"}, Replacement: "buy"}, []string{"purchase"}, []FormOffer{{"purchase", "purchased", ""}}},

		{"two words", TermRule{Term: "client", Forms: []string{"customer"}, Replacement: "guest"}, nil, nil},
		{"two plurals", TermRule{Term: "clients", Replacement: "guests"}, nil, nil},
		{"a word and its plural for a plural", TermRule{Term: "client", Forms: []string{"clients"}, Replacement: "guests"}, nil, nil},
		{"the plural of the word to use", TermRule{Term: "settings", Replacement: "setting"}, nil, nil},
		{"a word to use without a plural", TermRule{Term: "programs", Replacement: "software"}, nil, nil},
		{"a word in -s that is no plural", TermRule{Term: "news", Replacement: "feed"}, nil, nil},
		{"no word to use", TermRule{Term: "client", Forms: []string{"clients"}}, nil, nil},
		{"a name", TermRule{Term: "Quick cast", Forms: []string{"Quick casts"}, Replacement: "Quickcast"}, nil, nil},
		{"a rule that a person decided", TermRule{Term: "client", Forms: []string{"clients"}, Replacement: "guest", Exact: true}, nil, nil},
		{"a competitor", TermRule{Term: "globex", Forms: []string{"globexes"}, Replacement: "rival", Competitor: true}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := tc.rule.WithListedForms()
			if tc.words == nil {
				assert.False(t, changed)
				assert.Equal(t, tc.rule, got)
				return
			}
			assert.True(t, changed)
			assert.Equal(t, tc.words, got.AllForms())
			assert.Equal(t, tc.forms, got.WordForms)
			assert.Subset(t, got.Wordings(), tc.rule.AllForms(), "no listed word is left out")
			_, again := got.WithListedForms()
			assert.False(t, again)
		})
	}
}

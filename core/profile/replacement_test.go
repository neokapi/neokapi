package profile

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReplacementFor(t *testing.T) {
	client := TermRule{Term: "client", Forms: []string{"clients"}, Replacement: "guest", ReplacementForms: []string{"guests"}}
	bare := TermRule{Term: "client", Forms: []string{"clients"}, Replacement: "guest"}
	utilize := TermRule{
		Term: "utilize", Forms: []string{"utilizes", "utilized", "utilizing"},
		Replacement: "use", ReplacementForms: []string{"uses", "used", "using"},
	}
	commence := TermRule{
		Term: "commence", Forms: []string{"commences", "commenced", "commencing"},
		Replacement: "start", ReplacementForms: []string{"starts", "started", "starting"},
	}
	company := TermRule{Term: "company", Forms: []string{"companies"}, Replacement: "firm", ReplacementForms: []string{"firms"}}
	stop := TermRule{Term: "stop", Forms: []string{"stopped", "stopping"}, Replacement: "end", ReplacementForms: []string{"ended", "ending"}}
	logIn := TermRule{Term: "log in", Forms: []string{"logs in"}, Replacement: "sign in", ReplacementForms: []string{"signs in", "signed in"}}
	quickcast := TermRule{Term: "QuickCast", Forms: []string{"Quick Cast", "quick-cast"}, Replacement: "Quickcast"}
	vessel := TermRule{Term: "skip", Forms: []string{"skipet", "skipene"}, Replacement: "fartøy", ReplacementForms: []string{"fartøyet", "fartøyene"}}
	mouse := TermRule{Term: "mouse", Forms: []string{"mice"}, Replacement: "pointer", ReplacementForms: []string{"pointers"}}
	twoPlurals := TermRule{Term: "cactus", Forms: []string{"cactuses"}, Replacement: "index", ReplacementForms: []string{"indexes", "indexs"}}

	tests := []struct {
		name    string
		rule    TermRule
		matched string
		want    string
	}{
		{"the term itself", client, "client", "guest"},
		{"the term in another case", client, "Client", "guest"},
		{"a term of two words across a line break", TermRule{Term: "mail address", Replacement: "postal address"}, "mail\naddress", "postal address"},
		{"a form that contains the term", TermRule{Term: "client", Forms: []string{"client base"}, Replacement: "guest", ReplacementForms: []string{"guests"}}, "client base", ""},
		{"a form that contains the term, with its form listed", TermRule{Term: "client", Forms: []string{"client base"}, Replacement: "guest", ReplacementForms: []string{"guest base"}}, "Client base", "guest base"},
		{"a plural gets the plural", client, "clients", "guests"},
		{"a plural in another case", client, "Clients", "guests"},
		{"a plural with no listed form to write", bare, "clients", ""},
		{"third person", utilize, "utilizes", "uses"},
		{"a past form after a final e", utilize, "utilized", "used"},
		{"a final e dropped", utilize, "utilizing", "using"},
		{"a past form with an ending of its own spelling", commence, "commenced", "started"},
		{"a final e dropped on one side only", commence, "commencing", "starting"},
		{"a plural in -ies", company, "companies", "firms"},
		{"a doubled consonant", stop, "stopped", "ended"},
		{"a doubled consonant before -ing", stop, "stopping", "ending"},
		{"an ending inside a phrase", logIn, "logs in", "signs in"},
		{"another spelling of the term", quickcast, "Quick Cast", "Quickcast"},
		{"another spelling with a hyphen", quickcast, "quick-cast", "Quickcast"},
		{"an ending of another language", vessel, "skipet", "fartøyet"},
		{"a second ending of another language", vessel, "skipene", "fartøyene"},
		{"an irregular form", mouse, "mice", ""},
		{"two listed forms with the ending", twoPlurals, "cactuses", ""},
		{"no replacement", TermRule{Term: "client"}, "client", ""},
		{"a term that is a form of another word", TermRule{Term: "clients", Replacement: "guest", WordForms: []FormOffer{{"client", "clients", "guests"}}}, "Clients", "guests"},
		{"the same with no listed form to write", TermRule{Term: "clients", Replacement: "guest", WordForms: []FormOffer{{"client", "clients", ""}}}, "clients", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.rule.ReplacementFor(tt.matched))
		})
	}
}

// A finding on a declared form carries the matching form of the replacement,
// or none: the base form in its place is a wrong word ("Guest book online").
func TestHitsToFindings_ADeclaredForm(t *testing.T) {
	text := "Clients book online."
	find := func(rule TermRule) VoiceFinding {
		t.Helper()
		findings := HitsToFindings(MatchTermRulesInText([]TermRuleSet{{Rules: []TermRule{rule}}}, text), text, nil)
		require.Len(t, findings, 1)
		assert.Equal(t, "Clients", findings[0].OriginalText)
		assert.Equal(t, "client", findings[0].Metadata["term"])
		return findings[0]
	}

	listed := find(TermRule{Term: "client", Forms: []string{"clients"}, Replacement: "guest", ReplacementForms: []string{"guests"}})
	assert.Equal(t, "guests", listed.Metadata["replacement"])
	assert.Equal(t, `Use "guests" instead`, listed.Suggestion)

	unlisted := find(TermRule{Term: "client", Forms: []string{"clients"}, Replacement: "guest"})
	assert.NotContains(t, unlisted.Metadata, "replacement")
	assert.Equal(t, `Use the matching form of "guest" instead`, unlisted.Suggestion)
}

// The forms of a rule from the context log are other words to avoid, each with
// the one replacement.
func TestHitsToFindings_OtherWords(t *testing.T) {
	text := "Open the cast tool or the quick tool."
	rules := []TermRule{{Term: "cast tool", Forms: []string{"quick tool"}, Replacement: "Quickcast"}}
	findings := HitsToFindings(MatchTermRulesInText([]TermRuleSet{{Rules: rules, OtherWords: true}}, text), text, nil)
	require.Len(t, findings, 2)
	for _, f := range findings {
		assert.Equal(t, "Quickcast", f.Metadata["replacement"], f.OriginalText)
	}
}

// An accepted form of one of the words takes the matching form of the
// replacement, and its place is reported without one when there is none.
func TestHitsToFindings_WordForms(t *testing.T) {
	text := "Two clients, one client and a customer. They purchased it."
	sets := []TermRuleSet{{OtherWords: true, Rules: []TermRule{
		{Term: "client", Forms: []string{"customer"}, Replacement: "guest", WordForms: []FormOffer{{"client", "clients", "guests"}}},
		{Term: "purchase", Replacement: "buy", WordForms: []FormOffer{{Word: "purchase", Form: "purchased"}}},
	}}}
	got := map[string]string{}
	for _, f := range HitsToFindings(MatchTermRulesInText(sets, text), text, nil) {
		got[f.OriginalText] = f.Suggestion
	}
	assert.Equal(t, map[string]string{
		"clients":   `Use "guests" instead`,
		"client":    `Use "guest" instead`,
		"customer":  `Use "guest" instead`,
		"purchased": `Use the matching form of "buy" instead`,
	}, got)
}

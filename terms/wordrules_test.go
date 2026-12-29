package terms_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

func TestRuleDecision(t *testing.T) {
	keep := true
	tests := map[string]struct {
		rule profile.TermRule
		want terms.Decision
	}{
		"a word to avoid": {
			rule: profile.TermRule{Term: "utilize", Forms: []string{"utilizes"}, Replacement: "use", ReplacementForms: []string{"uses"}, Advisory: true, Scope: profile.ScopeProse},
			want: terms.Decision{Text: "utilize", Forms: []string{"utilizes"}, Status: model.TermForbidden, Replacement: "use", ReplacementForms: []string{"uses"}, Advisory: true, TextScope: profile.ScopeProse},
		},
		"a competitor's name": {
			rule: profile.TermRule{Term: "Globex", Competitor: true, DoNotTranslate: true},
			want: terms.Decision{Text: "Globex", Status: model.TermForbidden, Competitor: true},
		},
		"a word to use": {
			rule: profile.TermRule{Replacement: "workspace", ReplacementForms: []string{"workspaces"}},
			want: terms.Decision{Text: "workspace", Forms: []string{"workspaces"}, Status: model.TermPreferred},
		},
		"a name to keep": {
			rule: profile.TermRule{Term: " kapi ", Forms: []string{"kapi's"}, DoNotTranslate: true},
			want: terms.Decision{Text: "kapi", Forms: []string{"kapi's"}, Status: model.TermPreferred, DoNotTranslate: &keep},
		},
		"a word to avoid without its other forms": {
			rule: profile.TermRule{Term: "client", Replacement: "guest", Exact: true, PartOfSpeech: "noun"},
			want: terms.Decision{Text: "client", Status: model.TermForbidden, Replacement: "guest", Exact: true, PartOfSpeech: "noun"},
		},
		"a name to keep without its other forms": {
			rule: profile.TermRule{Term: "kapi", DoNotTranslate: true, Exact: true},
			want: terms.Decision{Text: "kapi", Status: model.TermPreferred, DoNotTranslate: &keep, Exact: true},
		},
		"do-not-translate with another word to write": {
			rule: profile.TermRule{Term: "Acmecloud", Replacement: "Acme Cloud", DoNotTranslate: true},
			want: terms.Decision{Text: "Acmecloud", Status: model.TermForbidden, Replacement: "Acme Cloud"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, ok := terms.RuleDecision(tt.rule, "en")
			assert.True(t, ok)
			tt.want.Locale = "en"
			assert.Equal(t, tt.want, got)
		})
	}
	_, ok := terms.RuleDecision(profile.TermRule{Note: "no word"}, "en")
	assert.False(t, ok)
}

// The part of speech of a rule becomes that of the term, and comes back in the rule.
// A decision without one leaves it.
func TestPartOfSpeechOfARule(t *testing.T) {
	d, ok := terms.RuleDecision(profile.TermRule{Term: "leverage", PartOfSpeech: "verb"}, "en")
	assert.True(t, ok)
	concepts, _, _, changed := terms.UpsertDecision(nil, d)
	assert.True(t, changed)
	concepts, _, _, changed = terms.UpsertDecision(concepts, d)
	assert.False(t, changed)
	d.PartOfSpeech = ""
	concepts, _, _, changed = terms.UpsertDecision(concepts, d)
	assert.False(t, changed)
	rules := terms.SourceWordRules(concepts, "en")
	assert.Len(t, rules, 1)
	assert.Equal(t, "verb", rules[0].PartOfSpeech)
	d.PartOfSpeech = "noun"
	concepts, _, _, changed = terms.UpsertDecision(concepts, d)
	assert.True(t, changed)
	assert.Equal(t, "noun", terms.SourceWordRules(concepts, "en")[0].PartOfSpeech)
}

// The terms can have a word and its plural as two words to avoid, from a rule that
// listed both. The plural takes the plural of the word to use, or nothing while no
// term lists it.
func TestSourceWordRules_AWordAndItsPlural(t *testing.T) {
	concept := func(use string, forms ...string) termtypes.Concept {
		return termtypes.Concept{ID: "c", Terms: []termtypes.Term{
			{Text: use, Locale: "en", Status: model.TermPreferred, Forms: forms},
			{Text: "client", Locale: "en", Status: model.TermForbidden},
			{Text: "clients", Locale: "en", Status: model.TermForbidden},
			{Text: "customers", Locale: "en", Status: model.TermForbidden},
		}}
	}
	for name, tc := range map[string]struct {
		concept termtypes.Concept
		want    []string
	}{
		"the plural is listed":          {concept("guest", "guests"), []string{"guest", "guests", "guest"}},
		"the plural is not listed":      {concept("guest"), []string{"guest", "", "guest"}},
		"the word to use is the plural": {concept("guests"), []string{"guests", "guests", "guests"}},
		"the word to use is a name":     {concept("Quickcast"), []string{"Quickcast", "", "Quickcast"}},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, r := range terms.SourceWordRules([]termtypes.Concept{tc.concept}, "en") {
				got = append(got, r.ReplacementFor(r.Term))
			}
			assert.Equal(t, tc.want, got)

			store := terms.NewInMemoryStore()
			require.NoError(t, store.AddConcept(t.Context(), tc.concept))
			found, err := terms.Locate(t.Context(), terms.LocateRequest{Store: store, Text: "A client, two clients and customers.", Locale: "en"})
			require.NoError(t, err)
			var written []string
			for _, o := range found {
				written = append(written, o.Write)
			}
			assert.ElementsMatch(t, tc.want, written)
		})
	}
}

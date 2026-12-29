package profile

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
)

// findUnlisted returns the findings in text. words has form/base form/tag of the
// words that matter, in their order.
func findUnlisted(t *testing.T, sets []TermRuleSet, runs []model.Run, words string) []check.Finding {
	t.Helper()
	text := check.NewGrammarText(runs)
	var parse []check.GrammarWord
	at := 0
	for token := range strings.FieldsSeq(words) {
		w := strings.Split(token, "/")
		require.Len(t, w, 3, token)
		i := strings.Index(text.Text[at:], w[0])
		require.GreaterOrEqual(t, i, 0, token)
		at += i
		parse = append(parse, check.GrammarWord{Start: at, End: at + len(w[0]), Lemma: w[1], Tag: w[2]})
		at += len(w[0])
	}
	x := NewUnlistedForms(sets)
	found := x.Findings(text, runs, parse)
	if len(found) > 0 {
		assert.True(t, x.CanOccur(text), "a text with a finding needs a parse")
	}
	return found
}

func ruleSet(rules ...TermRule) []TermRuleSet { return []TermRuleSet{{Rules: rules}} }

func textRuns(s string) []model.Run { return []model.Run{{Text: &model.TextRun{Text: s}}} }

func TestUnlistedForms(t *testing.T) {
	yes := true
	const text, words = "The clients pay.", "clients/client/NOUN pay/pay/VERB"
	for name, tc := range map[string]struct {
		sets        []TermRuleSet
		text, words string
		// found has the words of each finding with its suggestion.
		found []string
	}{
		"with a replacement": {
			ruleSet(TermRule{Term: "client", Replacement: "customer"}), text, words,
			[]string{`clients: Use "customers" instead, and add "clients" to the forms of the rule so that every check finds it`},
		},
		"with the same part of speech": {
			ruleSet(TermRule{Term: "client", PartOfSpeech: "noun"}), text, words,
			[]string{`clients: Add "clients" to the forms of the rule so that every check finds it`},
		},
		"with another part of speech": {ruleSet(TermRule{Term: "client", PartOfSpeech: "verb"}), text, words, nil},
		"with a part of speech that is not compared": {
			ruleSet(TermRule{Term: "client", PartOfSpeech: "properNoun"}), text, words,
			[]string{`clients: Add "clients" to the forms of the rule so that every check finds it`},
		},
		"without a replacement": {
			ruleSet(TermRule{Term: "client"}), text, words,
			[]string{`clients: Add "clients" to the forms of the rule so that every check finds it`},
		},
		"with a replacement whose form is not certain": {
			ruleSet(TermRule{Term: "client", Replacement: "person"}), "The clientele pays.", "clientele/client/NOUN pays/pay/VERB",
			[]string{`clientele: Use the matching form of "person" instead, and add "clientele" to the forms of the rule so that every check finds it`},
		},
		"two words, over a line break": {
			ruleSet(TermRule{Term: "sign up", Replacement: "register"}), "She signs\nup.", "She/she/PRON signs/sign/VERB up/up/ADP",
			[]string{"signs\nup: " + `Use "registers" instead, and add "signs up" to the forms of the rule so that every check finds it`},
		},
		"a listed form":              {ruleSet(TermRule{Term: "client", Forms: []string{"Clients"}}), text, words, nil},
		"a form of a widened rule":   {ruleSet(TermRule{Term: "client", WordForms: []FormOffer{{Form: "clients"}}}), text, words, nil},
		"the form to write":          {ruleSet(TermRule{Term: "client", Replacement: "clients"}), text, words, nil},
		"an exact rule":              {ruleSet(TermRule{Term: "client", Exact: true}), text, words, nil},
		"a name to keep":             {ruleSet(TermRule{Term: "client", DoNotTranslate: true}), text, words, nil},
		"the name of a competitor":   {ruleSet(TermRule{Term: "client", Competitor: true}), text, words, nil},
		"a rule with fixed capitals": {ruleSet(TermRule{Term: "client", CaseSensitive: &yes}), text, words, nil},
		"a suggested rule":           {[]TermRuleSet{{Suggested: true, Rules: []TermRule{{Term: "client"}}}}, text, words, nil},
		"a rule for headings":        {ruleSet(TermRule{Term: "client", Scope: "heading"}), text, words, nil},
		"a name in the text":         {ruleSet(TermRule{Term: "client"}), "The Clients group.", "Clients/client/PROPN group/group/NOUN", nil},
		"a web address":              {ruleSet(TermRule{Term: "client"}), "See https://example.com/clients/ now.", "clients/client/NOUN now/now/ADV", nil},
		"the wording of the rule itself": {
			ruleSet(TermRule{Term: "cart", Replacement: "shopping cart"}), "Two shopping carts and three carts.", "shopping/shopping/NOUN carts/cart/NOUN and/and/CCONJ three/three/NUM carts/cart/NOUN",
			[]string{`carts: Use "shopping carts" instead, and add "carts" to the forms of the rule so that every check finds it`},
		},
		"another word of the same rule": {
			[]TermRuleSet{{OtherWords: true, Rules: []TermRule{{Term: "client", Forms: []string{"patron"}, Replacement: "customer"}}}}, "The patrons pay.", "patrons/patron/NOUN pay/pay/VERB",
			[]string{`patrons: Use "customers" instead, and add "patrons" to the forms of the rule so that every check finds it`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var found []string
			for _, f := range findUnlisted(t, tc.sets, textRuns(tc.text), tc.words) {
				assert.Equal(t, check.CategoryUnlistedForm, f.Category)
				assert.False(t, f.Fails)
				found = append(found, f.OriginalText+": "+f.Suggestion)
			}
			assert.Equal(t, tc.found, found)
		})
	}
}

func TestUnlistedFormFinding(t *testing.T) {
	runs := []model.Run{
		{Text: &model.TextRun{Text: "Ærlige "}},
		{PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt:bold"}},
		{Text: &model.TextRun{Text: "Clients"}},
		{PcClose: &model.PcCloseRun{ID: "1", Type: "fmt:bold"}},
		{Text: &model.TextRun{Text: " use "}},
		{PcOpen: &model.PcOpenRun{ID: "2", Type: model.TypeInlineCode}},
		{Text: &model.TextRun{Text: "clients"}},
		{PcClose: &model.PcCloseRun{ID: "2", Type: model.TypeInlineCode}},
	}
	found := findUnlisted(t, []TermRuleSet{{From: "docs", Rules: []TermRule{{Term: "client", Replacement: "customer", ConceptID: "c1"}}}},
		runs, "Clients/client/NOUN use/use/VERB CODE/code/NOUN")
	require.Len(t, found, 1)
	assert.Equal(t, "Clients", found[0].Position.TextIn(runs))
	assert.Equal(t, `"Clients" is an unlisted form of "client"`, found[0].Message)
	assert.Equal(t, map[string]string{"term": "client", "form": "clients", "concept_id": "c1", "from": "docs"}, found[0].Metadata)
}

func TestUnlistedFormsNeedNoParse(t *testing.T) {
	x := NewUnlistedForms(ruleSet(TermRule{Term: "client", Forms: []string{"clients"}, Replacement: "customer"}))
	for text, want := range map[string]bool{
		"The client and the clients.":  false,
		"The customers pay.":           false,
		"The clientele of the client.": true,
	} {
		assert.Equal(t, want, x.CanOccur(check.NewGrammarText(textRuns(text))), text)
	}
	assert.Nil(t, NewUnlistedForms(ruleSet(TermRule{Replacement: "customer"})))
	assert.False(t, (*UnlistedForms)(nil).CanOccur(check.NewGrammarText(textRuns("Clients."))))
}

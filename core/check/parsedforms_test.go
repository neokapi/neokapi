package check

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// The parses are those of the kniv-v8-small-en model.
func TestParsedForms(t *testing.T) {
	phrases := []string{"client", "cart", "implement", "sign up", "buy", "company", "old", "client-side cache", "buyer"}
	for _, tc := range []struct {
		text, parse string
		// found has the words of each place with its phrase and its ending.
		found []string
	}{
		{
			"The clients pay for two carts, and our shopping carts are green.",
			"The/the/DET/1/det clients/client/NOUN/2/nsubj pay/pay/VERB/-1/root for/for/ADP/5/case two/two/NUM/5/nummod carts/cart/NOUN/2/obl ,/,/PUNCT/12/punct and/and/CCONJ/12/cc our/our/PRON/10/nmod:poss shopping/shopping/NOUN/10/compound carts/cart/NOUN/12/nsubj are/be/AUX/12/cop green/green/ADJ/2/conj ././PUNCT/2/punct",
			[]string{"clients client s", "carts cart s", "carts cart s"},
		},
		{ // a verb in two words, and two forms that begin another way
			"Nobody signs up twice, and he bought two companies.",
			"Nobody/nobody/PRON/1/nsubj signs/sign/VERB/-1/root up/up/ADP/1/compound:prt twice/twice/ADV/1/advmod ,/,/PUNCT/7/punct and/and/CCONJ/7/cc he/he/PRON/7/nsubj bought/buy/VERB/1/conj two/two/NUM/9/nummod companies/company/NOUN/7/obj ././PUNCT/1/punct",
			[]string{"signs up sign up s", "companies company s"},
		},
		{ // the parser gives a wrong base form
			"We are implementing it now.",
			"We/we/PRON/2/nsubj are/be/AUX/2/aux implementing/implemente/VERB/-1/root it/it/PRON/2/obj now/now/ADV/2/advmod ././PUNCT/2/punct",
			[]string{"implementing implement ing"},
		},
		{ // a hyphen, and a word that is not a form of the first part alone
			"They leveraged the data of both client-side caches.",
			"They/they/PRON/1/nsubj leveraged/leverage/VERB/-1/root the/the/DET/3/det data/data/NOUN/1/obj of/of/ADP/7/case both/both/DET/7/det client-side/client-side/NOUN/7/compound caches/cache/NOUN/3/nmod ././PUNCT/1/punct",
			[]string{"client-side caches client-side cache s"},
		},
		{ // a possessive, a comparison and another word with the same beginning
			"The buyers were buying the clients' oldest cart.",
			"The/the/DET/1/det buyers/buyer/NOUN/3/nsubj were/be/AUX/3/aux buying/buy/VERB/-1/root the/the/DET/5/det clients/client/NOUN/8/nmod:poss '/'s/PART/5/case oldest/old/ADJ/8/amod cart/cart/NOUN/3/obj ././PUNCT/3/punct",
			[]string{"buyers buyer s", "buying buy ing", "clients client s", "oldest old "},
		},
		{ // a name
			"The Clients group meets today.",
			"The/the/DET/2/det Clients/client/PROPN/2/compound group/group/NOUN/3/nsubj meets/meet/VERB/-1/root today/today/NOUN/3/obl:tmod ././PUNCT/3/punct",
			nil,
		},
	} {
		t.Run(tc.text, func(t *testing.T) {
			search := NewParsedForms(phrases)
			text := NewGrammarText([]model.Run{{Text: &model.TextRun{Text: tc.text}}})
			words := parseOf(t, text.Text, tc.parse)
			require.NoError(t, text.Check(words))
			var found []string
			for _, f := range search.Find(text, words) {
				found = append(found, text.Text[f.Start:f.End]+" "+phrases[f.Phrase]+" "+string(f.Ending))
				assert.Contains(t, places(search.Candidates(text)), [3]int{f.Phrase, f.Start, f.End})
			}
			assert.Equal(t, tc.found, found)
		})
	}
	assert.Empty(t, NewParsedForms(phrases).Candidates(&GrammarText{Text: "The client opens a cart. Care and signups."}))
}

func places(found []ParsedForm) (out [][3]int) {
	for _, f := range found {
		out = append(out, [3]int{f.Phrase, f.Start, f.End})
	}
	return out
}

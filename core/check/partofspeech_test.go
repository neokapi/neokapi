package check

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

func TestComparedPartOfSpeech(t *testing.T) {
	assert.Equal(t, "verb", ComparedPartOfSpeech(" Verb"))
	for _, other := range []string{"", "properNoun", "verb phrase"} {
		assert.Empty(t, ComparedPartOfSpeech(other), other)
	}
}

// The parses are those of the kniv-v8-small-en model.
func TestComparePartOfSpeech(t *testing.T) {
	const (
		verb = "We/we/PRON/1/nsubj leverage/leverage/VERB/-1/root the/the/DET/3/det data/data/NOUN/1/obj ././PUNCT/1/punct"
		noun = "This/this/PRON/1/nsubj gives/give/VERB/-1/root us/we/PRON/1/iobj leverage/leverage/NOUN/1/obj ././PUNCT/1/punct"
	)
	code := func(data string) model.Run {
		return model.Run{Ph: &model.PlaceholderRun{ID: "1", Type: "code", Data: data}}
	}
	text := func(s string) model.Run { return model.Run{Text: &model.TextRun{Text: s}} }
	for name, tc := range map[string]struct {
		runs  []model.Run
		parse string
		words string
		pos   string
		// kept and checked are what becomes of the finding.
		kept, checked bool
	}{
		"the same":         {[]model.Run{text("We leverage the data.")}, verb, "leverage", "verb", true, true},
		"another one":      {[]model.Run{text("This gives us leverage.")}, noun, "leverage", "verb", false, false},
		"the noun":         {[]model.Run{text("This gives us leverage.")}, noun, "leverage", "noun", true, true},
		"after a code":     {[]model.Run{text("Run "), code("<x/>"), text(" to leverage the cache.")}, "Run/run/VERB/-1/root CODE/code/NOUN/0/obj to/to/PART/3/mark leverage/leverage/VERB/0/advcl the/the/DET/5/det cache/cache/NOUN/3/obj ././PUNCT/0/punct", "leverage", "verb", true, true},
		"a phrase":         {[]model.Run{text("We leverage the data.")}, verb, "leverage the data", "noun", true, true},
		"no parsed word":   {[]model.Run{text("We leverage the data.")}, "We/we/PRON/-1/root", "leverage", "verb", true, false},
		"a rule without":   {[]model.Run{text("This gives us leverage.")}, noun, "leverage", "", true, true},
		"a name is a noun": {[]model.Run{text("The Clients group meets.")}, "The/the/DET/2/det Clients/client/PROPN/2/compound group/group/NOUN/3/nsubj meets/meet/VERB/-1/root", "Clients", "noun", true, true},
	} {
		t.Run(name, func(t *testing.T) {
			at := anchorOf(t, tc.runs, tc.words)
			f := Finding{Fails: true, Suggestion: `Use "use" instead`, Position: at, OriginalText: tc.words, Metadata: map[string]string{"replacement": "use"}}
			if tc.pos != "" {
				ReportByPartOfSpeech(&f, tc.pos)
				assert.False(t, f.Fails)
				assert.Equal(t, `Use "use" instead if it is a `+tc.pos+" here", f.Suggestion)
				assert.Nil(t, Fix(f, tc.runs, change.Ref{Block: "b"}, "r", "en"), "no fix before the comparison")
			}
			g := NewGrammarText(tc.runs)
			words := parseOf(t, g.Text, tc.parse)
			require.NoError(t, g.Check(words))
			assert.Equal(t, tc.kept, g.ComparePartOfSpeech(&f, words))
			if !tc.kept {
				return
			}
			assert.Equal(t, !tc.checked, f.Metadata[MetaPartOfSpeechUnchecked] != "")
			assert.Equal(t, tc.checked, f.Suggestion == `Use "use" instead`)
			assert.Equal(t, tc.checked, Fix(f, tc.runs, change.Ref{Block: "b"}, "r", "en") != nil)
		})
	}
}

// A rule without a replacement has no suggestion, so the condition has a sentence of
// its own until the words are compared.
func TestReportByPartOfSpeechWithoutASuggestion(t *testing.T) {
	runs := []model.Run{{Text: &model.TextRun{Text: "It is easy."}}}
	f := Finding{Position: model.RangeAnchorForBytes(runs, 6, 10)}
	ReportByPartOfSpeech(&f, "adjective")
	assert.Equal(t, "Change it if it is an adjective here", f.Suggestion)
	g := NewGrammarText(runs)
	require.True(t, g.ComparePartOfSpeech(&f, parseOf(t, g.Text, "It/it/PRON/2/nsubj is/be/AUX/2/cop easy/easy/ADJ/-1/root")))
	assert.Empty(t, f.Suggestion)
}

// anchorOf is the place of words in the runs.
func anchorOf(t *testing.T, runs []model.Run, words string) model.Anchor {
	t.Helper()
	at := FindTerm(model.RunsText(runs), words)
	require.Len(t, at, 1)
	return model.RangeAnchorForBytes(runs, at[0][0], at[0][1])
}

// The guidance gives the part of speech of a word only where a use of the word as
// another part of speech cannot fail a check.
func TestGuidedPartOfSpeechFollowsTheVerdict(t *testing.T) {
	for _, tc := range []struct {
		advisory     bool
		partOfSpeech string
		grammar      bool
		fails        bool
		guided       string
	}{
		{partOfSpeech: "verb", fails: true},
		{partOfSpeech: "verb", grammar: true, guided: "verb"},
		{partOfSpeech: "Verb", advisory: true, guided: "verb"},
		{partOfSpeech: "verb", advisory: true, grammar: true, guided: "verb"},
		{partOfSpeech: "properNoun", grammar: true, fails: true},
		{partOfSpeech: "properNoun", advisory: true},
		{grammar: true, fails: true},
		{advisory: true},
	} {
		assert.Equal(t, tc.fails, WordRuleFails(tc.advisory, tc.partOfSpeech, tc.grammar), "%+v", tc)
		assert.Equal(t, tc.guided, GuidedPartOfSpeech(tc.advisory, tc.partOfSpeech, tc.grammar), "%+v", tc)
	}
	assert.Equal(t, `"leverage" as a verb`, WithPartOfSpeech(`"leverage"`, "verb"))
	assert.Equal(t, `"simple" as an adjective`, WithPartOfSpeech(`"simple"`, "adjective"))
	assert.Equal(t, `"synergy"`, WithPartOfSpeech(`"synergy"`, ""))
}

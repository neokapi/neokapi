package check

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

func TestGrammarTextAndBack(t *testing.T) {
	text := func(s string) model.Run { return model.Run{Text: &model.TextRun{Text: s}} }
	open := func(id, typ string) model.Run { return model.Run{PcOpen: &model.PcOpenRun{ID: id, Type: typ}} }
	shut := func(id, typ string) model.Run { return model.Run{PcClose: &model.PcCloseRun{ID: id, Type: typ}} }
	mark := func(typ string) model.Run { return model.Run{Ph: &model.PlaceholderRun{ID: "9", Type: typ}} }

	for name, tc := range map[string]struct {
		runs []model.Run
		// text is what the parser receives. words maps a part of it to the
		// source text that its range covers.
		text  string
		words map[string]string
	}{
		"plain": {
			[]model.Run{text("The file is read.")}, "The file is read.",
			map[string]string{"file": "file", "is read": "is read"},
		},
		"characters beyond ASCII": {
			[]model.Run{text("Naïve café’s 日本 file is read.")}, "Naïve café’s 日本 file is read.",
			map[string]string{"café": "café", "’s": "’s", "日本": "日本", "is read": "is read"},
		},
		"inline code": {
			[]model.Run{text("Ærlig: "), open("1", model.TypeInlineCode), text("kapi.yaml"), shut("1", model.TypeInlineCode), text(" is read.")},
			"Ærlig: CODE is read.",
			map[string]string{"CODE": "kapi.yaml", "is read": "is read", "CODE is": "kapi.yaml is"},
		},
		"code marks in plain text": {
			[]model.Run{text("The `é.yaml` file and `b`.")}, "The CODE file and CODE.",
			map[string]string{"The CODE": "The `é.yaml`", "file": "file", "and CODE": "and `b`"},
		},
		"a link and emphasis": {
			[]model.Run{text("See "), open("1", "link:hyperlink"), text("the café "), open("2", "fmt:bold"), text("file"), shut("2", "fmt:bold"), shut("1", "link:hyperlink"), text(" now")},
			"See the café file now",
			map[string]string{"café": "café", "café file": "café file", "file now": "file now", "now": "now"},
		},
		"emphasis inside a word": {
			[]model.Run{open("1", "fmt:bold"), text("re"), shut("1", "fmt:bold"), text("reads it")}, "rereads it",
			map[string]string{"rereads": "rereads", "it": "it"},
		},
		"a placeholder and a line break": {
			[]model.Run{mark("code:variable"), text(" is"), mark("struct:break"), text("read")}, "CODE is read",
			map[string]string{"is": "is", "read": "read"},
		},
		"placeholders of a message": {
			[]model.Run{text("{who} sent {n, plural, one {# é} other {# files}} to {a b}.")}, "CODE sent CODE to {a b}.",
			map[string]string{"CODE sent": "{who} sent", "sent": "sent", "to": "to", "sent CODE": "sent {n, plural, one {# é} other {# files}}"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := NewGrammarText(tc.runs)
			assert.Equal(t, tc.text, g.Text)
			for word, want := range tc.words {
				at := strings.Index(g.Text, word)
				assert.Equal(t, want, g.Range(at, at+len(word)).TextIn(tc.runs), word)
			}
		})
	}
	assert.True(t, NewGrammarText([]model.Run{text("a")}).Range(0, 9).IsZero(), "a range outside the text")
}

// grammarSentences are sentences with the phrase that the rule reports, or "",
// and the parse of the kniv-v8-small-en model: a word per
// form/lemma/tag/head/relation (`kapi-check parse` prints it).
var grammarSentences = []struct{ text, found, parse string }{
	{"`kapi.yaml` says which language it is in.", "`kapi.yaml` says", "CODE/code/NOUN/1/nsubj says/say/VERB/-1/root which/which/DET/3/det language/language/NOUN/1/ccomp it/it/PRON/3/nsubj is/be/AUX/3/cop in/in/ADP/3/case ././PUNCT/1/punct"},
	{"The file, which is stored in `a`, says where it is.", "The file, which is stored in `a`, says", "The/the/DET/1/det file/file/NOUN/9/nsubj ,/,/PUNCT/5/punct which/which/PRON/5/nsubj:pass is/be/AUX/5/aux:pass stored/store/VERB/1/acl:relcl in/in/ADP/7/case CODE/code/NOUN/5/obl ,/,/PUNCT/1/punct says/say/VERB/-1/root where/where/ADV/9/ccomp it/it/PRON/10/nsubj is/be/AUX/10/cop ././PUNCT/9/punct"},
	{"The rule reads the text and decides.", "The rule reads the text and decides", "The/the/DET/1/det rule/rule/NOUN/2/nsubj reads/read/VERB/-1/root the/the/DET/4/det text/text/NOUN/2/obj and/and/CCONJ/6/cc decides/decide/VERB/2/conj ././PUNCT/2/punct"},
	{"A report naming the owner is short.", "A report naming", "A/a/DET/1/det report/report/NOUN/6/nsubj naming/name/VERB/1/acl the/the/DET/4/det owner/owner/NOUN/2/obj is/be/AUX/6/cop short/short/ADJ/-1/root ././PUNCT/6/punct"},
	{"The language is decided by the file.", "decided by the file", "The/the/DET/1/det language/language/NOUN/3/nsubj:pass is/be/AUX/3/aux:pass decided/decide/VERB/-1/root by/by/ADP/6/case the/the/DET/6/det file/file/NOUN/3/obl:agent ././PUNCT/3/punct"},
	{"The library shares the terms with your team.", "The library shares", "The/the/DET/1/det library/library/NOUN/2/nsubj shares/share/VERB/-1/root the/the/DET/4/det terms/term/NOUN/2/obj with/with/ADP/7/case your/your/PRON/7/nmod:poss team/team/NOUN/2/obl ././PUNCT/2/punct"},
	{"When a push says that the page changed, the page opens again.", "a push says", "When/when/ADV/3/advmod a/a/DET/2/det push/push/NOUN/3/nsubj says/say/VERB/11/advcl that/that/SCONJ/7/mark the/the/DET/6/det page/page/NOUN/7/nsubj changed/change/VERB/3/ccomp ,/,/PUNCT/3/punct the/the/DET/10/det page/page/NOUN/11/nsubj opens/open/VERB/-1/root again/again/ADV/11/advmod ././PUNCT/11/punct"},
	{"The list of open questions tells you what is left.", "The list of open questions tells", "The/the/DET/1/det list/list/NOUN/5/nsubj of/of/ADP/4/case open/open/ADJ/4/amod questions/question/NOUN/1/nmod tells/tell/VERB/-1/root you/you/PRON/5/iobj what/what/PRON/9/nsubj:pass is/be/AUX/9/aux:pass left/leave/VERB/5/ccomp ././PUNCT/5/punct"},
	{"The output has to name the batch.", "The output has to name", "The/the/DET/1/det output/output/NOUN/2/nsubj has/have/VERB/-1/root to/to/PART/4/mark name/name/VERB/2/xcomp the/the/DET/6/det batch/batch/NOUN/4/obj ././PUNCT/2/punct"},
	{"Every path must be absolute and name a folder.", "Every path must be absolute and name", "Every/every/DET/1/det path/path/NOUN/4/nsubj must/must/AUX/4/aux be/be/AUX/4/cop absolute/absolute/ADJ/-1/root and/and/CCONJ/6/cc name/name/VERB/4/conj a/a/DET/8/det folder/folder/NOUN/6/obj ././PUNCT/4/punct"},
	{"The terms are stored here and never decide the result.", "The terms are stored here and never decide", "The/the/DET/1/det terms/term/NOUN/3/nsubj:pass are/be/AUX/3/aux:pass stored/store/VERB/-1/root here/here/ADV/3/advmod and/and/CCONJ/7/cc never/never/ADV/7/advmod decide/decide/VERB/3/conj the/the/DET/9/det result/result/NOUN/7/obj ././PUNCT/3/punct"},
	{"One of those emails says why.", "One of those emails says", "One/one/NUM/4/nsubj of/of/ADP/3/case those/that/DET/3/det emails/email/NOUN/0/nmod says/say/VERB/-1/root why/why/ADV/4/advmod ././PUNCT/4/punct"},
	{"This tells the server to wait.", "This tells", "This/this/PRON/1/nsubj tells/tell/VERB/-1/root the/the/DET/3/det server/server/NOUN/1/iobj to/to/PART/5/mark wait/wait/VERB/1/xcomp ././PUNCT/1/punct"},
	{"The page has a date, and it says who wrote it.", "it says", "The/the/DET/1/det page/page/NOUN/2/nsubj has/have/VERB/-1/root a/a/DET/4/det date/date/NOUN/2/obj ,/,/PUNCT/8/punct and/and/CCONJ/8/cc it/it/PRON/8/nsubj says/say/VERB/2/conj who/who/PRON/10/nsubj wrote/write/VERB/8/ccomp it/it/PRON/10/obj ././PUNCT/2/punct"},
	{"What do these numbers tell you?", "these numbers tell", "What/what/PRON/4/obj do/do/AUX/4/aux these/this/DET/3/det numbers/number/NOUN/4/nsubj tell/tell/VERB/-1/root you/you/PRON/4/iobj ?/?/PUNCT/4/punct"},
	{"The autolinker asks for the package.", "The autolinker asks", "The/the/DET/1/det autolinker/autolinker/NOUN/2/nsubj asks/ask/VERB/-1/root for/for/ADP/5/case the/the/DET/5/det package/package/NOUN/2/obl ././PUNCT/2/punct"},
	{"The reviewer says it.", "", "The/the/DET/1/det reviewer/reviewer/NOUN/2/nsubj says/say/VERB/-1/root it/it/PRON/2/obj ././PUNCT/2/punct"},
	{"It carries out the check.", "", "It/it/PRON/1/nsubj carries/carry/VERB/-1/root out/out/ADP/1/compound:prt the/the/DET/4/det check/check/NOUN/1/obj ././PUNCT/1/punct"},
	{"The placeholder stands for a name.", "", "The/the/DET/1/det placeholder/placeholder/NOUN/2/nsubj stands/stand/VERB/-1/root for/for/ADP/5/case a/a/DET/5/det name/name/NOUN/2/obl ././PUNCT/2/punct"},
	{"This is what the placeholder stands for.", "", "This/this/PRON/2/nsubj is/be/AUX/2/cop what/what/PRON/-1/root the/the/DET/4/det placeholder/placeholder/NOUN/5/nsubj stands/stand/VERB/2/acl:relcl for/for/ADP/5/obl ././PUNCT/2/punct"},
	{"The block is held back.", "", "The/the/DET/1/det block/block/NOUN/3/nsubj:pass is/be/AUX/3/aux:pass held/hold/VERB/-1/root back/back/ADV/3/advmod ././PUNCT/3/punct"},
	{"The list shows how many entries of each kind you may decide.", "", "The/the/DET/1/det list/list/NOUN/2/nsubj shows/show/VERB/-1/root how/how/ADV/4/advmod many/many/ADJ/5/amod entries/entrie/NOUN/11/obj of/of/ADP/8/case each/each/DET/8/det kind/kind/NOUN/5/nmod you/you/PRON/11/nsubj may/may/AUX/11/aux decide/decide/VERB/2/ccomp ././PUNCT/2/punct"},
	{"The page shows how long the sentences are, whether you say you or we.", "", "The/the/DET/1/det page/page/NOUN/2/nsubj shows/show/VERB/-1/root how/how/ADV/4/advmod long/long/ADV/2/ccomp the/the/DET/6/det sentences/sentence/NOUN/4/nsubj are/be/AUX/4/cop ,/,/PUNCT/11/punct whether/whether/SCONJ/11/mark you/you/PRON/11/nsubj say/say/VERB/4/advcl you/you/PRON/11/obj or/or/CCONJ/14/cc we/we/PRON/12/conj ././PUNCT/2/punct"},
	{"The next step is one way of deciding the question.", "", "The/the/DET/2/det next/next/ADJ/2/amod step/step/NOUN/5/nsubj is/be/AUX/5/cop one/one/NUM/5/nummod way/way/NOUN/-1/root of/of/SCONJ/7/mark deciding/decide/VERB/5/acl the/the/DET/9/det question/question/NOUN/7/obj ././PUNCT/5/punct"},
	{"Each entry learned from the record stores the place.", "", "Each/each/DET/1/det entry/entry/NOUN/-1/root learned/learn/VERB/1/acl from/from/ADP/6/case the/the/DET/6/det record/record/NOUN/6/compound stores/store/NOUN/2/obl the/the/DET/8/det place/place/NOUN/2/obl ././PUNCT/2/punct"},
	{"The answer counts the rows by state and hold reason.", "", "The/the/DET/1/det answer/answer/NOUN/2/nsubj counts/count/VERB/-1/root the/the/DET/4/det rows/row/NOUN/2/obj by/by/ADP/6/case state/state/NOUN/2/obl and/and/CCONJ/8/cc hold/hold/VERB/2/conj reason/reason/NOUN/8/obj ././PUNCT/2/punct"},
	{"The help mentions it, and Choose a provider describes it.", "", "The/the/DET/1/det help/help/NOUN/2/nsubj mentions/mention/VERB/-1/root it/it/PRON/2/obj ,/,/PUNCT/6/punct and/and/CCONJ/6/cc Choose/choose/VERB/2/conj a/a/DET/8/det provider/provider/NOUN/6/obj describes/describe/VERB/6/ccomp it/it/PRON/9/obj ././PUNCT/2/punct"},
	{"The page is named by its path.", "", "The/the/DET/1/det page/page/NOUN/3/nsubj:pass is/be/AUX/3/aux:pass named/name/VERB/-1/root by/by/ADP/6/case its/its/PRON/6/nmod:poss path/path/NOUN/3/obl:agent ././PUNCT/3/punct"},
	{"The text is judged by the score.", "", "The/the/DET/1/det text/text/NOUN/3/nsubj:pass is/be/AUX/3/aux:pass judged/judge/VERB/-1/root by/by/ADP/6/case the/the/DET/6/det score/score/NOUN/3/obl:agent ././PUNCT/3/punct"},
	{"The file is named by hand.", "", "The/the/DET/1/det file/file/NOUN/3/nsubj:pass is/be/AUX/3/aux:pass named/name/VERB/-1/root by/by/ADP/5/case hand/hand/NOUN/3/obl ././PUNCT/3/punct"},
	{"The report is checked and named by a person.", "", "The/the/DET/1/det report/report/NOUN/3/nsubj:pass is/be/AUX/3/aux:pass checked/check/VERB/-1/root and/and/CCONJ/5/cc named/name/VERB/3/conj by/by/ADP/8/case a/a/DET/8/det person/person/NOUN/3/obl:agent ././PUNCT/3/punct"},
	{"The caller asks for a page.", "", "The/the/DET/1/det caller/caller/NOUN/2/nsubj asks/ask/VERB/-1/root for/for/ADP/5/case a/a/DET/5/det page/page/NOUN/2/obl ././PUNCT/2/punct"},
	{"The doctor says it is late, and the company believes it.", "", "The/the/DET/1/det doctor/doctor/NOUN/2/nsubj says/say/VERB/-1/root it/it/PRON/5/nsubj is/be/AUX/5/cop late/late/ADJ/2/ccomp ,/,/PUNCT/10/punct and/and/CCONJ/10/cc the/the/DET/9/det company/company/NOUN/10/nsubj believes/believe/VERB/2/conj it/it/PRON/10/obj ././PUNCT/2/punct"},
	{"The United States wants a new law.", "", "The/the/DET/2/det United/United/ADJ/2/amod States/State/PROPN/3/nsubj wants/want/VERB/-1/root a/a/DET/6/det new/new/ADJ/6/amod law/law/NOUN/3/obj ././PUNCT/3/punct"},
	{"Most of the users want it.", "", "Most/most/ADJ/4/nsubj of/of/ADP/3/case the/the/DET/3/det users/user/NOUN/0/nmod want/want/VERB/-1/root it/it/PRON/4/obj ././PUNCT/4/punct"},
	{"Everyone and the server know it.", "", "Everyone/everyone/PRON/4/nsubj and/and/CCONJ/3/cc the/the/DET/3/det server/server/NOUN/0/conj know/know/VERB/-1/root it/it/PRON/4/obj ././PUNCT/4/punct"},
	{"The assistant opens the file. It asks you first.", "", "The/the/DET/1/det assistant/assistant/NOUN/2/nsubj opens/open/VERB/-1/root the/the/DET/4/det file/file/NOUN/2/obj ././PUNCT/2/punct It/it/PRON/7/nsubj asks/ask/VERB/-1/root you/you/PRON/7/iobj first/first/ADV/7/advmod ././PUNCT/7/punct"},
	{"It says nothing.", "", "It/it/PRON/1/nsubj says/say/VERB/-1/root nothing/nothing/PRON/1/obj ././PUNCT/1/punct"},
	{"The result speaks for itself.", "", "The/the/DET/1/det result/result/NOUN/2/nsubj speaks/speak/VERB/-1/root for/for/ADP/4/case itself/itself/PRON/2/obl ././PUNCT/2/punct"},
	{"{name} says it.", "", "CODE/CODE/NOUN/1/nsubj says/say/VERB/-1/root it/it/PRON/1/obj ././PUNCT/1/punct"},
	{"The command is fire and forget.", "", "The/the/DET/1/det command/command/NOUN/3/nsubj is/be/AUX/3/cop fire/fire/NOUN/-1/root and/and/CCONJ/5/cc forget/forget/VERB/3/conj ././PUNCT/3/punct"},
}

// parseOf reads a parse of grammarSentences for the text that the parser
// receives.
func parseOf(t *testing.T, text, parse string) []GrammarWord {
	t.Helper()
	var words []GrammarWord
	at := 0
	for token := range strings.FieldsSeq(parse) {
		f := strings.Split(token, "/")
		require.Len(t, f, 5, token)
		head, err := strconv.Atoi(f[3])
		require.NoError(t, err)
		start := at + strings.Index(text[at:], f[0])
		at = start + len(f[0])
		words = append(words, GrammarWord{Start: start, End: at, Lemma: f[1], Tag: f[2], Head: head, Relation: f[4]})
	}
	return words
}

func TestGrammarRule(t *testing.T) {
	rule := NewGrammarRule(WordingOptions{
		Fails: true,
		Verbs: map[string][]string{"hold": {"contain"}, "stand": {"be"}, "carry": {"include"}, "choose": {"select"}},
	})
	for _, tc := range grammarSentences {
		t.Run(tc.text, func(t *testing.T) {
			text := NewGrammarText([]model.Run{{Text: &model.TextRun{Text: tc.text}}})
			words := parseOf(t, text.Text, tc.parse)
			require.NoError(t, text.Check(words))
			var found []string
			for _, f := range rule.Findings(text, words) {
				assert.Equal(t, CategoryThingSubject, f.Category)
				assert.False(t, f.Fails, "the rule only reports")
				found = append(found, strings.Split(f.Message, `"`)[1])
			}
			assert.Equal(t, tc.found, strings.Join(found, " | "))
		})
	}
}

func TestGrammarRuleUsesTheProjectsWords(t *testing.T) {
	text := NewGrammarText([]model.Run{{Text: &model.TextRun{Text: "The caller holds the file, which names it."}}})
	words := parseOf(t, text.Text, "The/the/DET/1/det caller/caller/NOUN/2/nsubj holds/hold/VERB/-1/root the/the/DET/4/det file/file/NOUN/2/obj ,/,/PUNCT/7/punct which/which/PRON/7/nsubj names/name/VERB/4/acl:relcl it/it/PRON/7/obj ././PUNCT/2/punct")
	messages := func(o WordingOptions) (out []string) {
		for _, f := range NewGrammarRule(o).Findings(text, words) {
			out = append(out, f.Message+". "+f.Suggestion)
		}
		return out
	}
	names := `"the file, which names" describes a thing as a person. Use the verb for what happens, such as "lists", "contains" or "sets"`
	assert.Equal(t, []string{names}, messages(WordingOptions{}))
	assert.Empty(t, messages(WordingOptions{People: []string{"file"}}))
	assert.Equal(t, []string{`"The caller holds": this project does not use "hold" for a thing. Use "contains"`, names},
		messages(WordingOptions{Things: []string{"caller"}, Verbs: map[string][]string{"hold": {"contain"}}}))
}

func TestGrammarRuleAppliesToATextWithAVerb(t *testing.T) {
	rule := NewGrammarRule(WordingOptions{Verbs: map[string][]string{"hold": {"contain"}, "choose": {"select"}}})
	for text, want := range map[string]bool{
		"The file says it.":              true,
		"It knew it.":                    true,
		"Deciding it takes time.":        true,
		"It keeps forgetting the value.": true,
		"the file (named by it)":         true,
		"The page holds it.":             true,
		"The rule chose it.":             true,
		"The page contains it.":          false,
		"The string is long.":            false,
		"The sayings of the page.":       false,
		"`names`":                        false,
		"":                               false,
	} {
		assert.Equal(t, want, rule.Applies(NewGrammarText([]model.Run{{Text: &model.TextRun{Text: text}}})), text)
	}
	for _, tc := range grammarSentences {
		if tc.found != "" {
			assert.True(t, NewGrammarRule(WordingOptions{}).Applies(NewGrammarText([]model.Run{{Text: &model.TextRun{Text: tc.text}}})), tc.text)
		}
	}
}

func TestGrammarParseThatDoesNotFitTheText(t *testing.T) {
	text := NewGrammarText([]model.Run{{Text: &model.TextRun{Text: "The file says it."}}})
	fits := parseOf(t, text.Text, "The/the/DET/1/det file/file/NOUN/2/nsubj says/say/VERB/-1/root it/it/PRON/2/obj ././PUNCT/2/punct")
	require.NoError(t, text.Check(fits))
	require.NoError(t, text.Check(nil))
	for name, change := range map[string]func(w []GrammarWord){
		"outside the text":  func(w []GrammarWord) { w[4].End = 99 },
		"empty":             func(w []GrammarWord) { w[1].End = w[1].Start },
		"out of order":      func(w []GrammarWord) { w[1], w[2] = w[2], w[1] },
		"an unknown head":   func(w []GrammarWord) { w[0].Head = 5 },
		"a negative head":   func(w []GrammarWord) { w[0].Head = -2 },
		"a circle of words": func(w []GrammarWord) { w[2].Head = 1 },
	} {
		words := append([]GrammarWord(nil), fits...)
		change(words)
		assert.Error(t, text.Check(words), name)
	}
}

func TestPlaceholders(t *testing.T) {
	for text, want := range map[string][]string{
		"{name} and {a.b_1}": {"{name}", "{a.b_1}"},
		"{count, plural, one {# file} other {# files}} {x}": {"{count, plural, one {# file} other {# files}}", "{x}"},
		"{} {a b} { a} {a": nil,
		"{a, {b} c":        {"{b}"},
		"} {a, {b}} } {c}": {"{a, {b}}", "{c}"},
		strings.Repeat("{a,", 3) + "{b}" + strings.Repeat("}", 2): {"{a,{a,{b}}}"},
	} {
		found := newPlaceholders(text)
		var got []string
		for i := 0; i < len(text); i++ {
			if end := found.end(i); end > 0 {
				got = append(got, text[i:end])
				i = end - 1
			}
		}
		assert.Equal(t, want, got, text)
	}
}

// Openings without an end cost no more than the length of the text.
func TestPlaceholdersReadTheTextOnce(t *testing.T) {
	const length = 128 << 10
	for _, unit := range []string{"{a,", "{a", "{", "{a,}", "{a, b}}"} {
		text := strings.Repeat(unit, length/len(unit))
		found := newPlaceholders(text)
		for i := range len(text) {
			found.end(i)
		}
		assert.LessOrEqual(t, found.steps, 3*len(text), unit)
	}
}

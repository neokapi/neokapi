package check

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnglishFormsFile(t *testing.T) {
	lists, err := parseFormLists(englishForms)
	require.NoError(t, err)
	for name, list := range lists.sections() {
		for word := range *list {
			assert.Equal(t, strings.ToLower(word), word, name)
		}
	}
	for word := range lists.adjective {
		assert.False(t, lists.notAdjective[word], "%s is in two lists that say the opposite", word)
	}

	// The words of a section are in alphabetical order, so a word has one place.
	for section := range strings.SplitSeq(englishForms, "[") {
		_, words, ok := strings.Cut(section, "]\n")
		if !ok {
			continue
		}
		words, _, _ = strings.Cut(words, "#")
		assert.True(t, slices.IsSorted(strings.Fields(words)), section)
	}
}

func TestParseFormLists_Errors(t *testing.T) {
	for text, want := range map[string]string{
		"go":                         `the word "go" is in no section`,
		"[verbs]\ngo":                `section "verbs" is unknown`,
		"[particle]\nin\nout in":     `"in" is twice in section "particle"`,
		"[particle]\nin\n[particle]": `section "particle" is there twice`,
		"[particle]\n# none":         `section "particle" has no word`,
	} {
		_, err := parseFormLists(text)
		assert.ErrorContains(t, err, want)
	}
}

func TestRegularForms(t *testing.T) {
	// The forms of each word: -s, -ed and -ing, "" for one that is missing.
	tests := map[string][3]string{
		"client":   {"clients", "cliented", "clienting"},
		"company":  {"companies", "companied", "companying"},
		"utilize":  {"utilizes", "utilized", "utilizing"},
		"commence": {"commences", "commenced", "commencing"},
		"purchase": {"purchases", "purchased", "purchasing"},
		"address":  {"addresses", "addressed", "addressing"},
		"process":  {"processes", "processed", "processing"},
		"box":      {"boxes", "boxed", "boxing"},
		"play":     {"plays", "played", "playing"},
		"reply":    {"replies", "replied", "replying"},
		"stop":     {"stops", "stopped", "stopping"},
		"visit":    {"visits", "visited", "visiting"},
		"refer":    {"refers", "referred", "referring"},
		"look":     {"looks", "looked", "looking"},
		"agree":    {"agrees", "agreed", "agreeing"},
		"tie":      {"ties", "tied", "tying"},
		"video":    {"videos", "videoed", "videoing"},
		"echo":     {"echoes", "echoed", "echoing"},
		"status":   {"statuses", "statused", "statusing"},
		"e-mail":   {"e-mails", "e-mailed", "e-mailing"},
		"café":     {"cafés", "caféed", "caféing"},

		// "canceled" and "cancelled" are both in use.
		"cancel": {"cancels", "", ""},
		// Irregular: a plural, or a past form.
		"child":    {"", "childed", "childing"},
		"salesman": {"", "salesmaned", "salesmaning"},
		"human":    {"humans", "humaned", "humaning"},
		"knife":    {"", "knifed", "knifing"},
		"software": {"", "softwared", "softwaring"},
		"lead":     {"leads", "", "leading"},
		"buy":      {"buys", "", "buying"},
		"get":      {"gets", "", "getting"},
		"business": {"businesses", "businessed", "businessing"},
		"fitness":  {"", "fitnessed", "fitnessing"},
		// A noun in -ing.
		"meeting": {"meetings", "", ""},

		// Phrases.
		"team member":   {"team members", "", ""},
		"log in":        {},
		"sign-up":       {"sign-ups", "sign-uped", "sign-uping"},
		"point of sale": {},

		// No form at all: an adjective, an adverb, a form, a name, other signs.
		"simple": {}, "easy": {}, "easily": {}, "powerful": {}, "seamless": {}, "technical": {}, "the": {}, "made": {}, "very": {},
		"updated": {}, "Quickcast": {}, "QuickCast": {}, "API": {}, "web2": {}, "don't": {}, "C++": {}, "": {}, " ": {}, "a": {},
		// "family" and "table" are not adjectives, and "embed" is not a form.
		"family": {"families", "familied", "familying"},
		"table":  {"tables", "tabled", "tabling"},
		"embed":  {"embeds", "embedded", "embedding"},
	}
	for word, want := range tests {
		t.Run(word, func(t *testing.T) {
			got := map[EnglishEnding]string{}
			for _, f := range RegularForms(word) {
				got[f.Ending] = f.Form
			}
			assert.Equal(t, want, [3]string{got[EndingS], got[EndingEd], got[EndingIng]})
		})
	}
	// A plural and a word with one shape for one and many take no plural.
	for _, word := range []string{"clients", "series", "news", "analysis"} {
		for _, f := range RegularForms(word) {
			assert.NotEqual(t, EndingS, f.Ending, word)
		}
	}
}

func TestIrregularPlural(t *testing.T) {
	for word, want := range map[string]bool{
		"child": true, "grandchild": true, "mouse": true, "salesman": true, "team foreman": true, "knife": true,
		"client": false, "human": false, "software": false, "simple": false, "Child": false, "child of ours": false, "": false,
	} {
		assert.Equal(t, want, IrregularPlural(word), word)
	}
	for word := range formLists().noPlural {
		assert.False(t, IrregularPlural(word), word)
		for _, f := range RegularForms(word) {
			assert.NotEqual(t, EndingS, f.Ending, word)
		}
	}
}

func TestRegularForms_Likely(t *testing.T) {
	likely := func(word string) []string {
		var out []string
		for _, f := range RegularForms(word) {
			if f.Likely {
				out = append(out, f.Form)
			}
		}
		return out
	}
	assert.Equal(t, []string{"clients"}, likely("client"), "the spelling does not show that it is a noun")
	assert.Equal(t, []string{"purchases"}, likely("purchase"))
	assert.Equal(t, []string{"utilizes", "utilized", "utilizing"}, likely("utilize"))
	assert.Equal(t, []string{"notifies", "notified", "notifying"}, likely("notify"))
	assert.Empty(t, likely("meeting"), "the word is a noun or a form of meet")
}

func TestSingular(t *testing.T) {
	for plural, want := range map[string]string{
		"clients": "client", "guides": "guide", "settings": "setting", "team members": "team member", "e-mails": "e-mail",
		"companies": "company", "categories": "category", "cookies": "cookie", "movies": "movie",
		"boxes": "box", "matches": "match", "caches": "cache", "classes": "class", "addresses": "address", "crashes": "crash",
		"heroes": "hero", "shoes": "shoe", "responses": "response", "aliases": "alias", "sizes": "size", "utilizes": "utilize", "waltzes": "waltz",

		// The spelling does not show the word.
		"statuses": "", "houses": "", "quizzes": "",
		// No plural, or an irregular one.
		"client": "", "status": "", "process": "", "analysis": "", "news": "", "series": "", "analytics": "", "canvas": "", "always": "",
		"this": "", "children": "", "utilized": "", "Clients": "", "logs in": "", "s": "", "": "",
	} {
		assert.Equal(t, want, Singular(plural), plural)
	}
	// It undoes RegularForms, apart from the plurals of which it returns none.
	for _, word := range []string{"client", "company", "box", "cache", "hero", "team member", "use", "purchase", "meeting", "tie", "video"} {
		for _, f := range RegularForms(word) {
			if f.Ending == EndingS {
				assert.Equal(t, word, Singular(f.Form))
			}
		}
	}
}

func TestRegularEnding(t *testing.T) {
	for _, tc := range []struct {
		word, form string
		want       EnglishEnding
	}{
		{"client", "clients", EndingS}, {"utilize", "utilized", EndingEd}, {"stop", "stopping", EndingIng},
		{"client", "client", ""}, {"clients", "client", ""}, {"client", "customer", ""}, {"buy", "bought", ""},
	} {
		got, ok := RegularEnding(tc.word, tc.form)
		assert.Equal(t, tc.want, got, tc.form)
		assert.Equal(t, tc.want != "", ok, tc.form)
	}
}

package rulesview

import (
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop/optypes"
)

// A source keeps the blocks of the named files and those that may write a
// wording, and each question reads its own from among them: whatever else is
// asked at the same time, the answer is the one it has alone.
func TestSource_AnswersEachQuestionAsAlone(t *testing.T) {
	name := term("web hook", "webhook")
	name.Term.Forms = []string{"web-hook", "Webhook"}
	note := optypes.Subject{Kind: optypes.SubjectNote, Text: "Address the reader"}
	questions := []Decision{
		{Kind: DecisionName, Subject: name, Options: []Option{{Form: "webhook"}, {Form: "web hook"}, {Form: "web-hook"}, {Form: "Webhook"}}},
		{Kind: DecisionWord, Subject: term("use", "utilize"), Seen: &optypes.Evidence{Path: "docs/a.md", Quote: "We utilize it"}},
		{Kind: DecisionDisagreement, Subject: term("studio", "business"), Options: []Option{{Subject: term("studio", "business")}, {Subject: term("studio", "atelier")}}},
		{Kind: DecisionNote, Subject: note, Seen: &optypes.Evidence{Path: "docs/b.md", Quote: "gone"}},
	}
	var all []Block
	for i, text := range []string{
		"Nothing to see", "Other words", "A web hook and a webhook", "We utilize it", "The business", "An atelier", "One studio", "Utilized", "The web-hook", "See it", "We utilize it", "No words",
	} {
		all = append(all, Block{Path: []string{"docs/a.md", "docs/b.md", "docs/c.md"}[i%3], Doc: "d", Key: strconv.Itoa(i), Text: text})
	}
	wanted := WantedBy(questions)
	assert.Equal(t, []string{"docs/a.md", "docs/b.md"}, wanted.Files)
	together := SourceOf(wanted, all)
	assert.Equal(t, 11, together.Len(), "the two named files whole, and a file's blocks that write a wording")

	fill := func(source *Source, d Decision) Decision {
		d.Options = slices.Clone(d.Options)
		Counter{Source: source}.Fill(&d)
		return d
	}
	for _, d := range questions {
		assert.Equal(t, fill(SourceOf(WantedBy([]Decision{d}), all), d), fill(together, d))
	}
	filled := fill(together, questions[0])
	assert.Equal(t, 2, filled.Options[0].Reported.Blocks)
	assert.Equal(t, 1, filled.Options[1].Blocks)
	filled = fill(together, questions[1])
	assert.Equal(t, []string{"3", "10"}, []string{filled.Reported.Places[0].Block, filled.Reported.Places[1].Block}, "in reading order, without the longer word")
	assert.Equal(t, "3", filled.SeenAt.Block)
	assert.Equal(t, LostText, fill(together, questions[3]).SeenLost)

	assert.True(t, WantedBy([]Decision{{Kind: DecisionNote, Subject: note}}).Empty())
	assert.False(t, wanted.Empty())
}

// Every block a matcher finds a wording in is held under that wording, whatever
// its case and its characters, and one that holds none of them is not kept.
func TestSource_HoldsWhatAMatcherFinds(t *testing.T) {
	texts := []string{
		"Send the web hook now", "THE WEB HOOK", "webhooks", "Le CAFÉ est là", "Le cafe\u0301", "ΟΔΟΣ", "cla\u017fs name", "300 \u212aelvin", "ǅ and ǆ",
		`Say "hello" \ bye`, "a <b> & c", "first\nsecond", "Costs (from) $5.00 [net] + tax?", "Nothing to report", "bad \xff byte", "", "web_hook", "2 web",
		"ια", "α\u0345web hook", "web\u0345", "web hook2", "-web-", "网络 web 钩子", "web,hook", "web\u00a0hook",
		"東京 で会う", "網", "ภาษาไทย กับ อังกฤษ", "İstanbul ve istanbul", "ISTANBUL, ısı", "STRASSE, Straße, STRAẞE", "AI, or an ai", "50% off a_b", "CAFE\u0301",
	}
	words := []string{
		"web hook", " WEB hooks ", "café", "οδος", "οδοσ", "class", "kelvin", "Ǆ", `"hello"`, `\`, "<b>", "first\nsecond", "(from)", "$5.00", "[net] + tax?",
		"\ufffd", "report", "web", "hook", "web_hook", "2", "Ια", "网络", "-web", "name", "b", "+",
		"東京", "網", "ภาษาไทย", "İstanbul", "istanbul", "ısı", "straße", "strasse", "ai", "50%", "a_b", "cafe\u0301",
	}
	source := NewSource(Wanted{Words: words})
	kept := map[string]bool{}
	for i, text := range texts {
		before := source.Len()
		source.Add(Block{Path: "a.md", Key: strconv.Itoa(i), Text: text})
		kept[text] = source.Len() > before
	}
	for _, w := range words {
		for _, caseSensitive := range []bool{false, true} {
			re := FormMatcher([]string{w}, caseSensitive)
			held := slices.Collect(source.holding([]string{w}))
			found := false
			for i, text := range texts {
				if re.MatchString(text) {
					found = true
					assert.True(t, slices.ContainsFunc(held, func(b Block) bool { return b.Key == strconv.Itoa(i) }), "%q writes %q", text, w)
				}
			}
			assert.True(t, found || caseSensitive || w == " WEB hooks " || w == "+", "a text for %q", w)
			assert.Less(t, len(held), 14, "%q", w)
		}
	}
	for _, text := range []string{"", "webhooks"} {
		assert.False(t, kept[text], "%q", text)
	}
}

// The blocks that write any of some wordings come once each, in reading order.
func TestSource_HoldingInReadingOrder(t *testing.T) {
	var blocks []Block
	for i, text := range []string{"sign on", "sign in", "sign in or sign on, sign in", "sign", "Sign On"} {
		blocks = append(blocks, Block{Path: "a.md", Key: strconv.Itoa(i), Text: text})
	}
	source := SourceOf(Wanted{Words: []string{"sign in", "sign on", "Sign on"}}, blocks)
	require.Equal(t, 4, source.Len())
	var keys []string
	for b := range source.holding([]string{"sign in", "sign on", "Sign On"}) {
		keys = append(keys, b.Key)
	}
	assert.Equal(t, []string{"0", "1", "2", "4"}, keys)
	assert.Empty(t, slices.Collect(source.holding([]string{"log in"})))
	assert.Empty(t, slices.Collect(source.inFile("a.md")), "a file no suggestion was seen in is not read whole")
}

// A Source read for more than a question asks answers it as one read for the
// question alone, and one read for less is no answer to it.
func TestWanted_CoversWhatWasReadFor(t *testing.T) {
	had := Wanted{Files: []string{"a.md"}, Words: []string{"Straße", "sign in"}}
	for _, tc := range []struct {
		asked Wanted
		want  bool
	}{
		{Wanted{}, true},
		{Wanted{Words: []string{"sign in"}}, true},
		{had, true},
		{Wanted{Files: []string{"b.md"}}, false},
		{Wanted{Words: []string{"Sign in"}}, false},
		{Wanted{Words: []string{"STRASSE"}}, false},
		{Wanted{Words: []string{"straße", "sign in"}}, false},
	} {
		assert.Equal(t, tc.want, had.Covers(tc.asked), "%v", tc.asked)
		both := had.With(tc.asked)
		assert.True(t, both.Covers(had) && both.Covers(tc.asked), "%v", tc.asked)
		assert.Equal(t, both, both.With(had), "nothing is asked for twice")
	}

	blocks := []Block{{Path: "a.md", Text: "First"}, {Path: "b.md", Text: "Please sign in."}, {Path: "b.md", Text: "Die Straße"}, {Path: "c.md", Text: "Nothing"}}
	asked := Wanted{Words: []string{"sign in"}}
	alone, more := SourceOf(asked, blocks), SourceOf(had, blocks)
	assert.Equal(t, slices.Collect(alone.holding(asked.Words)), slices.Collect(more.holding(asked.Words)))
	assert.Less(t, alone.Size(), more.Size())
	assert.Less(t, more.Size(), SourceOf(had, slices.Concat(blocks, blocks)).Size())
}

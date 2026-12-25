package redaction_test

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/redaction/redactiontest"
)

func formsPolicy(t *testing.T, rules ...redaction.Rule) *redaction.Policy {
	t.Helper()
	if len(rules) == 0 {
		rules = redactiontest.Rules()
	}
	det, err := redaction.NewRuleDetector(rules)
	require.NoError(t, err)
	return &redaction.Policy{Detector: det, Locale: "en"}
}

// payload is a JSON object that holds text, with the characters of HTML escaped
// or as they are.
func payload(t *testing.T, text string, escaped bool) string {
	t.Helper()
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(escaped)
	require.NoError(t, enc.Encode(map[string]string{"text": text}))
	return out.String()
}

// A request shows no name in any form, and what the model copies is restored as
// the project writes it.
func TestEgress_FindsAValueInEveryWrittenForm(t *testing.T) {
	restore := func(entry *redaction.SecretAnnotation, answer string) string {
		var values []redaction.RedactedValue
		for _, v := range entry.Values {
			values = append(values, v)
		}
		out, _, _ := redaction.RestorePlan([]model.Run{model.TextR(answer)}, nil, values)
		return model.RunsText(out)
	}
	for _, f := range redactiontest.Forms {
		t.Run(f.Name, func(t *testing.T) {
			require.True(t, redactiontest.Shows(f.Sentence()))
			for _, in := range []string{f.Sentence(), payload(t, f.Sentence(), true), payload(t, f.Sentence(), false)} {
				entry := &redaction.SecretAnnotation{Policy: formsPolicy(t)}
				e := redaction.NewEgress(entry.Policy, entry)
				got, err := e.Redact(t.Context(), []string{in})
				require.NoError(t, err)
				assert.False(t, redactiontest.Shows(got[0]), "%q", got[0])
				assert.Contains(t, got[0], "[REDACTED:Person]")
				answer := got[0]
				if in != f.Sentence() {
					var read struct{ Text string }
					require.NoError(t, json.Unmarshal([]byte(answer), &read), answer)
					answer = read.Text
				}
				assert.Equal(t, f.Sentence(), restore(entry, answer))
				held, err := e.Holds(t.Context(), in)
				require.NoError(t, err)
				assert.True(t, held, "a file that writes it so is refused")
			}
		})
	}
}

// A request keeps a longer word that begins or ends as a name found only as words
// of its own.
func TestEgress_LeavesALongerWord(t *testing.T) {
	for _, f := range redactiontest.Longer {
		t.Run(f.Name, func(t *testing.T) {
			e := redaction.NewEgress(formsPolicy(t))
			texts := []string{f.Sentence(), payload(t, f.Sentence(), true)}
			got, err := e.Redact(t.Context(), slices.Clone(texts))
			require.NoError(t, err)
			assert.Equal(t, texts, got)
		})
	}
}

// A name a request holds is looked for in its longer words as well, the ones the
// first look left included, and the text still goes out.
func TestEgress_WithholdsAKnownNameInALongerWord(t *testing.T) {
	entry := &redaction.SecretAnnotation{Policy: formsPolicy(t, redaction.Rule{Term: "Quimby", Category: "person", Flags: []string{redaction.FlagWholeWord}})}
	got, err := redaction.NewEgress(entry.Policy, entry).Redact(t.Context(), []string{"The Quimbys of Quimby", "Quimbyton"})
	require.NoError(t, err)
	assert.Equal(t, []string{"The [REDACTED:Person]s of [REDACTED:Person]", "[REDACTED:Person]ton"}, got)
	require.Len(t, entry.Values, 1)
}

// A payload can hold a text that is JSON itself.
func TestEgress_FindsAValueInJSONInsideJSON(t *testing.T) {
	inner := payload(t, "See Jane\u00a0Quimby and\nR&amp;Quimby", true)
	inner = strings.ReplaceAll(inner, "\u00a0", `\u00a0`)
	entry := &redaction.SecretAnnotation{Policy: formsPolicy(t)}
	got, err := redaction.NewEgress(entry.Policy, entry).Redact(t.Context(), []string{payload(t, inner, true)})
	require.NoError(t, err)
	assert.False(t, redactiontest.Shows(got[0]), got[0])
	var read struct{ Text string }
	require.NoError(t, json.Unmarshal([]byte(got[0]), &read))
	require.True(t, json.Valid([]byte(read.Text)), read.Text)
	require.Len(t, entry.Values, 2)
	for _, v := range entry.Values {
		assert.Contains(t, inner, v.Original, "kept as the inner JSON writes it")
	}
}

// JSON writes a character outside the first plane as two escapes.
func TestEgress_FindsAValueWrittenAsASurrogatePair(t *testing.T) {
	entry := &redaction.SecretAnnotation{Policy: formsPolicy(t)}
	got, err := redaction.NewEgress(entry.Policy, entry).Redact(t.Context(), []string{`{"text":"See \ud842\udfb7 Quimby"}`})
	require.NoError(t, err)
	assert.Equal(t, []string{`{"text":"See [REDACTED:Person]"}`}, got)
	for _, v := range entry.Values {
		assert.Equal(t, "𠮷 Quimby", v.Original)
	}
}

// A code between two words can be a line break or a no-break space, and one
// inside a word splits it.
func TestDetectRuns_ReadsAcrossCodes(t *testing.T) {
	code := func(data string) model.Run {
		return model.Run{Ph: &model.PlaceholderRun{ID: "1", Type: "code:html", Data: data}}
	}
	det := formsPolicy(t).Detector
	for name, runs := range map[string][]model.Run{
		"between two words": {model.TextR("See Jane"), code("&nbsp;"), model.TextR("Quimby today")},
		"in a word":         {model.TextR("See Jane Quim"), code("&shy;"), model.TextR("by today")},
		"a pair":            {model.TextR("See Jane"), {PcOpen: &model.PcOpenRun{ID: "1"}}, {PcClose: &model.PcCloseRun{ID: "1"}}, model.TextR("Quimby today")},
		"after a space":     {model.TextR("See Jane "), code("<br>"), model.TextR("\nQuimby today")},
	} {
		t.Run(name, func(t *testing.T) {
			ms, err := redaction.DetectRuns(t.Context(), det, runs, "en")
			require.NoError(t, err)
			require.Len(t, ms, 1)
			out, records, _ := redaction.Redact(runs, ms, redaction.RedactOptions{})
			require.Len(t, records, 2, "a piece on each side of the code")
			assert.False(t, redactiontest.Shows(redaction.TextOf(out)))
			back, _ := redaction.Restore(out, func(token string) (string, bool) {
				for _, r := range records {
					if r.Token == token {
						return r.Original, true
					}
				}
				return "", false
			})
			assert.True(t, redaction.SameText(runs, back), "%v", back)
		})
	}
	withheld := model.Run{Ph: &model.PlaceholderRun{ID: "rdx1", Type: redaction.PlaceholderType("org"), Disp: "[REDACTED:Org]"}}
	ms, err := redaction.DetectRuns(t.Context(), det, []model.Run{model.TextR("Jane"), withheld, model.TextR("Quimby")}, "en")
	require.NoError(t, err)
	assert.Empty(t, ms, "the text on the two sides of a token is no one value")
}

func TestLocate(t *testing.T) {
	runs := []model.Run{model.TextR("See Jane\nQuimby and Jane"), {Ph: &model.PlaceholderRun{ID: "1", Data: "<br>"}}, model.TextR("Doe")}
	for value, want := range map[string]string{"Jane Quimby": "Jane\nQuimby", "Jane Doe": "JaneDoe", "Jane Roe": "", "": "", " ": ""} {
		start, end, ok := redaction.Locate(runs, value)
		assert.Equal(t, want != "", ok, value)
		assert.Equal(t, want, redaction.TextOf(runs)[start:end])
	}
}

func TestRuleDetector_WhatATermMeans(t *testing.T) {
	for name, tc := range map[string]struct {
		rule redaction.Rule
		in   string
		want []string
	}{
		"white space of any kind":          {redaction.Rule{Term: "Jane Doe"}, "Jane\n\n  Doe, Jane Doe", []string{"Jane\n\n  Doe", "Jane Doe"}},
		"white space in the term":          {redaction.Rule{Term: "Jane \n Doe"}, "Jane Doe", []string{"Jane Doe"}},
		"words joined":                     {redaction.Rule{Term: "Jane Doe"}, "JaneDoe", nil},
		"an accent is a letter":            {redaction.Rule{Term: "Rene"}, "Rene\u0301 and Rene", []string{"Rene"}},
		"a whole word":                     {redaction.Rule{Term: "Ann", Flags: []string{"wholeword"}}, "Announce, JoAnn, Ann's, Ann", []string{"Ann", "Ann"}},
		"a whole word after a part of one": {redaction.Rule{Term: "an an", Flags: []string{"wholeword"}}, "van an an", []string{"an an"}},
		"a whole word with an accent":      {redaction.Rule{Term: "Åsé", Flags: []string{"wholeword"}}, "Åsés, Åsé kom", []string{"Åsé"}},
		"a whole word in Hindi":            {redaction.Rule{Term: "राम", Flags: []string{"wholeword"}}, "रामायण और राम", []string{"राम"}},
		"the end of a sign":                {redaction.Rule{Term: "M", Flags: []string{"wholeword"}}, "a ™", nil},
		"the beginning of a sign":          {redaction.Rule{Term: "T", Flags: []string{"wholeword"}}, "™ a", nil},
		"any case":                         {redaction.Rule{Term: "Jane Doe", Flags: []string{"ignorecase"}}, "JANE\u00a0DOE", []string{"JANE\u00a0DOE"}},
		"any case, with accents":           {redaction.Rule{Term: "Åsé Straße", Flags: []string{"ignorecase"}}, "ÅSÉ STRASSE, åsé strasse", []string{"ÅSÉ STRASSE", "åsé strasse"}},
		"one case":                         {redaction.Rule{Term: "Jane Doe"}, "JANE DOE", nil},
		"a pattern keeps its white space":  {redaction.Rule{Pattern: "Jane Doe"}, "Jane\nDoe, Jane Doe", []string{"Jane Doe"}},
		"a pattern for white space":        {redaction.Rule{Pattern: `Jane\s+Doe`}, "Jane\nDoe", []string{"Jane\nDoe"}},
		"a pattern and a soft hyphen":      {redaction.Rule{Pattern: `PRJ-\d+`}, "PRJ-1\u00ad23", []string{"PRJ-1\u00ad23"}},
		"a pattern in two parts":           {redaction.Rule{Pattern: "Zoe\u0308 [A-Z]"}, "Zoë Q, Zoe\u0308 R", []string{"Zoë Q", "Zoe\u0308 R"}},
		"a pattern in one part":            {redaction.Rule{Pattern: "Zoë [A-Z]"}, "Zoë Q, Zoe\u0308 R", []string{"Zoë Q", "Zoe\u0308 R"}},
	} {
		t.Run(name, func(t *testing.T) {
			tc.rule.Category = "person"
			ms, err := formsPolicy(t, tc.rule).Detector.Detect(t.Context(), tc.in, "en")
			require.NoError(t, err)
			var got []string
			for _, m := range ms {
				assert.Equal(t, tc.in[m.Start:m.End], m.Original)
				got = append(got, m.Original)
			}
			assert.Equal(t, tc.want, got)
		})
	}
	for _, blank := range []string{" ", "\u200b", "\u00a0\u00ad"} {
		_, err := redaction.NewRuleDetector([]redaction.Rule{{Term: blank, Category: "person"}})
		assert.ErrorContains(t, err, "the term has no character a reader sees")
	}
}

// A mark beside white space ends a sentence, so the words on its two sides are
// no name.
func TestEgress_ReadsNoValueAcrossASentence(t *testing.T) {
	e := redaction.NewEgress(formsPolicy(t, redaction.Rule{Term: "Project Go", Category: "product", Flags: []string{"ignorecase"}}))
	for text, want := range map[string]bool{
		"Open the project. Go to Settings": false, "Open the project - go on": false,
		"See /project-go/": true, "See project.go": true, "<b>Project</b>-<i>Go</i>": true,
	} {
		held, err := e.Holds(t.Context(), text)
		require.NoError(t, err)
		assert.Equal(t, want, held, text)
	}
}

// A short value an entity step found is no part of a longer word, and a sign or
// a character that shows nothing ends a word.
func TestFoundValues_AShortValueIsAWordOfItsOwn(t *testing.T) {
	found := &redaction.FoundValues{}
	found.Add("Ann", "person")
	for text, want := range map[string]int{
		"Ann": 1, "Ann™": 1, "Ann²": 1, "Ann\u200bBell": 1, "Bell\u2060Ann": 1, "Ann\ufe0fBell": 1, "Ann's": 1,
		"Annette": 0, "An\u00adnette": 0, "JoAnn": 0, "Ann2": 0, "Anné": 0, "Ann\u0308": 0,
	} {
		ms, err := found.Detect(t.Context(), text, "en")
		require.NoError(t, err)
		assert.Len(t, ms, want, "%q", text)
	}
}

// Where a name stands as a word of its own is the place, and a place in another
// case comes last.
func TestLocateNear(t *testing.T) {
	for name, tc := range map[string]struct {
		text, value string
		start, end  int
		want        string
		at          int
	}{
		"where it says":        {"Ann and Ann", "Ann", 8, 11, "Ann", 8},
		"counted in letters":   {"Zoë and Ann", "Ann", 8, 11, "Ann", 9},
		"a wrong place":        {"Annette met Ann", "Ann", 3, 6, "Ann", 12},
		"outside the text":     {"Annette met Ann", "Ann", 40, 43, "Ann", 12},
		"in a longer word":     {"Annette left", "Ann", 5, 8, "Ann", 0},
		"in another case":      {"ACME CORP and more", "Acme Corp", 0, 4, "ACME CORP", 0},
		"as a reference":       {"See AT&amp;T today", "AT&T", 0, 0, "AT&amp;T", 4},
		"with formatting":      {"See Jane **Doe** today", "Jane Doe", 0, 0, "Jane **Doe", 4},
		"in an address":        {"See /jane%20doe today", "jane doe", 0, 0, "jane%20doe", 5},
		"nowhere":              {"See the owner today", "Jane Doe", 0, 3, "", 0},
		"nothing to look for":  {"See the owner today", " ", 40, 41, "", 0},
		"before the beginning": {"Ann", "Ann", -1, 2, "Ann", 0},
	} {
		t.Run(name, func(t *testing.T) {
			start, end, ok := redaction.LocateNear([]model.Run{model.TextR(tc.text)}, tc.value, tc.start, tc.end)
			require.Equal(t, tc.want != "", ok)
			assert.Equal(t, tc.want, tc.text[start:end])
			assert.Equal(t, tc.at, start)
		})
	}
}

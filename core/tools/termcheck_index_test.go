package tools

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
)

// withAndWithoutIndex checks a pair under rules twice, with the index of the rules
// and without one, requires the same answer to every question the term check
// answers, and returns the uses it found.
func withAndWithoutIndex(t *testing.T, indexed *TermCheckConfig, source, target []model.Run) []TermUse {
	t.Helper()
	require.NotNil(t, indexed.Indexes)
	plain := *indexed
	plain.Indexes = nil

	var uses []TermUse
	for _, r := range termReadings(source, target) {
		want := TermCheckUses(&plain, r.source.Text, r.target.Text)
		require.Equal(t, want, TermCheckUses(indexed, r.source.Text, r.target.Text), "source %q, target %q", r.source.Text, r.target.Text)
		uses = append(uses, want...)
	}
	wantErrs, wantWarns := TermCheckRunViolations(&plain, source, target)
	errs, warns := TermCheckRunViolations(indexed, source, target)
	require.Equal(t, wantErrs, errs)
	require.Equal(t, wantWarns, warns)
	require.Equal(t, TermCheckRunMissed(&plain, source, target), TermCheckRunMissed(indexed, source, target))
	require.Equal(t, TermCheckOverlays(&plain, source, target), TermCheckOverlays(indexed, source, target))
	return uses
}

func indexedConfig(rules []profile.TermRule, from, to model.LocaleID) *TermCheckConfig {
	return &TermCheckConfig{TermRules: rules, SourceLocale: from, TargetLocale: to, Indexes: &TermRuleIndexes{}}
}

func TestTermCheckIndex_FindsWhatTheCheckFindsWithoutIt(t *testing.T) {
	yes := true
	text := func(s string) []model.Run { return []model.Run{model.TextR(s)} }
	rule := func(term, replacement string, forms ...string) profile.TermRule {
		return profile.TermRule{Term: term, Replacement: replacement, Forms: forms}
	}
	keep := func(term string) profile.TermRule { return profile.TermRule{Term: term, DoNotTranslate: true} }
	for _, tc := range []struct {
		name           string
		from, to       model.LocaleID
		rules          []profile.TermRule
		source, target []model.Run
		// used are the terms the source uses, by their position, and missed those
		// of them the target does not render.
		used, missed []int
	}{
		{"an English inflection", "en", "nb", []profile.TermRule{rule("vessel", "fartøy"), rule("berth", "kai")},
			text("Two vessels wait"), text("To båter venter"), []int{0}, []int{0}},
		{"a declared form", "nb", "en", []profile.TermRule{rule("varsel", "alert", "varsler")},
			text("Lese varsler"), text("Read notices"), []int{0}, []int{0}},
		{"an English inflection beside the declared forms", "en", "nb", []profile.TermRule{rule("berth", "kai", "berthes"), {Term: "vessel", Replacement: "fartøy", Forms: []string{"vesseles"}, Exact: true}},
			text("Two vessels in two berths"), text("To båter"), []int{0}, []int{0}},
		{"a form the rule does not declare", "nb", "en", []profile.TermRule{rule("varsel", "alert")},
			text("Lese varsler"), text("Read notices"), nil, nil},
		{"another letter case", "en", "nb", []profile.TermRule{rule("Content Memory", "innholdsminne"), {Term: "Go", Replacement: "Go-språket", CaseSensitive: &yes}},
			text("A CONTENT memory to go"), text("Et minne"), []int{0}, []int{0}},
		{"the term's own letter case", "en", "nb", []profile.TermRule{{Term: "Go", Replacement: "Go-språket", CaseSensitive: &yes}},
			text("Written in Go"), text("Skrevet i Go-språket"), []int{0}, nil},
		{"a term to keep", "en", "nb", []profile.TermRule{keep("Bowrain"), rule("server", "tjener")},
			text("The Bowrain server"), text("Regnbue-tjeneren"), []int{0, 1}, []int{0}},
		{"a term to keep inside inline code", "en", "nb", []profile.TermRule{keep("kapi"), rule("check", "sjekk")},
			text("Run `kapi check` now"), text("Kjør den nå"), []int{0}, []int{0}},
		{"the longer of two overlapping terms", "en", "nb", []profile.TermRule{rule("berth", "kai"), rule("berth plan", "kaiplan"), rule("plan", "opplegg")},
			text("Open the berth plan"), text("Åpne kaiplanen"), []int{1}, nil},
		{"two terms that overlap without one containing the other", "en", "nb", []profile.TermRule{rule("content memory", "innholdsminne"), rule("memory store", "minnelager")},
			text("The content memory store"), text("Innholdsminne"), []int{0, 1}, []int{1}},
		{"several words across a line break", "en", "nb", []profile.TermRule{rule("content memory", "innholdsminne")},
			text("Fill the content\n   memory"), text("Fyll minnet"), []int{0}, []int{0}},
		{"several words with inline codes between them", "en", "nb", []profile.TermRule{rule("content memory", "innholdsminne")},
			[]model.Run{model.TextR("Fill the content "), model.PcOpenR(model.PcOpenRun{ID: "1", Type: "fmt:bold"}), model.TextR("memory"), model.PcCloseR(model.PcCloseRun{ID: "1"})},
			text("Fyll minnet"), []int{0}, []int{0}},
		{"an apostrophe", "en", "nb", []profile.TermRule{rule("driver's licence", "førerkort"), rule("can't", "kan ikke")},
			text("A driver's licence can't expire"), text("Et førerkort utløper"), []int{0, 1}, []int{1}},
		{"a hyphen", "en", "nb", []profile.TermRule{rule("check-in", "innsjekk"), rule("check", "sjekk")},
			text("Open the check-in"), text("Åpne sjekken"), []int{0}, []int{0}},
		{"a term that begins or ends with no letter", "en", "nb", []profile.TermRule{rule(".NET", "dotnet"), rule("C++", "C pluss pluss")},
			text("Written in C++ and .NET"), text("Skrevet i dotnet"), []int{0, 1}, []int{1}},
		{"Japanese, without spaces", "ja", "en", []profile.TermRule{rule("メモリ", "memory"), rule("翻訳", "translation"), rule("用語", "term")},
			text("新しい翻訳メモリを使う"), text("Use the new memory"), []int{0, 1}, []int{1}},
		{"Thai, without spaces", "th", "en", []profile.TermRule{rule("ภาษา", "language"), rule("เอกสาร", "document")},
			text("เลือกภาษาไทย"), text("Choose Thai"), []int{0}, []int{0}},
		{"a target without spaces", "en", "ja", []profile.TermRule{rule("memory", "メモリ"), rule("term", "用語")},
			text("Terms in the memory"), text("新しいメモリを使う"), []int{0, 1}, []int{1}},
		{"a rule without a term", "en", "nb", []profile.TermRule{rule("", "ingenting"), rule("  ", "ingenting", "berth"), rule("berth", "kai")},
			text("The berth"), text("Plassen"), []int{2}, []int{2}},
		{"two rules with the same form", "nb", "en", []profile.TermRule{rule("varsel", "alert", "varsler"), rule("varsle", "notify", "varsler")},
			text("Han varsler"), text("He will notify"), []int{0, 1}, []int{0}},
		{"a rendering inside a longer word of the target", "en", "nb", []profile.TermRule{rule("berth", "kai")},
			text("The berth"), text("Havnekaien"), []int{0}, nil},
		{"a form of the rendering in the target", "en", "nb", []profile.TermRule{{Term: "alert", Replacement: "varsel", ReplacementForms: []string{"varsler"}}},
			text("Read alerts"), text("Lese varsler"), []int{0}, nil},
		{"the source term in the target alone", "en", "nb", []profile.TermRule{rule("berth", "kai")},
			text("The place"), text("En berth"), nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var used, missed []int
			for _, use := range withAndWithoutIndex(t, indexedConfig(tc.rules, tc.from, tc.to), tc.source, tc.target) {
				used = append(used, use.Index)
				if !use.Satisfied {
					missed = append(missed, use.Index)
				}
			}
			assert.Equal(t, tc.used, used)
			assert.Equal(t, tc.missed, missed)
		})
	}
}

// termPieces are what the generated texts and terms are joined from, by
// termJoints: words with their forms and letter cases, scripts without spaces,
// characters whose lower case has another length, placeholders, inline code and
// bytes that are no valid UTF-8.
var termPieces = []string{
	"use", "Use", "uses", "used", "content", "Content", "memory", "Memory", "memories", "berth", "berths", "plan", "check", "check-in",
	"driver's", "driver’s", "l'eau", "can't", "løsning", "Løsningen", "ÜBER", "über", "Straße", "STRASSE", "İstanbul", "istanbul",
	"C++", "C", ".NET", "NET", "mooring_id", "mooring", "_", "3", "3D", "{count}", "count", "`kapi check`", "kapi", "--check", "&amp;", "<b>",
	"日本", "日本語", "の", "メモリ", "翻訳メモリ", "ไทย", "ภาษา", "ภาษาไทย", "한국어", "Привет", "\xff", "\xe6\x97",
}

var termJoints = []string{" ", " ", " ", " ", "\n", "\n  ", "\u00a0", "-", "'", ", ", ".", "", ""}

func generatedPhrase(rnd *rand.Rand, most int) string {
	var b strings.Builder
	for n := 1 + rnd.IntN(most); n > 0; n-- {
		b.WriteString(termPieces[rnd.IntN(len(termPieces))])
		if n > 1 {
			b.WriteString(termJoints[rnd.IntN(len(termJoints))])
		}
	}
	return b.String()
}

func generatedRule(rnd *rand.Rand) profile.TermRule {
	r := profile.TermRule{Term: generatedPhrase(rnd, 2), Advisory: rnd.IntN(5) == 0}
	if rnd.IntN(20) == 0 {
		r.Term = []string{"", " "}[rnd.IntN(2)]
	}
	if rnd.IntN(3) == 0 {
		r.Forms = []string{generatedPhrase(rnd, 2), generatedPhrase(rnd, 1)}
	}
	if rnd.IntN(4) == 0 {
		cased := rnd.IntN(2) == 0
		r.CaseSensitive = &cased
	}
	switch rnd.IntN(5) {
	case 0:
		r.DoNotTranslate = true
	case 1: // a term that only takes part in the longest match
	default:
		r.Replacement = generatedPhrase(rnd, 1)
	}
	return r
}

func TestTermCheckIndex_GeneratedTextsAndRules(t *testing.T) {
	rnd := rand.New(rand.NewPCG(5610, 5425))
	languages := []model.LocaleID{"en", "en-GB", "nb", "ja", "th"}
	used, rendered, kept := 0, 0, 0
	var shared TermRuleIndexes
	for range 300 {
		rules := make([]profile.TermRule, 40)
		for i := range rules {
			rules[i] = generatedRule(rnd)
		}
		rules[11] = rules[10]
		cfg := &TermCheckConfig{
			TermRules: rules, SourceLocale: languages[rnd.IntN(len(languages))], TargetLocale: "de",
			CaseSensitive: rnd.IntN(6) == 0, Indexes: &shared,
		}
		for range 15 {
			// The words of the target come from the same pieces, so some hold a rendering.
			source := []model.Run{model.TextR(generatedPhrase(rnd, 6)), model.PhR(model.PlaceholderRun{ID: "1", Type: "jsx:var", Equiv: "count"}), model.TextR(generatedPhrase(rnd, 6))}
			target := []model.Run{model.TextR(generatedPhrase(rnd, 12))}
			for _, use := range withAndWithoutIndex(t, cfg, source, target) {
				used++
				if use.Satisfied {
					rendered++
				}
				if use.Rule.DoNotTranslate {
					kept++
				}
			}
		}
	}
	assert.Greater(t, used, 5_000, "the sources use the terms")
	assert.Greater(t, rendered, 500, "some targets hold a rendering")
	assert.Greater(t, used-rendered, 500, "and others hold none")
	assert.Greater(t, kept, 500, "some of the terms are to be kept")
}

// A config whose rules change after its index was built finds what a new config
// finds.
func TestTermCheckIndex_ARuleChangedInPlaceIsNotMissed(t *testing.T) {
	source, target := "Lese varsler om kaien", "Read notices"
	for name, change := range map[string]func(*TermCheckConfig){
		"a form is added":     func(c *TermCheckConfig) { c.TermRules[0].Forms = []string{"varsler"} },
		"a form is replaced":  func(c *TermCheckConfig) { c.TermRules[1].Forms[0] = "kaien" },
		"the term is changed": func(c *TermCheckConfig) { c.TermRules[0].Term = "varsler" },
		"a rule is added": func(c *TermCheckConfig) {
			c.TermRules = append(c.TermRules, profile.TermRule{Term: "varsler", Replacement: "alerts"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := indexedConfig([]profile.TermRule{{Term: "varsel", Replacement: "alert"}, {Term: "kai", Replacement: "quay", Forms: []string{"kaiene"}}}, "nb", "en")
			require.Empty(t, TermCheckUses(cfg, source, target))
			change(cfg)
			assert.Len(t, TermCheckUses(cfg, source, target), 1)
		})
	}

	// The source language determines whether inflections are looked for.
	cfg := indexedConfig([]profile.TermRule{{Term: "berth", Replacement: "kai"}}, "nb", "de")
	require.Empty(t, TermCheckUses(cfg, "Two berths", "Zwei"))
	cfg.SourceLocale = "en"
	assert.Len(t, TermCheckUses(cfg, "Two berths", "Zwei"), 1)

	// The index holds nothing of the do-not-translate marking, which is read from
	// the rules as they are.
	cfg = indexedConfig([]profile.TermRule{{Term: "kapi", Replacement: "Kapi"}}, "en", "de")
	require.Empty(t, TermCheckUses(cfg, "Run `kapi check`", "Los"))
	cfg.TermRules[0].DoNotTranslate = true
	assert.Len(t, TermCheckUses(cfg, "Run `kapi check`", "Los"), 1)
}

// The files and languages of a run have configs of their own. Those with the
// same terms share one index, whatever the rules require of the translation.
func TestTermRuleIndexes_OneForEachSetOfTerms(t *testing.T) {
	var indexes TermRuleIndexes
	uses := func(source, target model.LocaleID, rules ...profile.TermRule) []TermUse {
		return TermCheckUses(&TermCheckConfig{TermRules: rules, SourceLocale: source, TargetLocale: target, Indexes: &indexes}, "Two berths at the quay", "")
	}
	assert.Len(t, uses("en", "nb", profile.TermRule{Term: "berth", Replacement: "kai"}), 1)
	assert.Len(t, uses("en", "de", profile.TermRule{Term: "berth", Replacement: "Liegeplatz"}), 1)
	assert.Len(t, indexes.built, 1)
	assert.Len(t, uses("en", "nb", profile.TermRule{Term: "berth", Replacement: "kai"}, profile.TermRule{Term: "quay", Replacement: "brygge"}), 2)
	assert.Empty(t, uses("nb", "en", profile.TermRule{Term: "berth", Replacement: "kai"}))
	assert.Empty(t, uses("en", "nb"))
	assert.Len(t, indexes.built, 3)
}

// The tool looks only for the terms that can occur in a text, also under rules it
// is given after it was made, as a flow's step is.
func TestTermCheckTool_IndexesItsRules(t *testing.T) {
	cfg := &TermCheckConfig{SourceLocale: "en", TargetLocale: "nb"}
	tl := NewTermCheckTool(cfg)
	cfg.TermRules = []profile.TermRule{{Term: "berth", Replacement: "kai"}, {Term: "vessel", Replacement: "fartøy"}}
	for _, source := range []string{"Two vessels", "One vessel"} {
		b := model.NewBlock("b", source)
		b.SetTargetText("nb", "Båt")
		_, err := findingsVia(tl, func(*model.Block) []check.Finding { return nil })(b)
		require.NoError(t, err)
		assert.Equal(t, "false", b.Properties[PropTermCheckPassed])
	}
	require.Len(t, cfg.Indexes.built, 1)
	assert.Equal(t, []int{1}, cfg.Indexes.possible(cfg, check.PrepareText("Two vessels"), nil))
	assert.Empty(t, cfg.Indexes.possible(cfg, check.PrepareText("Nothing here"), nil))
}

package profile

import (
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// profileWith is a voice file carrying forbidden and competitor word rules.
func profileWith(forbidden, competitor []TermRule) *VoiceProfile {
	rules := append([]TermRule(nil), forbidden...)
	for _, r := range competitor {
		r.Competitor = true
		rules = append(rules, r)
	}
	return (&VoiceProfile{}).Carry("test", rules)
}

// A placeholder's name is not a use of a term, and a hit beside one still
// indexes the caller's text.
func TestMatchTermRules_PlaceholderNamesAreNotHits(t *testing.T) {
	sets := CarriedRuleSets(profileWith([]TermRule{{Term: "vessel", Replacement: "ship"}}, nil))

	assert.Empty(t, MatchTermRulesInText(sets, "{vessel} is alongside until {until}."))

	text := "The {vessel} name and the vessel itself"
	hits := MatchTermRulesInText(sets, text)
	require.Len(t, hits, 1)
	assert.Equal(t, strings.LastIndex(text, "vessel"), hits[0].Start)
	assert.Equal(t, "vessel", text[hits[0].Start:hits[0].End])
}

func TestMatchCarriedTerms(t *testing.T) {
	tests := []struct {
		name      string
		profile   *VoiceProfile
		text      string
		wantTerms []string // matched terms in order
		wantFails []bool   // parallel to wantTerms
		wantKind  []VocabKind
	}{
		{
			name:      "forbidden term defaults to major",
			profile:   profileWith([]TermRule{{Term: "utilize", Replacement: "use"}}, nil),
			text:      "Please utilize the dashboard",
			wantTerms: []string{"utilize"},
			wantFails: []bool{true},
			wantKind:  []VocabKind{VocabForbidden},
		},
		{
			name:      "competitor term defaults to critical",
			profile:   profileWith(nil, []TermRule{{Term: "Globex"}}),
			text:      "Unlike Globex, we ship faithfully",
			wantTerms: []string{"Globex"},
			wantFails: []bool{true},
			wantKind:  []VocabKind{VocabCompetitor},
		},
		{
			name:      "rule severity overrides the default",
			profile:   profileWith([]TermRule{{Term: "synergy", Advisory: true}}, nil),
			text:      "We love synergy here",
			wantTerms: []string{"synergy"},
			wantFails: []bool{false},
			wantKind:  []VocabKind{VocabForbidden},
		},
		{
			name:      "whole-word: Go does not match inside going",
			profile:   profileWith([]TermRule{{Term: "Go"}}, nil),
			text:      "We are going home",
			wantTerms: nil,
		},
		{
			name:      "case-insensitive match",
			profile:   profileWith([]TermRule{{Term: "utilize"}}, nil),
			text:      "Utilize it now",
			wantTerms: []string{"utilize"},
			wantFails: []bool{true},
			wantKind:  []VocabKind{VocabForbidden},
		},
		{
			name:      "multiple occurrences each report",
			profile:   profileWith([]TermRule{{Term: "utilize"}}, nil),
			text:      "utilize and utilize again",
			wantTerms: []string{"utilize", "utilize"},
			wantFails: []bool{true, true},
			wantKind:  []VocabKind{VocabForbidden, VocabForbidden},
		},
		{
			name:      "a name to keep is no word to avoid",
			profile:   profileWith([]TermRule{{Term: "kapi", Forms: []string{"kapis"}, DoNotTranslate: true}, {Term: "utilize"}}, nil),
			text:      "Utilize kapi, or two kapis",
			wantTerms: []string{"utilize"},
			wantFails: []bool{true},
			wantKind:  []VocabKind{VocabForbidden},
		},
		{
			name:      "do-not-translate with another word to write stays a word to avoid",
			profile:   profileWith([]TermRule{{Term: "Acmecloud", Replacement: "Acme Cloud", DoNotTranslate: true}}, nil),
			text:      "Sign in to Acmecloud",
			wantTerms: []string{"Acmecloud"},
			wantFails: []bool{true},
			wantKind:  []VocabKind{VocabForbidden},
		},
		{
			name:      "a competitor's name stays a word to avoid with the marking",
			profile:   profileWith(nil, []TermRule{{Term: "Globex", DoNotTranslate: true}}),
			text:      "Unlike Globex",
			wantTerms: []string{"Globex"},
			wantFails: []bool{true},
			wantKind:  []VocabKind{VocabCompetitor},
		},
		{
			name:      "nil profile yields no hits",
			profile:   nil,
			text:      "anything",
			wantTerms: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hits := MatchCarriedTerms(tt.profile, tt.text)
			if len(hits) != len(tt.wantTerms) {
				t.Fatalf("got %d hits, want %d: %+v", len(hits), len(tt.wantTerms), hits)
			}
			for i, h := range hits {
				if h.Term != tt.wantTerms[i] {
					t.Errorf("hit %d: term = %q, want %q", i, h.Term, tt.wantTerms[i])
				}
				if h.Fails != tt.wantFails[i] {
					t.Errorf("hit %d: fails = %v, want %v", i, h.Fails, tt.wantFails[i])
				}
				if h.Kind != tt.wantKind[i] {
					t.Errorf("hit %d: kind = %v, want %v", i, h.Kind, tt.wantKind[i])
				}
				// The byte range must point back at a non-empty span of the text.
				if h.Start < 0 || h.End > len(tt.text) || h.Start >= h.End {
					t.Errorf("hit %d: bad range [%d,%d) for text len %d", i, h.Start, h.End, len(tt.text))
				}
			}
		})
	}
}

func TestMatchVocabulary_ContainmentSuppression(t *testing.T) {
	tests := []struct {
		name      string
		profile   *VoiceProfile
		text      string
		wantTerms []string
	}{
		{"replacement containing the term suppresses the inner hit",
			profileWith([]TermRule{{Term: "cart", Replacement: "shopping cart"}}, nil),
			"Add it to your shopping cart", nil},
		{"bare term with no surrounding replacement still fires",
			profileWith([]TermRule{{Term: "cart", Replacement: "shopping cart"}}, nil),
			"Empty your cart now", []string{"cart"}},
		{"term inside and outside the replacement: only the bare one fires",
			profileWith([]TermRule{{Term: "cart", Replacement: "shopping cart"}}, nil),
			"Your cart becomes a shopping cart", []string{"cart"}},
		{"multiple rules suppress only inside their own replacement",
			profileWith([]TermRule{
				{Term: "cart", Replacement: "shopping cart"},
				{Term: "bin", Replacement: "recycle bin"},
			}, nil),
			"the cart and the recycle bin", []string{"cart"}},
		{"replacement not containing the term does not suppress",
			profileWith([]TermRule{{Term: "utilize", Replacement: "use"}}, nil),
			"please utilize use", []string{"utilize"}},
		{"competitor rule with containing replacement is suppressed inside it",
			profileWith(nil, []TermRule{{Term: "widget", Replacement: "super widget"}}),
			"our super widget ships", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hits := MatchCarriedTerms(tt.profile, tt.text)
			if len(hits) != len(tt.wantTerms) {
				t.Fatalf("got %d hits, want %d: %+v", len(hits), len(tt.wantTerms), hits)
			}
			for i, h := range hits {
				if h.Term != tt.wantTerms[i] {
					t.Errorf("hit %d: term = %q, want %q", i, h.Term, tt.wantTerms[i])
				}
			}
		})
	}
}

func TestMatchVocabulary_PropagatesConceptID(t *testing.T) {
	profile := profileWith(
		[]TermRule{{Term: "utilize", Replacement: "use", ConceptID: "concept-use"}},
		[]TermRule{{Term: "Globex", ConceptID: "concept-globex"}},
	)
	hits := MatchCarriedTerms(profile, "Please utilize unlike Globex")
	if len(hits) != 2 {
		t.Fatalf("got %d hits, want 2: %+v", len(hits), hits)
	}
	byTerm := map[string]VocabHit{}
	for _, h := range hits {
		byTerm[h.Term] = h
	}
	if got := byTerm["utilize"].ConceptID; got != "concept-use" {
		t.Errorf("forbidden hit ConceptID = %q, want %q", got, "concept-use")
	}
	if got := byTerm["Globex"].ConceptID; got != "concept-globex" {
		t.Errorf("competitor hit ConceptID = %q, want %q", got, "concept-globex")
	}

	// A concept-less rule (standalone profile) yields an empty ConceptID.
	standalone := MatchCarriedTerms(profileWith([]TermRule{{Term: "utilize"}}, nil), "utilize it")
	if len(standalone) != 1 {
		t.Fatalf("got %d hits, want 1", len(standalone))
	}
	if standalone[0].ConceptID != "" {
		t.Errorf("standalone hit ConceptID = %q, want empty", standalone[0].ConceptID)
	}
}

func TestHitsToFindings(t *testing.T) {
	text := "Please utilize the Globex dashboard"
	runs := []model.Run{{Text: &model.TextRun{Text: text}}}
	profile := profileWith(
		[]TermRule{{Term: "utilize", Replacement: "use", Note: "prefer plain words", ConceptID: "c-use"}},
		[]TermRule{{Term: "Globex"}},
	)

	findings := HitsToFindings(MatchCarriedTerms(profile, text), text, runs)
	if len(findings) != 2 {
		t.Fatalf("got %d findings, want 2: %+v", len(findings), findings)
	}

	// Forbidden hit: note-bearing message, structured replacement + concept link,
	// and a run-anchored position computed from the byte range.
	f := findings[0]
	if f.OriginalText != "utilize" {
		t.Errorf("original text = %q, want %q", f.OriginalText, "utilize")
	}
	if want := `Forbidden term "utilize" found: prefer plain words`; f.Message != want {
		t.Errorf("message = %q, want %q", f.Message, want)
	}
	if want := `Use "use" instead`; f.Suggestion != want {
		t.Errorf("suggestion = %q, want %q", f.Suggestion, want)
	}
	if f.Metadata["replacement"] != "use" {
		t.Errorf("replacement metadata = %q, want %q", f.Metadata["replacement"], "use")
	}
	if f.Metadata["concept_id"] != "c-use" {
		t.Errorf("concept_id metadata = %q, want %q", f.Metadata["concept_id"], "c-use")
	}
	if f.Position.Start.Run != 0 || f.Position.Start.Offset != 7 || f.Position.End.Offset != 14 {
		t.Errorf("position = %+v, want run 0 [7,14)", f.Position)
	}

	// Competitor hit: the rule that fired is named, and the keys for what the
	// rule does not declare are simply absent.
	comp := findings[1]
	if want := `Competitor term "Globex" found`; comp.Message != want {
		t.Errorf("competitor message = %q, want %q", comp.Message, want)
	}
	if comp.Metadata["term"] != "Globex" {
		t.Errorf("term metadata = %q, want %q", comp.Metadata["term"], "Globex")
	}
	if _, ok := comp.Metadata["replacement"]; ok {
		t.Errorf("replacement-less competitor carries a replacement: %+v", comp.Metadata)
	}
	if _, ok := comp.Metadata["concept_id"]; ok {
		t.Errorf("concept-less competitor carries a concept: %+v", comp.Metadata)
	}

	// No hits → nil findings.
	if got := HitsToFindings(nil, text, runs); got != nil {
		t.Errorf("HitsToFindings(nil hits) = %+v, want nil", got)
	}

	// Nil runs (the run-less /check + MCP path): the position is left zero but the
	// message and concept metadata still flow through.
	noRuns := HitsToFindings(MatchCarriedTerms(profile, text), text, nil)
	if len(noRuns) != 2 {
		t.Fatalf("got %d findings without runs, want 2", len(noRuns))
	}
	if !noRuns[0].Position.IsEmpty() {
		t.Errorf("nil runs should yield a zero position, got %+v", noRuns[0].Position)
	}
	if noRuns[0].Metadata["concept_id"] != "c-use" {
		t.Errorf("concept_id must survive a run-less mapping, got %q", noRuns[0].Metadata["concept_id"])
	}
}

func TestTermRuleMatchesCase(t *testing.T) {
	cases := []struct {
		name string
		rule TermRule
		want bool
	}{
		{"a capitalised preferred form is a name", TermRule{Term: "QuickCast", Replacement: "Quickcast"}, true},
		{"a lower-case preferred form folds", TermRule{Term: "utilize", Replacement: "use"}, false},
		{"a rule about capitalisation alone", TermRule{Term: "Ripgrep", Replacement: "ripgrep"}, true},
		{"a rule with no preferred form folds", TermRule{Term: "Globex"}, false},
		{"the field overrides a capitalised preferred form", TermRule{Term: "QuickCast", Replacement: "Quickcast", CaseSensitive: new(false)}, false},
		{"the field overrides a lower-case preferred form", TermRule{Term: "Utilize", Replacement: "use", CaseSensitive: new(true)}, true},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, c.rule.MatchesCase(), c.name)
	}
}

// A name rule matches in its own casing: "write Quickcast, not QuickCast"
// fires on QuickCast and leaves a lower-case URL slug and the preferred form
// alone.
func TestMatchTermRules_NameRuleIsCaseSensitive(t *testing.T) {
	sets := []TermRuleSet{{Rules: []TermRule{{Term: "QuickCast", Forms: []string{"Quick Cast"}, Replacement: "Quickcast"}}}}
	text := "Open QuickCast at example.com/quickcast, or Quick Cast, or Quickcast."
	hits := MatchTermRulesInText(sets, text)
	var got []string
	for _, h := range hits {
		got = append(got, text[h.Start:h.End])
	}
	assert.Equal(t, []string{"QuickCast", "Quick Cast"}, got)
	for _, h := range hits {
		assert.True(t, h.Fails, "an established rule fails unless advisory")
	}
}

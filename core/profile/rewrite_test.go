package profile

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
)

func TestRewriteTermRules(t *testing.T) {
	tests := []struct {
		name        string
		profile     *VoiceProfile
		text        string
		wantText    string
		wantChanges []RewriteChange
		wantSkipped []RewriteSkip
	}{
		{
			name:     "nil profile leaves the text alone",
			profile:  nil,
			text:     "Leverage it",
			wantText: "Leverage it",
		},
		{
			name: "rules without a replacement are reported, the text is unchanged",
			profile: profileWith([]TermRule{
				{Term: "utilize"},
				{Term: "leverage"},
				{Term: "cutting-edge"},
			}, nil),
			text:     "Leverage our cutting-edge workspace to utilize your content.",
			wantText: "Leverage our cutting-edge workspace to utilize your content.",
			wantSkipped: []RewriteSkip{
				{Term: "utilize", List: "forbidden", Fails: true, Matched: []string{"utilize"}, Count: 1, Reason: RewriteSkipNoReplacement},
				{Term: "leverage", List: "forbidden", Fails: true, Matched: []string{"Leverage"}, Count: 1, Reason: RewriteSkipNoReplacement},
				{Term: "cutting-edge", List: "forbidden", Fails: true, Matched: []string{"cutting-edge"}, Count: 1, Reason: RewriteSkipNoReplacement},
			},
		},
		{
			name: "a mixed profile substitutes what it can and reports the rest",
			profile: profileWith(
				[]TermRule{
					{Term: "utilize", Replacement: "use"},
					{Term: "leverage", Advisory: true, Note: "say what the reader does"},
				},
				[]TermRule{{Term: "Globex"}},
			),
			text:     "Leverage Globex to utilize your content. Utilize it well.",
			wantText: "Leverage Globex to use your content. Use it well.",
			wantChanges: []RewriteChange{
				{Term: "utilize", Replacement: "use", List: "forbidden", Count: 2},
			},
			wantSkipped: []RewriteSkip{
				{Term: "leverage", List: "forbidden", Note: "say what the reader does", Matched: []string{"Leverage"}, Count: 1, Reason: RewriteSkipNoReplacement},
				{Term: "Globex", List: "competitor", Fails: true, Matched: []string{"Globex"}, Count: 1, Reason: RewriteSkipNoReplacement},
			},
		},
		{
			name:     "whole words only: use inside user is untouched",
			profile:  profileWith([]TermRule{{Term: "use", Replacement: "apply"}}, nil),
			text:     "The user can use it",
			wantText: "The user can apply it",
			wantChanges: []RewriteChange{
				{Term: "use", Replacement: "apply", List: "forbidden", Count: 1},
			},
		},
		{
			name: "a declared inflected form is reported with the bare replacement, never substituted",
			profile: profileWith([]TermRule{
				{Term: "utilize", Replacement: "use", Forms: []string{"utilizes", "utilizing", "utilized"}},
			}, nil),
			text:     "We are utilizing what they utilized; utilize it.",
			wantText: "We are utilizing what they utilized; use it.",
			wantChanges: []RewriteChange{
				{Term: "utilize", Replacement: "use", List: "forbidden", Count: 1},
			},
			wantSkipped: []RewriteSkip{
				{Term: "utilize", List: "forbidden", Fails: true, Replacement: "use", Matched: []string{"utilizing", "utilized"}, Count: 2, Reason: RewriteSkipInflectedForm},
			},
		},
		{
			name: "a prose-scoped rule leaves code spans alone and says where it applies",
			profile: profileWith([]TermRule{
				{Term: "daemon", Advisory: true, Scope: ScopeProse},
			}, nil),
			text:     "The daemon starts with `daemon --start`.",
			wantText: "The daemon starts with `daemon --start`.",
			wantSkipped: []RewriteSkip{
				{Term: "daemon", List: "forbidden", Scope: ScopeProse, Matched: []string{"daemon"}, Count: 1, Reason: RewriteSkipNoReplacement},
			},
		},
		{
			name: "a case-sensitive rule substitutes only its own casing",
			profile: profileWith([]TermRule{
				{Term: "Ripgrep", Replacement: "ripgrep", CaseSensitive: new(true)},
			}, nil),
			text:     "Ripgrep is fast; ripgrep stays lowercase.",
			wantText: "ripgrep is fast; ripgrep stays lowercase.",
			wantChanges: []RewriteChange{
				{Term: "Ripgrep", Replacement: "ripgrep", List: "forbidden", Count: 1},
			},
		},
		{
			name: "a hit inside replaced text is neither substituted nor reported",
			profile: profileWith([]TermRule{
				{Term: "cutting-edge", Replacement: "current"},
				{Term: "edge", Advisory: true},
			}, nil),
			text:     "A cutting-edge edge case.",
			wantText: "A current edge case.",
			wantChanges: []RewriteChange{
				{Term: "cutting-edge", Replacement: "current", List: "forbidden", Count: 1},
			},
			wantSkipped: []RewriteSkip{
				{Term: "edge", List: "forbidden", Matched: []string{"edge"}, Count: 1, Reason: RewriteSkipNoReplacement},
			},
		},
		{
			name:     "a concept-backed rule carries its concept through",
			profile:  profileWith([]TermRule{{Term: "workspace", ConceptID: "c-42"}}, nil),
			text:     "Open the workspace.",
			wantText: "Open the workspace.",
			wantSkipped: []RewriteSkip{
				{Term: "workspace", List: "forbidden", Fails: true, ConceptID: "c-42", Matched: []string{"workspace"}, Count: 1, Reason: RewriteSkipNoReplacement},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RewriteTermRules(CarriedRuleSets(tt.profile), tt.text, "en")
			assert.Equal(t, tt.wantText, got.Text)
			assert.Equal(t, tt.wantChanges, got.Changes)
			assert.Equal(t, tt.wantSkipped, got.Skipped)
		})
	}
}

// TestRewriteVocabulary_AgreesWithCheck pins the property the report exists
// for: every hit the vocabulary check raises is either substituted or
// reported, so the counts a caller sees add up to what `voice check` finds.
func TestRewriteVocabulary_AgreesWithCheck(t *testing.T) {
	p := profileWith(
		[]TermRule{
			{Term: "utilize", Replacement: "use", Forms: []string{"utilizing"}},
			{Term: "leverage"},
		},
		[]TermRule{{Term: "Globex"}},
	)
	text := "Leverage Globex; utilize and keep utilizing. Leverage again."
	hits := MatchCarriedTerms(p, text)
	require.NotEmpty(t, hits)

	got := RewriteTermRules(CarriedRuleSets(p), text, "en")
	total := 0
	for _, c := range got.Changes {
		total += c.Count
	}
	for _, s := range got.Skipped {
		total += s.Count
	}
	assert.Equal(t, len(hits), total, "changes + skipped must account for every hit")

	skippedTotal := 0
	for _, s := range got.Skipped {
		skippedTotal += s.Count
	}
	assert.Len(t, MatchCarriedTerms(p, got.Text), skippedTotal,
		"what the check still finds in the rewritten text is exactly what was reported skipped")
}

// The rewrite reads text as written (MatchTermRulesInText): a term beside a
// written reference is substituted and the reference kept, and a reference
// spells nothing, so "caf&eacute;" holds no "café" and "R&amp;D" no "R&D".
func TestRewriteTermRulesBesideCharacterReferences(t *testing.T) {
	rules := append([]TermRuleSet{{Rules: []TermRule{{Term: "R&D", Replacement: "research"}}}}, referenceRules...)
	cases := []struct {
		text string
		want string
	}{
		{"utilize&amp;more", "use&amp;more"},
		{"word&nbsp;next", "word&nbsp;following"},
		{"&amp;utilize&nbsp;", "&amp;use&nbsp;"},
		{"caf&eacute;", "caf&eacute;"},
		{"R&amp;D", "R&amp;D"},
	}
	for _, tc := range cases {
		t.Run(tc.text, func(t *testing.T) {
			got := RewriteTermRules(rules, tc.text, "en")
			assert.Equal(t, tc.want, got.Text)
			assert.Empty(t, got.Skipped)
			assert.Len(t, MatchTermRulesInText(rules, tc.text), len(got.Changes))
		})
	}
	assert.Empty(t, MatchTermRulesInText(rules, "R&amp;D"), "a written reference spells nothing")
}

// A hit the runs form marks Spelled is never substituted: it is reported
// under Skipped with the page's spelling.
func TestRewriteHitsSkipsSpelled(t *testing.T) {
	runs := []model.Run{model.TextR("the caf"), entity("1", "&eacute;"), model.TextR(" and utilize")}
	text := model.RunsText(runs)
	got := rewriteHits(text, MatchTermRulesInRuns(referenceRules, text, runs), "en")
	assert.Equal(t, "the caf and use", got.Text)
	assert.Equal(t, []RewriteSkip{{
		Term: "café", List: "forbidden", Fails: true, Replacement: "coffee shop",
		Matched: []string{"café"}, Count: 1, Reason: RewriteSkipCharacterReference,
	}}, got.Skipped)
}

// The rewrite writes the replacement in the capitals of the words, as a fix
// does, and keeps the letters of an acronym's replacement and of a name.
func TestRewriteTermRules_KeepsCapitals(t *testing.T) {
	sets := []TermRuleSet{{Rules: []TermRule{
		{Term: "utilize", Replacement: "use"},
		{Term: "TM", Replacement: "content memory"},
		{Term: "translation memory", Forms: []string{"XTM"}, Replacement: "content memory"},
		{Term: "kappi", Replacement: "kapi"},
		{Term: "kapi", DoNotTranslate: true},
		{Term: "iphone app", Replacement: "iPhone app"},
	}}}
	for text, want := range map[string]string{
		"UTILIZE IT":             "USE IT",
		"Utilize it.":            "Use it.",
		"We utilize it.":         "We use it.",
		"THE TM":                 "THE content memory",
		"THE TRANSLATION MEMORY": "THE CONTENT MEMORY",
		"START KAPPI":            "START kapi",
	} {
		assert.Equal(t, want, RewriteTermRules(sets, text, "en").Text, text)
	}
}

func TestHitsToFindings_MarksAReplacementToWriteAsItIs(t *testing.T) {
	sets := []TermRuleSet{{Rules: []TermRule{
		{Term: "TM", Forms: []string{"TMs"}, Replacement: "content memory", ReplacementForms: []string{"content memories"}},
		{Term: "translation memory", Forms: []string{"MT"}, Replacement: "content memory"},
		{Term: "client", Forms: []string{"clients"}, Replacement: "guest", ReplacementForms: []string{"guests"}},
		{Term: "kappi", Replacement: "kapi"},
		{Term: "kapi", DoNotTranslate: true},
	}}}
	for text, asWritten := range map[string]bool{
		"TM": true, "TMS": true, "TRANSLATION MEMORY": false, "CLIENTS": false, "KAPPI": true,
		// Only words in capitals need the mark.
		"kappi": false, "Client": false, "tm": false,
	} {
		findings := HitsToFindings(MatchTermRulesInText(sets, text), text, nil)
		require.Len(t, findings, 1, text)
		_, got := findings[0].Metadata[check.MetaAsWritten]
		assert.Equal(t, asWritten, got, text)
	}

	// In a set whose forms are words of their own, only the acronym is one.
	other := []TermRuleSet{{OtherWords: true, Rules: []TermRule{{Term: "TM", Forms: []string{"leverage"}, Replacement: "memory"}}}}
	for text, asWritten := range map[string]bool{"TM": true, "LEVERAGE": false} {
		findings := HitsToFindings(MatchTermRulesInText(other, text), text, nil)
		require.Len(t, findings, 1, text)
		assert.Equal(t, asWritten, findings[0].Metadata[check.MetaAsWritten] != "", text)
	}
}

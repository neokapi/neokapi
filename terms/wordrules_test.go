package terms_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
)

func TestRuleDecision(t *testing.T) {
	keep := true
	tests := map[string]struct {
		rule profile.TermRule
		want terms.Decision
	}{
		"a word to avoid": {
			rule: profile.TermRule{Term: "utilize", Forms: []string{"utilizes"}, Replacement: "use", ReplacementForms: []string{"uses"}, Advisory: true, Scope: profile.ScopeProse},
			want: terms.Decision{Text: "utilize", Forms: []string{"utilizes"}, Status: model.TermForbidden, Replacement: "use", ReplacementForms: []string{"uses"}, Advisory: true, TextScope: profile.ScopeProse},
		},
		"a competitor's name": {
			rule: profile.TermRule{Term: "Globex", Competitor: true, DoNotTranslate: true},
			want: terms.Decision{Text: "Globex", Status: model.TermForbidden, Competitor: true},
		},
		"a word to use": {
			rule: profile.TermRule{Replacement: "workspace", ReplacementForms: []string{"workspaces"}},
			want: terms.Decision{Text: "workspace", Forms: []string{"workspaces"}, Status: model.TermPreferred},
		},
		"a name to keep": {
			rule: profile.TermRule{Term: " kapi ", Forms: []string{"kapi's"}, DoNotTranslate: true},
			want: terms.Decision{Text: "kapi", Forms: []string{"kapi's"}, Status: model.TermPreferred, DoNotTranslate: &keep},
		},
		"a word to avoid without its other forms": {
			rule: profile.TermRule{Term: "client", Replacement: "guest", Exact: true},
			want: terms.Decision{Text: "client", Status: model.TermForbidden, Replacement: "guest", Exact: true},
		},
		"a name to keep without its other forms": {
			rule: profile.TermRule{Term: "kapi", DoNotTranslate: true, Exact: true},
			want: terms.Decision{Text: "kapi", Status: model.TermPreferred, DoNotTranslate: &keep, Exact: true},
		},
		"do-not-translate with another word to write": {
			rule: profile.TermRule{Term: "Acmecloud", Replacement: "Acme Cloud", DoNotTranslate: true},
			want: terms.Decision{Text: "Acmecloud", Status: model.TermForbidden, Replacement: "Acme Cloud"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, ok := terms.RuleDecision(tt.rule, "en")
			assert.True(t, ok)
			tt.want.Locale = "en"
			assert.Equal(t, tt.want, got)
		})
	}
	_, ok := terms.RuleDecision(profile.TermRule{Note: "no word"}, "en")
	assert.False(t, ok)
}

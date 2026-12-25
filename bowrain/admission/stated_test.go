package admission

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/terms"
)

// ruleSays is the difference a ledger rule makes when it comes into force.
func ruleSays(t *testing.T, rule ledgerRule) Difference {
	t.Helper()
	rule.Subject.Kind = optypes.SubjectTerm
	after, err := json.Marshal(rule)
	require.NoError(t, err)
	return Difference{Key: RuleKey{Kind: RuleLedger, Project: "p", ID: "r"}, After: string(after)}
}

// termSays is the difference a term makes when it comes into force.
func termSays(t *testing.T, term standing) Difference {
	t.Helper()
	after, err := json.Marshal([]standing{term})
	require.NoError(t, err)
	return Difference{Key: RuleKey{Kind: RuleTerm, ID: "c", Locale: string(term.Locale), Text: term.Text}, After: string(after)}
}

// stated is the mark of the first difference among all of them.
func stated(t *testing.T, diffs ...Difference) bool {
	t.Helper()
	require.NoError(t, markStated(diffs, "p", "en"))
	return diffs[0].Stated
}

// Whoever read a rule read the terms that carry it out, where those say no more
// than the rule.
func TestMarkStated(t *testing.T) {
	about := func(rule profile.TermRule) ledgerRule { return ledgerRule{Subject: optypes.Subject{Term: &rule}} }
	inLanguage := func(rule ledgerRule, language model.LocaleID) ledgerRule {
		rule.Subject.Entry = &optypes.TermEntry{Locale: language}
		return rule
	}
	at := func(rule ledgerRule, scope contextop.Scope, voice string) ledgerRule {
		rule.Scope, rule.Profile = scope, voice
		return rule
	}
	puts := func(text string, status model.TermStatus, change ...func(*standing)) standing {
		term := standing{Where: where{Projects: []string{"p"}}, Text: text, Locale: "en", Status: status}
		for _, c := range change {
			c(&term)
		}
		return term
	}
	brand := map[string]string{"brand": "acme"}
	product := map[string]string{project.ProductAxis: "quay"}
	until := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	forms := func(forms ...string) func(*standing) { return func(t *standing) { t.Forms = forms } }
	place := func(voice string, at map[string]string) func(*standing) {
		return func(t *standing) { t.Profile, t.Coordinates = voice, at }
	}

	use := func(t *standing) { t.Note = terms.ReplacementNote("use") }
	approved := inLanguage(about(profile.TermRule{Replacement: "use"}), "")
	approved.Subject.Entry.Status = model.TermApproved
	avoid := about(profile.TermRule{Term: "utilise", Forms: []string{"utilize"}, Replacement: "use"})
	for _, tt := range []struct {
		name string
		rule ledgerRule
		term standing
		want bool
	}{
		{"the word to avoid", avoid, puts("utilise", model.TermForbidden, use), true},
		{"the word to avoid, without what to write", avoid, puts("utilise", model.TermForbidden), false},
		{"another form of it", avoid, puts("utilize", model.TermForbidden, use), true},
		{"the word with the other form", avoid, puts("utilise", model.TermForbidden, use, forms("Utilize")), true},
		{"the word with a form the rule does not name", avoid, puts("utilise", model.TermForbidden, use, forms("utilize", "utilising")), false},
		{"the word to write", avoid, puts("use", model.TermPreferred), true},
		{"the word to write with a form", avoid, puts("use", model.TermPreferred, forms("utilize")), false},
		{"another word", avoid, puts("apply", model.TermPreferred), false},
		{"the word to avoid as one to write", avoid, puts("utilise", model.TermPreferred), false},
		{"the word to write as one to avoid", avoid, puts("use", model.TermForbidden), false},
		{"a word to write", about(profile.TermRule{Replacement: "use"}), puts("use", model.TermPreferred), true},
		{"a word that is approved", approved, puts("use", model.TermApproved), true},
		{"a word to write, with a term that is approved", about(profile.TermRule{Replacement: "use"}), puts("use", model.TermApproved), false},
		{"a word in the language of the rule", inLanguage(about(profile.TermRule{Term: "use"}), "nb"), puts("use", model.TermForbidden, func(t *standing) { t.Locale = "nb" }), true},
		{"a word in another language", inLanguage(about(profile.TermRule{Term: "use"}), "nb"), puts("use", model.TermForbidden), false},
		{"a word in another language than the project's", about(profile.TermRule{Term: "use"}), puts("use", model.TermForbidden, func(t *standing) { t.Locale = "nb" }), false},
		{"a rule that only reports", about(profile.TermRule{Term: "use", Advisory: true}), puts("use", model.TermForbidden, func(t *standing) { t.Advisory = true }), true},
		{"a rule that fails, with a term that only reports", avoid, puts("utilise", model.TermForbidden, use, func(t *standing) { t.Advisory = true }), false},
		{"a rule for one kind of text", about(profile.TermRule{Term: "use", Scope: profile.ScopeProse}), puts("use", model.TermForbidden, func(t *standing) { t.TextScope = profile.ScopeProse }), true},
		{"a rule for one kind of text, with a term for all", about(profile.TermRule{Term: "use", Scope: profile.ScopeProse}), puts("use", model.TermForbidden), false},
		{"a rule for a time", at(avoid, contextop.Scope{ValidTo: &until}, ""), puts("utilise", model.TermForbidden, use, func(t *standing) { t.Validity = &graph.Validity{ValidTo: &until} }), true},
		{"a rule for a time, with a term for ever", at(avoid, contextop.Scope{ValidTo: &until}, ""), puts("utilise", model.TermForbidden, use), false},
		{"a rule for a brand", at(avoid, contextop.Scope{Coordinates: brand}, ""), puts("utilise", model.TermForbidden, use, place("", brand)), true},
		{"a rule for a brand, with a term for all of them", at(avoid, contextop.Scope{Coordinates: brand}, ""), puts("utilise", model.TermForbidden, use), false},
		{"a rule for a product", at(avoid, contextop.Scope{Coordinates: product}, "Quay"), puts("utilise", model.TermForbidden, use, place("Quay", product)), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, stated(t, termSays(t, tt.term), ruleSays(t, tt.rule)))
		})
	}

	t.Run("a word that had a standing", func(t *testing.T) {
		d := termSays(t, puts("utilise", model.TermForbidden, use))
		d.Before = termSays(t, puts("utilise", model.TermPreferred)).After
		assert.False(t, stated(t, d, ruleSays(t, avoid)))
	})
	t.Run("a term that goes", func(t *testing.T) {
		d := termSays(t, puts("utilise", model.TermForbidden, use))
		d.Before, d.After = d.After, ""
		assert.False(t, stated(t, d, ruleSays(t, avoid)))
	})
	t.Run("a rule that goes", func(t *testing.T) {
		rule := ruleSays(t, avoid)
		rule.Before, rule.After = rule.After, ""
		assert.False(t, stated(t, termSays(t, puts("utilise", model.TermForbidden, use)), rule))
	})
	t.Run("no rule", func(t *testing.T) {
		assert.False(t, stated(t, termSays(t, puts("utilise", model.TermForbidden, use))))
	})
	t.Run("the digest covers the mark", func(t *testing.T) {
		diffs := []Difference{termSays(t, puts("utilise", model.TermForbidden, use)), ruleSays(t, avoid)}
		before := ChangeDigest(diffs)
		require.True(t, stated(t, diffs...))
		assert.NotEqual(t, before, ChangeDigest(diffs))
	})
}

// A term says something the rule does not as soon as any of what a governed term
// holds differs, a field that a later version adds included.
func TestMarkStated_EveryFieldOfATerm(t *testing.T) {
	rule := ruleSays(t, ledgerRule{Subject: optypes.Subject{Term: &profile.TermRule{Term: "utilise"}}})
	as := standing{Where: where{Projects: []string{"p"}}, Text: "utilise", Locale: "en", Status: model.TermForbidden}
	key := termSays(t, as).Key
	require.True(t, stated(t, termSays(t, as), rule))

	other := map[reflect.Type]any{
		reflect.TypeFor[[]string]():          []string{"other"},
		reflect.TypeFor[map[string]string](): map[string]string{"brand": "other"},
		reflect.TypeFor[*graph.Validity]():   &graph.Validity{Tags: map[string]string{"market": "other"}},
	}
	var fields []string
	var each func(v reflect.Value, path string)
	each = func(v reflect.Value, path string) {
		for i := range v.NumField() {
			held, name := v.Field(i), path+v.Type().Field(i).Name
			if held.Kind() == reflect.Struct {
				each(held, name+".")
				continue
			}
			was := reflect.New(held.Type()).Elem()
			was.Set(held)
			switch different, listed := other[held.Type()]; {
			case listed:
				held.Set(reflect.ValueOf(different))
			case held.Kind() == reflect.String:
				held.SetString("other")
			case held.Kind() == reflect.Bool:
				held.SetBool(!held.Bool())
			default:
				require.Failf(t, "no other value for a field", "%s is a %s: add one to this test", name, held.Type())
			}
			d := termSays(t, as)
			d.Key = key
			assert.Falsef(t, stated(t, d, rule), "a term whose %s differs is left out", name)
			held.Set(was)
			fields = append(fields, name)
		}
	}
	each(reflect.ValueOf(&as).Elem(), "")
	assert.True(t, slices.Contains(fields, "point.Coordinates") && slices.Contains(fields, "termRule.Validity"), fields)
}

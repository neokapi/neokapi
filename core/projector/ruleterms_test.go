package projector_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// ruleSaying is a kept term rule.
func ruleSaying(rule coreprofile.TermRule) contextop.Record {
	return contextop.Record{ID: "01RULE", Kind: contextop.KindObserve, Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &rule}}
}

// change is what a change writes, by concept id: the words of each concept it
// puts, with their standing, and the concepts it removes.
func changeOf(c projector.TermsChange) (put map[string][]string, removed []string) {
	put = map[string][]string{}
	for _, concept := range c.PutConcepts {
		for _, t := range concept.Terms {
			put[concept.ID] = append(put[concept.ID], string(t.Locale)+" "+t.Text+" "+string(t.Status))
		}
	}
	return put, c.DeleteConcepts
}

func TestWithRule(t *testing.T) {
	use := termtypes.Concept{ID: "use", Terms: []termtypes.Term{{Text: "use", Locale: "en", Status: model.TermPreferred}}}
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		concepts []termtypes.Concept
		rule     contextop.Record
		language model.LocaleID
		want     map[string][]string
	}{
		{
			name: "a word to avoid", rule: ruleSaying(coreprofile.TermRule{Term: "widgetron"}),
			want: map[string][]string{"term:en:widgetron": {"en widgetron forbidden"}},
		},
		{
			name: "every form joins the concept of the word to write", concepts: []termtypes.Concept{use},
			rule: ruleSaying(coreprofile.TermRule{Term: "utilise", Forms: []string{"utilize"}, Replacement: "use"}),
			want: map[string][]string{"use": {"en use preferred", "en utilise forbidden", "en utilize forbidden"}},
		},
		{
			name: "a word to write", rule: ruleSaying(coreprofile.TermRule{Replacement: "Tidewatch"}),
			want: map[string][]string{"term:en:tidewatch": {"en Tidewatch preferred"}},
		},
		{
			name: "the words are in the project's language", language: "nb", rule: ruleSaying(coreprofile.TermRule{Term: "aktivere"}),
			want: map[string][]string{"term:nb:aktivere": {"nb aktivere forbidden"}},
		},
		{
			name: "or in the one the rule names", language: "en",
			rule: func() contextop.Record {
				r := ruleSaying(coreprofile.TermRule{Replacement: "logg på"})
				r.Subject.Entry = &optypes.TermEntry{Status: model.TermAdmitted, Locale: "nb"}
				return r
			}(),
			want: map[string][]string{"term:nb:logg-p": {"nb logg på admitted"}},
		},
		{
			name: "a word to write keeps the standing it was entered with",
			rule: func() contextop.Record {
				r := ruleSaying(coreprofile.TermRule{Replacement: "Tidewatch"})
				r.Subject.Entry = &optypes.TermEntry{Status: model.TermApproved}
				return r
			}(),
			want: map[string][]string{"term:en:tidewatch": {"en Tidewatch approved"}},
		},
		{
			name: "a form that differs only in case stays in the ledger", concepts: []termtypes.Concept{{ID: "gh", Terms: []termtypes.Term{{Text: "GitHub", Locale: "en", Status: model.TermPreferred}}}},
			rule: ruleSaying(coreprofile.TermRule{Term: "Github", Forms: []string{"Git Hub"}, Replacement: "GitHub"}),
			want: map[string][]string{"gh": {"en GitHub preferred", "en Git Hub forbidden"}},
		},
		{
			name: "what the terms say already is no change", concepts: []termtypes.Concept{{ID: "w", Terms: []termtypes.Term{{Text: "widgetron", Locale: "en", Status: model.TermForbidden}}}},
			rule: ruleSaying(coreprofile.TermRule{Term: "widgetron"}),
			want: map[string][]string{},
		},
		{name: "a rule with no word", rule: ruleSaying(coreprofile.TermRule{}), want: map[string][]string{}},
		{name: "a note", rule: contextop.Record{Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "x"}}, want: map[string][]string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.language == "" {
				tt.language = "en"
			}
			put, removed := changeOf(projector.WithRule(tt.concepts, tt.rule, tt.language, false))
			assert.Equal(t, tt.want, put)
			assert.Empty(t, removed)
		})
	}

	t.Run("the concepts it is given stay as they are", func(t *testing.T) {
		concepts := []termtypes.Concept{{ID: "u", Terms: []termtypes.Term{{Text: "use", Locale: "en", Status: model.TermPreferred}, {Text: "utilise", Locale: "en", Status: model.TermPreferred}}}}
		change := projector.WithRule(concepts, ruleSaying(coreprofile.TermRule{Term: "utilise", Replacement: "use"}), "en", false)
		require.Len(t, change.PutConcepts, 1)
		assert.Equal(t, model.TermForbidden, change.PutConcepts[0].Terms[1].Status)
		assert.Equal(t, model.TermPreferred, concepts[0].Terms[1].Status)
	})

	t.Run("a concept it opens holds where and when the rule does", func(t *testing.T) {
		r := ruleSaying(coreprofile.TermRule{Term: "widgetron", Advisory: true, Scope: coreprofile.ScopeProse})
		r.Basis.Profile = "acme"
		r.Scope = contextop.Scope{Coordinates: map[string]string{"product": "acme", "channel": "docs"}, ValidFrom: &from}
		change := projector.WithRule(nil, r, "en", false)
		require.Len(t, change.PutConcepts, 1)
		c := change.PutConcepts[0]
		assert.Equal(t, "acme", c.Profile())
		assert.Equal(t, map[string]string{"product": "acme", "channel": "docs"}, c.Coordinates())
		assert.True(t, c.Advisory)
		assert.Equal(t, coreprofile.ScopeProse, c.TextScope())
		require.NotNil(t, c.Terms[0].Validity)
		assert.Equal(t, from, *c.Terms[0].Validity.ValidFrom)

		// The same rule widened past the channel moves its concept.
		r.Scope = contextop.Scope{Coordinates: map[string]string{"product": "acme"}, ValidFrom: &from}
		assert.True(t, projector.WithRule(change.PutConcepts, r, "en", false).Empty(), "a concept keeps its point")
		moved := projector.WithRule(change.PutConcepts, r, "en", true)
		require.Len(t, moved.PutConcepts, 1)
		assert.Equal(t, map[string]string{"product": "acme"}, moved.PutConcepts[0].Coordinates())
	})
}

func TestWithoutRule(t *testing.T) {
	term := func(text string, status model.TermStatus) termtypes.Term {
		return termtypes.Term{Text: text, Locale: "en", Status: status}
	}
	tests := []struct {
		name     string
		concepts []termtypes.Concept
		rule     coreprofile.TermRule
		want     map[string][]string
		removed  []string
	}{
		{
			name: "a concept goes with its last word", concepts: []termtypes.Concept{{ID: "w", Terms: []termtypes.Term{term("widgetron", model.TermForbidden)}}},
			rule: coreprofile.TermRule{Term: "widgetron"}, want: map[string][]string{}, removed: []string{"w"},
		},
		{
			name:     "the other words of a concept stay",
			concepts: []termtypes.Concept{{ID: "u", Terms: []termtypes.Term{term("use", model.TermPreferred), term("utilise", model.TermForbidden), term("utilize", model.TermForbidden)}}},
			rule:     coreprofile.TermRule{Term: "utilise", Forms: []string{"utilize"}, Replacement: "use"},
			want:     map[string][]string{"u": {"en use preferred"}},
		},
		{
			name:     "a word that somebody has since approved stays",
			concepts: []termtypes.Concept{{ID: "u", Terms: []termtypes.Term{term("use", model.TermPreferred), term("utilise", model.TermAdmitted)}}},
			rule:     coreprofile.TermRule{Term: "utilise", Replacement: "use"}, want: map[string][]string{},
		},
		{
			name: "a word an earlier kapi recorded alone goes, however it is stored", concepts: []termtypes.Concept{{ID: "o", Terms: []termtypes.Term{term("Oversikt", model.TermPreferred)}}},
			rule: coreprofile.TermRule{Term: "Oversikt"}, want: map[string][]string{}, removed: []string{"o"},
		},
		{name: "a word the terms lack", rule: coreprofile.TermRule{Term: "widgetron"}, want: map[string][]string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			put, removed := changeOf(projector.WithoutRule(tt.concepts, ruleSaying(tt.rule), "nb", "en"))
			assert.Equal(t, tt.want, put)
			assert.Equal(t, tt.removed, removed)
		})
	}

	t.Run("a rule in a language of its own is looked for there alone", func(t *testing.T) {
		r := ruleSaying(coreprofile.TermRule{Term: "app"})
		r.Subject.Entry = &optypes.TermEntry{Locale: "nb"}
		concepts := []termtypes.Concept{{ID: "a", Terms: []termtypes.Term{term("app", model.TermForbidden)}}}
		assert.True(t, projector.WithoutRule(concepts, r, "en").Empty())
	})

	t.Run("what a rule put in, taking it out removes", func(t *testing.T) {
		held := []termtypes.Concept{{ID: "u", Terms: []termtypes.Term{term("use", model.TermPreferred)}}}
		r := ruleSaying(coreprofile.TermRule{Term: "utilise", Forms: []string{"utilize"}, Replacement: "use"})
		with := projector.WithRule(held, r, "en", false)
		without := projector.WithoutRule(with.PutConcepts, r, "en")
		put, removed := changeOf(without)
		assert.Equal(t, map[string][]string{"u": {"en use preferred"}}, put)
		assert.Empty(t, removed)
	})
}

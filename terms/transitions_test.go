package terms_test

import (
	"slices"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
	"github.com/stretchr/testify/assert"
)

func TestKnownTermStatus(t *testing.T) {
	for _, s := range []model.TermStatus{
		model.TermProposed, model.TermApproved, model.TermPreferred,
		model.TermAdmitted, model.TermDeprecated, model.TermForbidden,
	} {
		assert.True(t, terms.KnownTermStatus(s), string(s))
	}
	assert.False(t, terms.KnownTermStatus(""))
	assert.False(t, terms.KnownTermStatus("bogus"))
}

func TestValidateTransition(t *testing.T) {
	tests := []struct {
		name    string
		from    model.TermStatus
		to      model.TermStatus
		wantErr bool
	}{
		{"proposed to approved", model.TermProposed, model.TermApproved, false},
		{"approved to preferred", model.TermApproved, model.TermPreferred, false},
		{"preferred to deprecated", model.TermPreferred, model.TermDeprecated, false},
		{"approved to forbidden", model.TermApproved, model.TermForbidden, false},
		// History is the guard, not a trap: forbidden → preferred is valid,
		// it is just governed (see TestIsGovernedTransition).
		{"forbidden to preferred", model.TermForbidden, model.TermPreferred, false},
		{"no-op same to same", model.TermApproved, model.TermApproved, false},
		{"no-op forbidden to forbidden", model.TermForbidden, model.TermForbidden, false},
		{"unknown from", "bogus", model.TermApproved, true},
		{"unknown to", model.TermApproved, "bogus", true},
		{"empty from", "", model.TermApproved, true},
		{"empty to", model.TermApproved, "", true},
		{"both unknown", "x", "y", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := terms.ValidateTransition(tt.from, tt.to)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestIsGovernedTransition(t *testing.T) {
	tests := []struct {
		name string
		from model.TermStatus
		to   model.TermStatus
		want bool
	}{
		// Any transition TO forbidden or preferred is governed.
		{"approved to forbidden", model.TermApproved, model.TermForbidden, true},
		{"deprecated to forbidden", model.TermDeprecated, model.TermForbidden, true},
		{"proposed to preferred", model.TermProposed, model.TermPreferred, true},
		{"approved to preferred", model.TermApproved, model.TermPreferred, true},
		// Any transition FROM forbidden is governed.
		{"forbidden to deprecated", model.TermForbidden, model.TermDeprecated, true},
		{"forbidden to approved", model.TermForbidden, model.TermApproved, true},
		{"forbidden to preferred", model.TermForbidden, model.TermPreferred, true},
		// Ordinary curation is not governed.
		{"proposed to approved", model.TermProposed, model.TermApproved, false},
		{"approved to admitted", model.TermApproved, model.TermAdmitted, false},
		{"approved to deprecated", model.TermApproved, model.TermDeprecated, false},
		{"preferred to deprecated", model.TermPreferred, model.TermDeprecated, false},
		{"preferred to approved", model.TermPreferred, model.TermApproved, false},
		// No-op transitions are never governed.
		{"forbidden to forbidden", model.TermForbidden, model.TermForbidden, false},
		{"preferred to preferred", model.TermPreferred, model.TermPreferred, false},
		{"approved to approved", model.TermApproved, model.TermApproved, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, terms.IsGovernedTransition(tt.from, tt.to))
		})
	}
}

func TestGovernedTermRemoval(t *testing.T) {
	for _, status := range []model.TermStatus{model.TermForbidden, model.TermPreferred, model.TermApproved, ""} {
		old := []termtypes.Term{{Locale: "de", Text: "Warnung", Status: status}}
		want := status == model.TermForbidden || status == model.TermPreferred
		assert.Equal(t, want, governedEdit(old, nil), status)
		assert.False(t, governedEdit(old, old), status)
	}
}

func governedEdit(old, next []termtypes.Term) bool {
	return terms.GovernedEdit(termtypes.Concept{Terms: old}, termtypes.Concept{Terms: next}) != ""
}

func TestGovernedEdit_DoNotTranslate(t *testing.T) {
	flagged := termtypes.Concept{DoNotTranslate: true}
	assert.NotEmpty(t, terms.GovernedEdit(termtypes.Concept{}, flagged))
	assert.NotEmpty(t, terms.GovernedEdit(flagged, termtypes.Concept{}))
	assert.Empty(t, terms.GovernedEdit(flagged, termtypes.Concept{DoNotTranslate: true, Definition: "A name."}))
}

// A rule that moves is another rule: where it leaves, and where it comes to
// apply. A term that governs nothing moves as part of an ordinary edit.
func TestGovernedEdit_WhereAConceptApplies(t *testing.T) {
	acme := func(c *termtypes.Concept) { c.ScopeToPoint("", map[string]string{"brand": "acme"}) }
	reaches := map[string]struct{ one, other func(*termtypes.Concept) }{
		"one brand":              {acme, func(*termtypes.Concept) {}},
		"another brand":          {acme, func(c *termtypes.Concept) { c.ScopeToPoint("", map[string]string{"brand": "globex"}) }},
		"one channel of a brand": {acme, func(c *termtypes.Concept) { c.ScopeToPoint("", map[string]string{"brand": "acme", "channel": "docs"}) }},
		"one voice":              {func(c *termtypes.Concept) { c.ScopeToProfile("harbour") }, func(*termtypes.Concept) {}},
		"one kind of text":       {func(c *termtypes.Concept) { c.SetTextScope("prose") }, func(*termtypes.Concept) {}},
		"only a report":          {func(c *termtypes.Concept) { c.Advisory = true }, func(*termtypes.Concept) {}},
	}
	word := func(status model.TermStatus) termtypes.Concept {
		return termtypes.Concept{Terms: []termtypes.Term{{Locale: "en", Text: "utilise", Status: status}}}
	}
	rival := word(model.TermAdmitted)
	rival.Terms[0].CompetitorTerm = true
	kept := word(model.TermApproved)
	kept.DoNotTranslate = true
	for name, held := range map[string]struct {
		concept termtypes.Concept
		governs bool
	}{
		"a word to avoid":     {word(model.TermForbidden), true},
		"a word to write":     {word(model.TermPreferred), true},
		"a rival's name":      {rival, true},
		"a name that is kept": {kept, true},
		"a word in use":       {word(model.TermApproved), false},
		"no words":            {termtypes.Concept{Definition: "a rope"}, false},
	} {
		for reach, at := range reaches {
			t.Run(name+"/"+reach, func(t *testing.T) {
				one, other := held.concept, held.concept
				at.one(&one)
				at.other(&other)
				assert.Equal(t, held.governs, terms.GovernedEdit(one, other) != "")
				assert.Equal(t, held.governs, terms.GovernedEdit(other, one) != "", "and back")
				assert.Empty(t, terms.GovernedEdit(one, one))
			})
		}
	}
}

// The other forms of a word to avoid, of a rival's name and of a name that is
// kept are held to the rule like the word itself. Those of any other term only
// help to find it.
func TestGovernedEdit_TheFormsOfATerm(t *testing.T) {
	word := func(status model.TermStatus) termtypes.Concept {
		return termtypes.Concept{Terms: []termtypes.Term{{Locale: "en", Text: "utilise", Status: status}, {Locale: "en", Text: "use", Status: model.TermApproved}}}
	}
	rival := word(model.TermAdmitted)
	rival.Terms[0].CompetitorTerm = true
	kept := word(model.TermApproved)
	kept.DoNotTranslate = true
	edits := map[string]struct {
		old, new []string
		differs  bool
	}{
		"one added":        {nil, []string{"utilised"}, true},
		"one more":         {[]string{"utilised"}, []string{"utilised", "utilising"}, true},
		"one changed":      {[]string{"utilised"}, []string{"utilising"}, true},
		"one removed":      {[]string{"utilised", "utilising"}, []string{"utilised"}, true},
		"all removed":      {[]string{"utilised"}, nil, true},
		"the same":         {[]string{"utilised"}, []string{"utilised"}, false},
		"another order":    {[]string{"utilised", "utilising"}, []string{"utilising", "utilised"}, false},
		"another case":     {[]string{"utilised"}, []string{"Utilised"}, true},
		"spaces around it": {[]string{"utilised"}, []string{" utilised "}, false},
		"one said twice":   {[]string{"utilised"}, []string{"utilised", "utilised"}, false},
		"the word itself":  {nil, []string{"Utilise", " "}, false},
	}
	for name, held := range map[string]struct {
		concept termtypes.Concept
		governs bool
	}{
		"a word to avoid":     {word(model.TermForbidden), true},
		"a rival's name":      {rival, true},
		"a name that is kept": {kept, true},
		"a word to write":     {word(model.TermPreferred), false},
		"a word in use":       {word(model.TermApproved), false},
		"a word of the past":  {word(model.TermDeprecated), false},
	} {
		with := func(forms []string) termtypes.Concept {
			c := held.concept
			c.Terms = slices.Clone(c.Terms)
			c.Terms[0].Forms = forms
			return c
		}
		for edit, tt := range edits {
			t.Run(name+"/"+edit, func(t *testing.T) {
				assert.Equal(t, held.governs && tt.differs, terms.GovernedEdit(with(tt.old), with(tt.new)) != "")
				assert.Equal(t, held.governs && tt.differs, terms.GovernedEdit(with(tt.new), with(tt.old)) != "", "and back")
			})
		}
	}

	// The order of the terms is no difference, whatever they say.
	for name, c := range map[string]termtypes.Concept{
		"a word to avoid": word(model.TermForbidden), "a rival's name": rival, "a name that is kept": kept, "a word to write": word(model.TermPreferred),
	} {
		t.Run(name+"/the terms in another order", func(t *testing.T) {
			c.Terms = slices.Clone(c.Terms)
			c.Terms[0].Forms, c.Terms[1].Forms = []string{"utilised", "Utilising"}, []string{"used"}
			turned := c
			turned.Terms = slices.Clone(c.Terms)
			slices.Reverse(turned.Terms)
			assert.Empty(t, terms.GovernedEdit(c, turned))
			turned.Terms[1].Forms = []string{"utilised"}
			assert.Equal(t, name != "a word to write", terms.GovernedEdit(c, turned) != "", "and one of them with other forms")
		})
	}

	// A rule can match its words in the case they are written in, so the case of
	// the word itself is part of it too, and of a word to write.
	for name, held := range map[string]struct {
		concept termtypes.Concept
		governs bool
	}{
		"a word to avoid":     {word(model.TermForbidden), true},
		"a rival's name":      {rival, true},
		"a name that is kept": {kept, true},
		"a word to write":     {word(model.TermPreferred), true},
		"a word in use":       {word(model.TermApproved), false},
	} {
		t.Run(name+"/the case of the word", func(t *testing.T) {
			next := held.concept
			next.Terms = slices.Clone(next.Terms)
			next.Terms[0].Text = "Utilise"
			assert.Equal(t, held.governs, terms.GovernedEdit(held.concept, next) != "")
			assert.Equal(t, held.governs, terms.GovernedEdit(next, held.concept) != "", "and back")
		})
	}

	// The form of another term of the concept is that term's own.
	next := word(model.TermForbidden)
	next.Terms[1].Forms = []string{"uses"}
	assert.Empty(t, terms.GovernedEdit(word(model.TermForbidden), next))
}

// A name that is kept stays as it is in every language, so which words the
// concept holds is the rule. Without the flag they are ordinary words.
func TestGovernedCreate(t *testing.T) {
	term := termtypes.Term{Locale: "en", Text: "Backup+", Status: model.TermApproved}
	assert.False(t, terms.GovernedCreate([]termtypes.Term{term}))
	term.CompetitorTerm = true
	assert.True(t, terms.GovernedCreate([]termtypes.Term{{Locale: "en", Text: "Save"}, term}), "a rival's name")
}

func TestGovernedEdit_WhereATermApplies(t *testing.T) {
	from := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	elsewhere := from.In(time.FixedZone("CEST", 2*60*60))
	later := from.AddDate(0, 1, 0)
	plain := termtypes.Term{Locale: "de", Text: "Sichern", Status: model.TermApproved}
	with := func(edit func(*termtypes.Term)) termtypes.Term {
		term := plain
		edit(&term)
		return term
	}
	dated := with(func(t *termtypes.Term) { t.Validity = &graph.Validity{ValidFrom: &from} })
	tagged := with(func(t *termtypes.Term) { t.Validity = &graph.Validity{Tags: map[string]string{"market": "ch"}} })
	rival := with(func(t *termtypes.Term) { t.CompetitorTerm = true })
	reworded := func(t termtypes.Term) termtypes.Term { t.Text = "Speichern"; return t }

	tests := []struct {
		name     string
		old, new []termtypes.Term
		want     bool
	}{
		{"nothing changed", []termtypes.Term{dated, reworded(rival)}, []termtypes.Term{dated, reworded(rival)}, false},
		{"another order", []termtypes.Term{dated, reworded(rival)}, []termtypes.Term{reworded(rival), dated}, false},
		{"a status, a note and the case of the text", []termtypes.Term{dated}, []termtypes.Term{with(func(t *termtypes.Term) {
			t.Text, t.Status, t.Note, t.Validity = "sichern", model.TermAdmitted, "in menus", dated.Validity
		})}, false},
		{"the same instant in another time zone", []termtypes.Term{dated}, []termtypes.Term{with(func(t *termtypes.Term) {
			t.Validity = &graph.Validity{ValidFrom: &elsewhere}
		})}, false},
		{"an empty validity for none", []termtypes.Term{plain}, []termtypes.Term{with(func(t *termtypes.Term) { t.Validity = &graph.Validity{} })}, false},
		{"a new term", nil, []termtypes.Term{plain}, false},
		{"a new wording", []termtypes.Term{plain}, []termtypes.Term{reworded(plain)}, false},
		{"a term out", []termtypes.Term{dated}, nil, false},
		{"one of two that share a name", []termtypes.Term{plain, dated}, []termtypes.Term{dated}, false},

		{"another date", []termtypes.Term{dated}, []termtypes.Term{with(func(t *termtypes.Term) { t.Validity = &graph.Validity{ValidFrom: &later} })}, true},
		{"an end date", []termtypes.Term{dated}, []termtypes.Term{with(func(t *termtypes.Term) { t.Validity = &graph.Validity{ValidFrom: &from, ValidTo: &later} })}, true},
		{"the validity gone", []termtypes.Term{dated}, []termtypes.Term{plain}, true},
		{"the market gone", []termtypes.Term{tagged}, []termtypes.Term{plain}, true},
		{"a validity set", []termtypes.Term{plain}, []termtypes.Term{tagged}, true},
		{"the mark gone", []termtypes.Term{rival}, []termtypes.Term{plain}, true},
		{"a rival's name out", []termtypes.Term{plain, reworded(rival)}, []termtypes.Term{plain}, true},
		{"the mark set", []termtypes.Term{plain}, []termtypes.Term{rival}, true},
		{"a new wording that takes the validity along", []termtypes.Term{dated}, []termtypes.Term{reworded(dated)}, true},
		{"a new wording that takes the mark along", []termtypes.Term{rival}, []termtypes.Term{reworded(rival)}, true},
		{"a new term with a validity", nil, []termtypes.Term{tagged}, true},
		{"the validity moved to another term", []termtypes.Term{dated, reworded(plain)}, []termtypes.Term{plain, reworded(dated)}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, governedEdit(tt.old, tt.new))
		})
	}
}

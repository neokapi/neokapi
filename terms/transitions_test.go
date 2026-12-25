package terms_test

import (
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

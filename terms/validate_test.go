package terms_test

import (
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
	"github.com/stretchr/testify/assert"
)

func TestValidateConcepts(t *testing.T) {
	concepts := []termtypes.Concept{
		{ID: "alert", Terms: []termtypes.Term{
			{Text: "alert", Locale: "en", Status: model.TermPreferred},
			{Text: "varsel", Locale: "nb-NO", Status: model.TermPreferred},
			{Text: "Alarm", Locale: "de", Status: model.TermPreferred, Forms: []string{"Alarme"}},
			{Text: "警报", Locale: "zh-Hans", Status: model.TermPreferred},
			{Text: "alarm", Locale: "nb", Status: model.TermDeprecated},
		}},
		{ID: "kapi", DoNotTranslate: true, Terms: []termtypes.Term{
			{Text: "kapi", Locale: "en"},
			{Text: "kapi", Locale: "nb"},
		}},
		{ID: "berth", Terms: []termtypes.Term{
			{Text: "berth", Locale: "en", Status: "retired"},
			{Text: "kaiplass", Locale: "nb", Forms: []string{"kaiplasser", "Varsel"}},
		}},
		{ID: "berth", Terms: []termtypes.Term{{Text: "quay", Locale: "en"}}},
		{Terms: []termtypes.Term{{Text: "orphan", Locale: "en"}}},
		{ID: "broken", Terms: []termtypes.Term{
			{Text: " ", Locale: "nb"},
			{Text: "nowhere"},
		}},
	}

	type finding struct {
		concept, term string
		warning       bool
	}
	var got []finding
	for _, p := range terms.ValidateConcepts(concepts, "en-US") {
		got = append(got, finding{p.ConceptID, p.Term, p.Warning})
	}
	assert.Equal(t, []finding{
		{"alert", "varsel", true},
		{"berth", "berth", false},
		{"berth", "kaiplass", true},
		{"berth", "", false},
		{"", "", false},
		{"broken", " ", false},
		{"broken", "nowhere", false},
	}, got)

	messages := map[finding]string{}
	for _, p := range terms.ValidateConcepts(concepts, "en") {
		messages[finding{p.ConceptID, p.Term, p.Warning}] = p.Message
	}
	assert.Contains(t, messages[finding{"alert", "varsel", true}], "no forms declared in nb")
	assert.Contains(t, messages[finding{"berth", "kaiplass", true}], `the form "Varsel" is spelled the same as the term "varsel" of concept alert`)
	assert.Contains(t, messages[finding{"berth", "berth", false}], `unknown status "retired"`)
	assert.Contains(t, messages[finding{"berth", "", false}], "used more than once")
}

// An English term gets a warning with the forms that its spelling gives, that it
// does not list and that a check does not find, in the source language too.
func TestValidateConcepts_EnglishForms(t *testing.T) {
	term := func(text string, change func(*termtypes.Term)) termtypes.Concept {
		tm := termtypes.Term{Text: text, Locale: "en-US", Status: model.TermPreferred}
		if change != nil {
			change(&tm)
		}
		return termtypes.Concept{ID: text, Terms: []termtypes.Term{tm}}
	}
	concepts := []termtypes.Concept{
		term("guest", func(tm *termtypes.Term) { tm.Forms = []string{"guests"} }),
		term("client", func(tm *termtypes.Term) { tm.Status = model.TermForbidden }),
		term("client portal", nil),
		term("company", nil),
		term("sync", nil),
		{ID: "visitor", Terms: []termtypes.Term{
			{Text: "visitor", Locale: "en-US", Status: model.TermPreferred},
			{Text: "patron", Locale: "en-US", Status: model.TermForbidden, Forms: []string{"patrons"}},
		}},
		term("utilize", func(tm *termtypes.Term) { tm.Status = model.TermDeprecated }),
		term("folder", func(tm *termtypes.Term) { tm.Exact = true }),
		term("order", nil),
		term("orders", nil),
		term("child", nil),
		term("simple", nil),
		term("Quickcast", nil),
		term("rival", func(tm *termtypes.Term) { tm.CompetitorTerm = true }),
		term("draft", func(tm *termtypes.Term) { tm.Status = model.TermProposed }),
		{ID: "kapi", DoNotTranslate: true, Terms: []termtypes.Term{{Text: "kapi", Locale: "en"}}},
		{ID: "kunde", Terms: []termtypes.Term{{Text: "kunde", Locale: "nb"}}},
	}
	got := map[string][]string{}
	for _, p := range terms.ValidateConcepts(concepts, "en") {
		if len(p.Forms) > 0 {
			assert.True(t, p.Warning)
			got[p.Term] = p.Forms
		}
	}
	assert.Equal(t, map[string][]string{
		"client":  {"clients"},
		"company": {"companies"},
		"utilize": {"utilizes", "utilized", "utilizing"},
	}, got, "a term to translate is found with its regular endings")

	var irregular []string
	for _, u := range terms.UnlistedEnglishForms(concepts) {
		if u.Term == "visitor" {
			assert.Equal(t, []string{"visitors"}, u.Forms, "a fix writes it for patrons")
			assert.Empty(t, u.Missed)
		}
		if u.Irregular {
			irregular = append(irregular, u.Term)
		}
	}
	assert.Equal(t, []string{"child"}, irregular)
	assert.Empty(t, terms.ValidateConcepts([]termtypes.Concept{term("folder", func(tm *termtypes.Term) { tm.Exact = true })}, "nb"),
		"a complete list needs no forms")
}

func TestValidateConcepts_SourceTermsNeedNoForms(t *testing.T) {
	concepts := []termtypes.Concept{{ID: "varsel", Terms: []termtypes.Term{{Text: "varsel", Locale: "nb"}}}}
	assert.Empty(t, terms.ValidateConcepts(concepts, "nb"), "a term in the source language is not a target rendering")
	assert.Len(t, terms.ValidateConcepts(concepts, "en"), 1)
}

func TestLanguageInflects(t *testing.T) {
	for loc, want := range map[model.LocaleID]bool{
		"nb-NO": true, "de": true, "en": true, "fi": true, "pt_BR": true,
		"zh-Hant": false, "ja": false, "th": false, "id": false,
		"qps": false, "qaa": false, "und": false, "": false,
	} {
		assert.Equal(t, want, terms.LanguageInflects(loc), "LanguageInflects(%q)", loc)
	}
	assert.Equal(t, "nb", terms.BaseLanguage("NB_no"))
	assert.Empty(t, terms.BaseLanguage(""))
}

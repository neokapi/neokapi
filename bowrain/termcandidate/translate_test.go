package termcandidate

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
)

func keptConcept() termtypes.Concept {
	return termtypes.Concept{
		ID:    "c1",
		Terms: []termtypes.Term{{Text: "workspace", Locale: "en", Status: model.TermPreferred}},
	}
}

// TestNeedsTranslation: a kept term with no usable term in the target
// waits for a proposal; a candidate, a do-not-translate concept and one with a
// target term do not.
func TestNeedsTranslation(t *testing.T) {
	cp := keptConcept()
	assert.True(t, NeedsTranslation(cp, "en", "nb"))
	assert.False(t, NeedsTranslation(cp, "en", "en-GB"), "the source language is not a target")

	cand := cp
	cand.Terms = []termtypes.Term{{Text: "workspace", Locale: "en", Status: model.TermProposed}}
	assert.False(t, NeedsTranslation(cand, "en", "nb"), "a candidate is not a term yet")

	dnt := cp
	dnt.DoNotTranslate = true
	assert.False(t, NeedsTranslation(dnt, "en", "nb"))

	translated := cp
	translated.Terms = append(translated.Terms, termtypes.Term{Text: "arbeidsområde", Locale: "nb", Status: model.TermPreferred})
	assert.False(t, NeedsTranslation(translated, "en", "nb"))
}

// A region does not wait for a word that its language has, and a person may still
// keep one for it.
func TestNeedsTranslation_Regions(t *testing.T) {
	term := func(loc model.LocaleID, text string, status model.TermStatus) termtypes.Term {
		return termtypes.Term{Locale: loc, Text: text, Status: status}
	}
	basket := term("en", "basket", model.TermPreferred)
	for name, x := range map[string]struct {
		terms          []termtypes.Term
		source, target model.LocaleID
		waits, lacks   bool
	}{
		"no word at all":                           {[]termtypes.Term{basket}, "en", "fr-CA", true, true},
		"a word of the language":                   {[]termtypes.Term{basket, term("fr", "panier", model.TermPreferred)}, "en", "fr-CA", false, true},
		"a word of the region":                     {[]termtypes.Term{basket, term("fr-CA", "chariot", model.TermPreferred)}, "en", "fr-CA", false, false},
		"a word of another region":                 {[]termtypes.Term{basket, term("fr-FR", "panier", model.TermPreferred)}, "en", "fr-CA", true, true},
		"a word forbidden in the region":           {[]termtypes.Term{basket, term("fr", "panier", model.TermPreferred), term("fr-CA", "panier", model.TermForbidden)}, "en", "fr-CA", true, true},
		"a proposal in the language":               {[]termtypes.Term{basket, term("fr", "panier", model.TermProposed)}, "en", "fr-CA", true, true},
		"originals in a region":                    {[]termtypes.Term{basket}, "en-US", "fr", true, true},
		"originals in a region, with a word":       {[]termtypes.Term{basket, term("fr", "panier", model.TermPreferred)}, "en-US", "fr", false, false},
		"a term for the texts of another region":   {[]termtypes.Term{term("en-GB", "basket", model.TermPreferred)}, "en-US", "fr", false, false},
		"a word in the other script":               {[]termtypes.Term{basket, term("zh", "购物篮", model.TermPreferred)}, "en", "zh-TW", true, true},
		"a word in the script, without a region":   {[]termtypes.Term{basket, term("zh-Hant", "購物籃", model.TermPreferred)}, "en", "zh-TW", false, true},
		"a translation into the source language":   {[]termtypes.Term{basket}, "en-US", "en-GB", false, false},
		"a word of the language for a region's id": {[]termtypes.Term{basket, term("fr", "panier", model.TermPreferred)}, "en", "fr", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			cp := termtypes.Concept{ID: "c", Terms: x.terms}
			assert.Equal(t, x.waits, NeedsTranslation(cp, x.source, x.target), "waits for a proposal")
			assert.Equal(t, x.lacks, LacksOwnTerm(cp, x.source, x.target), "a person may keep a word")
		})
	}
}

// Keeping a word for a region changes the terms of that region alone.
func TestKeepTranslation_LeavesTheOtherRegions(t *testing.T) {
	cp := termtypes.Concept{ID: "c", Terms: []termtypes.Term{
		{Text: "basket", Locale: "en", Status: model.TermPreferred},
		{Text: "panier", Locale: "fr", Status: model.TermPreferred},
		{Text: "chariot", Locale: "fr-FR", Status: model.TermProposed},
	}}
	was := slices.Clone(cp.Terms)
	KeepTranslation(&cp, "fr-CA", "chariot", nil)
	assert.Equal(t, append(was, termtypes.Term{Text: "chariot", Locale: "fr-CA", Status: model.TermPreferred}), cp.Terms)

	for target, want := range map[model.LocaleID]string{"fr": "panier", "fr-CA": "chariot", "fr-BE": "panier"} {
		rule, ok := terms.RuleForConcept(cp, "en", target)
		require.True(t, ok)
		assert.Equal(t, want, rule.Replacement, target)
	}
}

// TestKeepTranslation adds the term, with its forms, as the preferred term of
// the language.
func TestKeepTranslation(t *testing.T) {
	cp := keptConcept()
	KeepTranslation(&cp, "nb", " arbeidsflate ", []string{"arbeidsflater", "Arbeidsflate", "arbeidsflaten"})
	rule, ok := terms.RuleForConcept(cp, "en", "nb")
	require.True(t, ok)
	assert.Equal(t, "arbeidsflate", rule.Replacement)
	assert.Equal(t, []string{"arbeidsflater", "arbeidsflaten"}, rule.ReplacementForms)

	// Keeping a text the locale already holds promotes it, and the
	// earlier preferred term steps down.
	cp.Terms = append(cp.Terms, termtypes.Term{Text: "Arbeidsområde", Locale: "nb", Status: model.TermAdmitted, Forms: []string{"Arbeidsområder"}})
	KeepTranslation(&cp, "nb", "arbeidsområde", nil)
	require.Len(t, cp.Terms, 3)
	assert.Equal(t, model.TermAdmitted, cp.Terms[1].Status)
	assert.Equal(t, model.TermPreferred, cp.Terms[2].Status)
	assert.Equal(t, []string{"Arbeidsområder"}, cp.Terms[2].Forms, "the forms somebody gave it stay")
}

// TestExamples gathers up to the cap per term, matching inflections, and
// reports full once every term has its examples.
func TestExamples(t *testing.T) {
	e := NewExamples("en", []string{"workspace", "flow", "Workspace"}, 2)
	assert.Equal(t, []string{"workspace", "flow"}, e.Terms())
	e.Add("Open the workspace.")
	e.Add("Two workspaces share one key.")
	e.Add("Every workspace has an owner.")
	assert.False(t, e.Full())
	e.Add("A flow runs tools.")
	e.Add("Flows run in parallel.")
	assert.True(t, e.Full())
	assert.Equal(t, []string{"Open the workspace.", "Two workspaces share one key."}, e.For("Workspace"))
	assert.Len(t, e.For("flow"), 2)
	assert.Nil(t, e.For("other"))
}

func TestImportedProposalWaitsForTranslationReview(t *testing.T) {
	cp := keptConcept()
	cp.Terms = append(cp.Terms, termtypes.Term{Text: "arbeidsområde", Locale: "nb", Status: model.TermProposed})
	require.True(t, NeedsTranslation(cp, "en", "nb"))
	KeepTranslation(&cp, "nb", "arbeidsområde", nil)
	assert.False(t, NeedsTranslation(cp, "en", "nb"))
	require.Len(t, cp.Terms, 2)
	assert.Equal(t, model.TermPreferred, cp.Terms[1].Status)
}

// The revision of a proposed translation covers everything its card shows and
// everything a keep depends on: the whole concept and its terms in the two
// languages of the card. A term in a third language leaves it as it is.
//
// The changes below name every field of a concept and of a term. A new field
// belongs in the list, or among the fields left out on purpose.
func TestTranslationRevision(t *testing.T) {
	concept := func() termtypes.Concept {
		return termtypes.Concept{
			ID: "c1", Definition: "a sentence that warns", CreatedAt: time.Unix(1, 0), UpdatedAt: time.Unix(1, 0),
			Terms: []termtypes.Term{
				{Text: "alert", Locale: "en-US", Status: model.TermApproved},
				{Text: "varsel", Locale: "nb", Status: model.TermDeprecated},
				{Text: "Warnung", Locale: "de", Status: model.TermPreferred},
			},
		}
	}
	const source, own, other = 0, 1, 2
	type change struct {
		field string
		apply func(*termtypes.Concept)
	}
	of := []change{
		{"ID", func(c *termtypes.Concept) { c.ID = "c2" }},
		{"ProjectID", func(c *termtypes.Concept) { c.ProjectID = "p1" }},
		{"Domain", func(c *termtypes.Concept) { c.Domain = "legal" }},
		{"Definition", func(c *termtypes.Concept) { c.Definition = "a sound that warns" }},
		{"Source", func(c *termtypes.Concept) { c.Source = termtypes.TermSourceBrandVocabulary }},
		{"DoNotTranslate", func(c *termtypes.Concept) { c.DoNotTranslate = true }},
		{"Advisory", func(c *termtypes.Concept) { c.Advisory = true }},
		{"Properties", func(c *termtypes.Concept) { termscope.Limit(c, "p1") }},
		{"Properties", func(c *termtypes.Concept) { c.ScopeToPoint("", map[string]string{"brand": "acme"}) }},
		{"Terms", func(c *termtypes.Concept) {
			c.Terms = append(c.Terms, termtypes.Term{Text: "melding", Locale: "nb-NO", Status: model.TermAdmitted})
		}},
		{"Terms", func(c *termtypes.Concept) { c.Terms = slices.Delete(c.Terms, own, other) }},
	}
	term := []struct {
		field string
		apply func(*termtypes.Term)
	}{
		{"Text", func(x *termtypes.Term) { x.Text = "notice" }},
		{"Locale", func(x *termtypes.Term) { x.Locale += "-x-draft" }},
		{"Status", func(x *termtypes.Term) { x.Status = model.TermForbidden }},
		{"PartOfSpeech", func(x *termtypes.Term) { x.PartOfSpeech = "noun" }},
		{"Gender", func(x *termtypes.Term) { x.Gender = "neuter" }},
		{"Note", func(x *termtypes.Term) { x.Note = "in dialogs" }},
		{"Exact", func(x *termtypes.Term) { x.Exact = true }},
		{"CompetitorTerm", func(x *termtypes.Term) { x.CompetitorTerm = true }},
		{"Validity", func(x *termtypes.Term) { x.Validity = &graph.Validity{Tags: map[string]string{"market": "eu"}} }},
		{"Forms", func(x *termtypes.Term) { x.Forms = []string{"varsler"} }},
	}
	revision := func(cp termtypes.Concept) string {
		t.Helper()
		rev, err := TranslationRevision(cp, "en", "nb")
		require.NoError(t, err)
		return rev
	}
	dealt := revision(concept())

	concepts := map[string]bool{"CreatedAt": true, "UpdatedAt": true} // neither shown nor decided on
	for _, c := range of {
		cp := concept()
		c.apply(&cp)
		assert.NotEqual(t, dealt, revision(cp), c.field)
		concepts[c.field] = true
	}
	ofTerm := map[string]bool{}
	for _, c := range term {
		for _, i := range []int{source, own} {
			cp := concept()
			c.apply(&cp.Terms[i])
			assert.NotEqual(t, dealt, revision(cp), "%s of the term in %s", c.field, concept().Terms[i].Locale)
		}
		cp := concept()
		c.apply(&cp.Terms[other])
		assert.Equal(t, dealt, revision(cp), "%s of a term in a third language", c.field)
		ofTerm[c.field] = true
	}
	for typ, named := range map[reflect.Type]map[string]bool{
		reflect.TypeFor[termtypes.Concept](): concepts, reflect.TypeFor[termtypes.Term](): ofTerm,
	} {
		for _, f := range reflect.VisibleFields(typ) {
			assert.True(t, named[f.Name], "no change of %s.%s is tried", typ.Name(), f.Name)
		}
	}

	later := concept()
	later.UpdatedAt = time.Unix(9, 0)
	later.Terms = append(later.Terms, termtypes.Term{Text: "alerte", Locale: "fr", Status: model.TermPreferred})
	assert.Equal(t, dealt, revision(later))
	assert.Len(t, later.Terms, 4, "the concept it reads is left whole")
}

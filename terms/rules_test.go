package terms_test

import (
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
	"github.com/stretchr/testify/assert"
)

func TestRulesFromConcepts(t *testing.T) {
	concepts := []termtypes.Concept{
		{ID: "vessel", Terms: []termtypes.Term{
			{Text: "ship", Locale: "en-GB", Status: model.TermDeprecated},
			{Text: "vessel", Locale: "en-GB", Status: model.TermPreferred, Forms: []string{"vessels"}},
			{Text: "fartøy", Locale: "nb", Status: model.TermPreferred, Forms: []string{"fartøyet", "fartøyer"}},
			{Text: "skip", Locale: "nb", Status: model.TermAdmitted, Forms: []string{"skipet"}},
			{Text: "båt", Locale: "nb", Status: model.TermProposed},
			{Text: "farkost", Locale: "nb", Status: model.TermDeprecated},
			{Text: "pram", Locale: "nb", Status: model.TermForbidden},
		}},
		{ID: "compass", DoNotTranslate: true, Terms: []termtypes.Term{{Text: "Compass", Locale: "en-GB"}}},
		{ID: "berth", Terms: []termtypes.Term{
			{Text: "berth", Locale: "en-GB", Status: model.TermPreferred},
			{Text: "Liegeplatz", Locale: "de", Status: model.TermPreferred},
		}},
		{ID: "harbour", Terms: []termtypes.Term{{Text: "harbour", Locale: "de"}}},
	}

	assert.Equal(t, []profile.TermRule{
		{
			Term:             "vessel",
			Forms:            []string{"vessels"},
			ConceptID:        "vessel",
			Replacement:      "fartøy",
			ReplacementForms: []string{"fartøyet", "fartøyer"},
			Accepted:         []profile.Rendering{{Text: "skip", Forms: []string{"skipet"}}},
		},
		{Term: "Compass", ConceptID: "compass", DoNotTranslate: true},
	}, terms.RulesFromConcepts(concepts, "en-GB", "nb"),
		"the head term keys the rule, proposed, deprecated and forbidden terms are not renderings, and a concept with no nb term imposes nothing")

	de := terms.RulesFromConcepts(concepts, "en-GB", "de")
	assert.Len(t, de, 2)
	assert.Equal(t, "Liegeplatz", de[1].Replacement)
	assert.Nil(t, de[1].Accepted)
}

// A proposal can sort ahead of the approved term when a bundle orders
// terms by text. The check must still require the approved wording.
func TestProposedTranslationWaitsForApproval(t *testing.T) {
	c := termtypes.Concept{ID: "alert", Terms: []termtypes.Term{
		{Locale: "en", Text: "alert", Status: model.TermPreferred},
		{Locale: "nb", Text: "alarm", Status: model.TermProposed},
	}}
	assert.Len(t, c.TargetTerms("nb"), 1, "the proposal stays visible for review")
	assert.Nil(t, c.PreferredTerm("nb"))
	assert.Empty(t, c.UsableTerms("nb"))
	assert.Empty(t, terms.RulesFromConcepts([]termtypes.Concept{c}, "en", "nb"))

	for _, status := range []model.TermStatus{model.TermApproved, model.TermAdmitted, ""} {
		t.Run("fallback_"+string(status), func(t *testing.T) {
			target := termtypes.Term{Locale: "nb", Text: "varsel", Status: status}
			edited := c
			edited.Terms = append(edited.Terms, target)
			assert.Equal(t, []termtypes.Term{target}, edited.UsableTerms("NB"))
			rule, ok := terms.RuleForConcept(edited, "en", "nb")
			assert.True(t, ok)
			assert.Equal(t, "varsel", rule.Replacement)
			assert.Empty(t, rule.Accepted)
		})
	}

	c.Terms[1].Status = model.TermApproved
	rule, ok := terms.RuleForConcept(c, "en", "nb")
	assert.True(t, ok)
	assert.Equal(t, "alarm", rule.Replacement)
}

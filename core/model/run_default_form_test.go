package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A plural or select with no other form shows the first form in sorted order,
// on every call, in every projection that shows one form. Map iteration order
// differs between runs, so a projection that took whichever form came first
// gave a different answer from one call to the next.
func TestDefaultFormIsTheSameOnEveryCall(t *testing.T) {
	plural := []Run{TextR("You have "), {Plural: &PluralRun{Pivot: "n", Forms: map[PluralForm][]Run{
		PluralOne:  {TextR("one file")},
		PluralFew:  {TextR("a few files")},
		PluralMany: {TextR("many files")},
		PluralTwo:  {TextR("two files")},
	}}}}
	sel := []Run{{Select: &SelectRun{Pivot: "g", Cases: map[string][]Run{
		"male":   {TextR("he")},
		"female": {TextR("she")},
		"neuter": {TextR("it")},
	}}}}

	projections := map[string]func([]Run) string{
		"RunsText":            RunsText,
		"RunsReadText":        RunsReadText,
		"RunsDisplayText":     RunsDisplayText,
		"FlattenRuns":         FlattenRuns,
		"RunsGeneralizedText": RunsGeneralizedText,
		"RunsPlaceholderText": RunsPlaceholderText,
		"RunsEditText":        RunsEditText,
		"RunsStructuralText":  RunsStructuralText,
		"RunsHygieneText":     RunsHygieneText,
		"RenderRunsWithData":  RenderRunsWithData,
	}
	for name, project := range projections {
		t.Run(name, func(t *testing.T) {
			assert.Contains(t, project(plural), "a few files")
			assert.Contains(t, project(sel), "she")
			for range 200 {
				assert.Contains(t, project(plural), "a few files")
				assert.Contains(t, project(sel), "she")
			}
		})
	}
	assert.Equal(t, "a few files", RunsText(plural[1].Plural.DefaultForm()))
	assert.Equal(t, len("You have a few files"), runsFlatLen(plural))
}

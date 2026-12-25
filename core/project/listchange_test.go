package project

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Two people change one list. What the other did is in mine once it holds what
// was added and not what was removed, wherever my own entries stand.
func TestListChange(t *testing.T) {
	for name, tc := range map[string]struct {
		was, now, mine string
		missing        ListChange
		applied        string
	}{
		"each added one":              {was: "de", now: "de fr", mine: "de es", missing: ListChange{Added: []string{"fr"}}, applied: "de es fr"},
		"each added one, brought in":  {was: "de", now: "de fr", mine: "de fr es", applied: "de fr es"},
		"brought in before my own":    {was: "de", now: "de fr", mine: "de es fr", applied: "de es fr"},
		"both added the same":         {was: "de", now: "de fr", mine: "fr de", applied: "fr de"},
		"one removed while I added":   {was: "de fr", now: "de", mine: "de fr es", missing: ListChange{Removed: []string{"fr"}}, applied: "de es"},
		"both removed the same":       {was: "de fr", now: "de", mine: "de", applied: "de"},
		"one replaced":                {was: "de fr", now: "de nb", mine: "de fr", missing: ListChange{Added: []string{"nb"}, Removed: []string{"fr"}}, applied: "de nb"},
		"only the order":              {was: "de fr nb", now: "nb de fr", mine: "de fr nb", missing: ListChange{Order: []string{"nb", "de", "fr"}}, applied: "nb de fr"},
		"the order, with one of mine": {was: "de fr nb", now: "nb de fr", mine: "de es fr nb", missing: ListChange{Order: []string{"nb", "de", "fr"}}, applied: "nb es de fr"},
		"the order, less one I took":  {was: "de fr nb", now: "nb de fr", mine: "nb fr", applied: "nb fr"},
		"nothing":                     {was: "de fr", now: "de fr", mine: "es", applied: "es"},
		"the first entries":           {was: "", now: "de", mine: "fr", missing: ListChange{Added: []string{"de"}}, applied: "fr de"},
		"the last entry removed":      {was: "de", now: "", mine: "de fr", missing: ListChange{Removed: []string{"de"}}, applied: "fr"},
	} {
		t.Run(name, func(t *testing.T) {
			c := ListChangeOf(strings.Fields(tc.was), strings.Fields(tc.now))
			missing := c.Missing(strings.Fields(tc.mine))
			assert.Equal(t, tc.missing.Empty(), missing.Empty())
			assert.ElementsMatch(t, tc.missing.Added, missing.Added)
			assert.ElementsMatch(t, tc.missing.Removed, missing.Removed)
			assert.Equal(t, tc.missing.Order, missing.Order)

			applied := c.Apply(strings.Fields(tc.mine))
			assert.Equal(t, tc.applied, strings.Join(applied, " "))
			assert.True(t, c.Missing(applied).Empty(), "a list with the change applied misses nothing of it")
		})
	}
}

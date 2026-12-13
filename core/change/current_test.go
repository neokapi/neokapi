package change_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// A stale refusal on a plural sends every branch as it stands, so the prompt
// can show the branch the person edited and not only the one its text shows.
func TestApplyBlock_AStaleRefusalCarriesEveryBranch(t *testing.T) {
	n := model.PhR(model.PlaceholderRun{ID: "n", Type: "code:variable", Data: "{n}"})
	plural := func(one, other string) []model.Run {
		return []model.Run{{Plural: &model.PluralRun{Pivot: "count", Forms: map[model.PluralForm][]model.Run{
			model.PluralOne:   {model.TextR(one)},
			model.PluralOther: {n, model.TextR(" " + other)},
		}}}}
	}
	b := model.NewRunsBlock("b", plural("One file", "files"))
	requireApplied(t, apply(t, b, person, setRuns("nb", model.AbsentRevision, plural("Én fil", "filer"))))

	res := apply(t, b, person, setRuns("nb", model.AbsentRevision, plural("Ei fil", "filer")))
	requireRefused(t, res[0], change.CodeStale)
	cur := res[0].Current
	require.NotNil(t, cur)
	require.Len(t, cur.Structures, 1)
	assert.Equal(t, "plural", cur.Structures[0].Kind)
	assert.Equal(t, "count", cur.Structures[0].Pivot)
	assert.Equal(t, "Én fil", cur.Structures[0].Branches["one"])
	assert.Contains(t, cur.Structures[0].Branches["other"], " filer")
}

package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

func findingScore(dims ...coreprofile.Dimension) coreprofile.ComplianceScore {
	findings := make([]coreprofile.VoiceFinding, 0, len(dims))
	for _, d := range dims {
		findings = append(findings, coreprofile.VoiceFinding{Category: string(d), Fails: true})
	}
	return coreprofile.CalculateScore(findings)
}

// The averages of a tally are the averages of the scores it was made of,
// whichever way they were grouped before they were added.
func TestVoiceTally_AddsUpToTheAveragesOfItsScores(t *testing.T) {
	scores := []coreprofile.ComplianceScore{
		findingScore(),
		findingScore(coreprofile.DimensionVocabulary),
		findingScore(coreprofile.DimensionVocabulary, coreprofile.DimensionStyle),
		// More than a dimension has to lose.
		findingScore(coreprofile.DimensionTone, coreprofile.DimensionTone, coreprofile.DimensionTone,
			coreprofile.DimensionTone, coreprofile.DimensionTone, coreprofile.DimensionTone),
	}
	var all, some, rest store.VoiceTally
	overall, dims := 0, map[coreprofile.Dimension]coreprofile.DimensionScore{}
	for i, sc := range scores {
		all.Add(store.VoiceTallyOf(sc))
		if i%2 == 0 {
			some.Add(store.VoiceTallyOf(sc))
		} else {
			rest.Add(store.VoiceTallyOf(sc))
		}
		overall += sc.Overall
		for _, d := range sc.Dimensions {
			sum := dims[d.Dimension]
			sum.Score += d.Score
			sum.Penalty += d.Penalty
			sum.Issues += d.Issues
			dims[d.Dimension] = sum
		}
	}
	avg, ok := all.Average()
	require.True(t, ok)
	assert.InDelta(t, float64(overall)/float64(len(scores)), avg, 0.001)
	require.Len(t, all.Dimensions(), len(scores[0].Dimensions))
	for i, d := range all.Dimensions() {
		assert.Equal(t, scores[0].Dimensions[i].Dimension, d.Dimension, "in the order every breakdown has")
		assert.InDelta(t, float64(dims[d.Dimension].Score)/float64(len(scores)), d.Score, 0.51, "%s", d.Dimension)
		assert.InDelta(t, float64(dims[d.Dimension].Penalty)/float64(len(scores)), d.Penalty, 0.51, "%s", d.Dimension)
		assert.Equal(t, dims[d.Dimension].Issues, d.Issues, "%s", d.Dimension)
	}
	assert.Equal(t, 9, all.Issues())
	some.Add(rest)
	assert.Equal(t, all, some)
}

// Nothing scored is no average, and never a score of 0.
func TestVoiceTally_WithoutAScoreHasNoAverage(t *testing.T) {
	waiting := store.VoiceTally{Waiting: 4}
	_, ok := waiting.Average()
	assert.False(t, ok)
	assert.Nil(t, waiting.Overall())
	assert.Empty(t, waiting.Dimensions())
}

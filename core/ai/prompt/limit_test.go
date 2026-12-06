package prompt

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/constraint"
)

// TestTranslateCarriesTheLimit: a block's limit, resolved for the target
// language, reaches the model as a rule on the single path and as a field of
// its segment on the batch path, and moves the context digest.
func TestTranslateCarriesTheLimit(t *testing.T) {
	limit := constraint.Constraint{MaxChars: 20, Kind: "button", Allowance: map[string]constraint.Percent{"nb": 15}}.For("nb")
	p := Translate{SourceLocale: "en", TargetLocale: "nb"}

	turns := p.SingleWithContext("Save changes", false, Context{Limit: limit})
	assert.Contains(t, turns[0].Text, "at most 23 characters (20 + 15% for nb); element: button")
	assert.NotContains(t, turns[1].Text, "23", "the user turn stays the content alone")

	plain := p.SingleWithContext("Save changes", false, Context{})
	assert.NotContains(t, plain[0].Text, "constrained slot")

	assert.NotEmpty(t, Context{Limit: limit}.Digest())
	assert.Empty(t, Context{}.Digest())

	segs := BatchSegments([]string{"Save changes", "Cancel"})
	segs[0].Limit = SegmentLimitOf(limit)
	batch := p.Batch(segs)
	assert.Contains(t, batch[0].Text, "A segment may carry `limit`")
	var payload struct {
		Segments []BatchSegment `json:"segments"`
	}
	require.NoError(t, json.Unmarshal([]byte(batch[1].Text), &payload))
	require.NotNil(t, payload.Segments[0].Limit)
	assert.Equal(t, 23, payload.Segments[0].Limit.MaxChars)
	assert.Nil(t, payload.Segments[1].Limit)

	unlimited := p.Batch(BatchSegments([]string{"Save changes"}))
	assert.False(t, strings.Contains(unlimited[0].Text, "`limit`"))
}

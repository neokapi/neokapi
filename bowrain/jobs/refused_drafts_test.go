package jobs

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A job that refuses many drafts names the first few, each by block id and
// reason, and counts the rest: the log line stays short whatever the job size.
func TestRefusedDraftsIsBounded(t *testing.T) {
	var failed []tools.FailedDraft
	for i := range 250 {
		failed = append(failed, tools.FailedDraft{
			BlockID: fmt.Sprintf("b%d", i),
			UnitKey: fmt.Sprintf("u%d", i),
			Reason:  "the reply holds a tag the source does not have: " + strings.Repeat("x", 500),
		})
	}
	units, blocks := refusedDrafts(failed)

	require.Len(t, blocks, maxRefusedListed+1)
	assert.True(t, strings.HasPrefix(blocks[0], "b0: the reply holds a tag"))
	assert.Equal(t, "and 240 more", blocks[maxRefusedListed])
	assert.LessOrEqual(t, utf8.RuneCountInString(blocks[0]), len("b0: ")+maxRefusalRunes+1)
	assert.True(t, strings.HasPrefix(units, "u0: "))
	assert.True(t, strings.HasSuffix(units, "; and 240 more"))

	units, blocks = refusedDrafts(failed[:2])
	assert.Len(t, blocks, 2)
	assert.NotContains(t, units, "more")
}

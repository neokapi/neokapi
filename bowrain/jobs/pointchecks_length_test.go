package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
)

// TestLengthFindings holds the hosted check to the length check `kapi check`
// runs: the source at the source locale, the translation with its language's
// allowance, and a block's own format limit beside the collection's.
func TestLengthFindings(t *testing.T) {
	b := model.NewBlock("save", "Save all of your changes now")
	b.SetTargetText("nb", "Lagre alle endringene dine")
	c := constraint.Constraint{MaxChars: 20, Allowance: map[string]constraint.Percent{"nb": 15}}

	src := LengthFindings(b, PointChecks{SourceLocale: "en", TargetLocale: "en", Constraints: c})
	require.Len(t, src, 1)
	assert.Equal(t, check.CategoryMaxChars, src[0].Category)
	assert.Equal(t, "Source has 28 characters, exceeds maximum of 20", src[0].Message)

	tgt := LengthFindings(b, PointChecks{SourceLocale: "en", TargetLocale: "nb", Constraints: c})
	require.Len(t, tgt, 1)
	assert.Equal(t, "Translation (nb) has 26 characters, exceeds maximum of 23 (20 + 15% for nb)", tgt[0].Message)

	assert.Empty(t, LengthFindings(b, PointChecks{SourceLocale: "en", TargetLocale: "nb"}), "no constraint, no finding")

	b.DisplayHint = &model.DisplayHint{MaxLength: 10}
	tgt = LengthFindings(b, PointChecks{SourceLocale: "en", TargetLocale: "nb"})
	require.Len(t, tgt, 1, "the block's own limit applies with no collection constraint")
	assert.Contains(t, tgt[0].Message, "exceeds maximum of 10")
}

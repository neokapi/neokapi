package review

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
)

func TestLengthOf(t *testing.T) {
	b := model.NewBlock("save", "Save changes")
	b.SetTargetText("nb", "Lagre alle endringene dine")
	c := constraint.Constraint{MaxChars: 20, Kind: "button", Allowance: map[string]constraint.Percent{"nb": 15}}

	l := LengthOf(c, b, "nb", false)
	require.NotNil(t, l)
	assert.Equal(t, 23, l.MaxChars)
	assert.Equal(t, 20, l.BaseChars)
	assert.InDelta(t, 15, l.Allowance, 0.001)
	assert.Equal(t, "button", l.Kind)
	assert.Equal(t, 12, l.SourceChars)
	require.NotNil(t, l.TargetChars)
	assert.Equal(t, 26, *l.TargetChars)
	assert.True(t, l.Exceeds)

	src := LengthOf(c, b, "en", true)
	assert.Equal(t, 20, src.MaxChars, "the source takes no allowance")
	assert.Nil(t, src.TargetChars)
	assert.False(t, src.Exceeds)

	assert.Nil(t, LengthOf(constraint.Constraint{}, b, "nb", false))
}

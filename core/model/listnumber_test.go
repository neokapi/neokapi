package model

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestListNumbering(t *testing.T) {
	for _, tt := range []struct {
		numbers ListNumbering
		n       int
		want    string
	}{
		{NumberDecimal, 12, "12"},
		{"", 3, "3"},
		{NumberDecimal, -1, "-1"},
		{NumberLowerAlpha, 1, "a"},
		{NumberLowerAlpha, 26, "z"},
		{NumberLowerAlpha, 27, "aa"},
		{NumberUpperAlpha, 703, "AAA"},
		{NumberLowerAlpha, 0, "0"},
		{NumberLowerRoman, 14, "xiv"},
		{NumberUpperRoman, 1994, "MCMXCIV"},
		{NumberLowerRoman, 4000, "4000"},
		{NumberUpperRoman, 0, "0"},
	} {
		assert.Equal(t, tt.want, tt.numbers.Number(tt.n), "%s %d", tt.numbers, tt.n)
	}
	assert.Len(t, NumberLowerAlpha.Number(math.MaxInt64), 14)
}

func TestListMarker(t *testing.T) {
	b := NewBlock("b", "Pack the bag.")
	assert.Empty(t, ComputeLayoutHash(b))
	b.SetSemanticRole(RoleListItem, 2)
	assert.Empty(t, b.ListMarker())
	assert.Empty(t, ComputeLayoutHash(b), "an item with a bullet has no layout of its own")

	b.SetListMarker("3.")
	assert.Equal(t, "3.", b.ListMarker())
	structure, _ := b.Structure()
	assert.Equal(t, 2, structure.Level)
	third := ComputeLayoutHash(b)
	assert.NotEmpty(t, third)
	b.SetListMarker("4.")
	assert.NotEqual(t, third, ComputeLayoutHash(b), "an item with another number is transferred again")
	b.SetListMarker("")
	assert.Empty(t, ComputeLayoutHash(b))

	b.SetListMarker("4.")
	b.SetSemanticRole(RoleParagraph, 0)
	assert.Empty(t, b.ListMarker(), "only a list item has a number")
}

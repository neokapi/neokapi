package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// What is kept at a position is returned for that position alone, and the last
// one kept under a key is the only one.
func TestKeptAt_HoldsForOnePosition(t *testing.T) {
	var k keptAt[string, int]
	limits := keptLimits{all: 10, one: 6, unused: time.Hour}
	first, second := position{1}, position{2}
	of := func(key string, at position) []int {
		if what, ok := k.of(key, at); ok {
			return []int{what}
		}
		return nil
	}

	assert.Empty(t, of("a", first))
	assert.True(t, k.keepWithin(limits, "a", first, 1, 4))
	assert.Equal(t, []int{1}, of("a", first))
	assert.Empty(t, of("a", second), "another position")
	assert.Empty(t, of("b", first), "another key")
	assert.Equal(t, []int{1}, of("a", first), "a question about another position drops nothing")

	assert.True(t, k.keepWithin(limits, "a", second, 2, 4))
	assert.Empty(t, of("a", first))
	assert.Equal(t, []int{2}, of("a", second))

	assert.False(t, k.keepWithin(limits, "a", first, 3, 7), "more than one key may take")
	assert.Empty(t, of("a", first))
	assert.Empty(t, of("a", second), "what was kept before is older")
}

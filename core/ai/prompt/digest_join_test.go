package prompt

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestDigestKeepsItsBytes pins that a context whose parts hold neither NUL nor
// U+0001 digests the bytes it always has, so a stored translation keeps its key.
func TestDigestKeepsItsBytes(t *testing.T) {
	c := Context{
		Prior:      &PriorVersion{Source: "s", Target: "t"},
		Rejections: []Rejection{{Text: "draft", Reasons: []string{"tone", "terms"}, Note: "too casual"}},
	}
	want := hashString("rejected\x00draft\x00tone,terms\x00too casual\x00s\x00t\x00|")
	assert.Equal(t, want, c.Digest())
}

// TestDigestKeepsPartsApart pins that parts split differently around a NUL
// digest apart.
func TestDigestKeepsPartsApart(t *testing.T) {
	assert.NotEqual(t,
		Context{Prior: &PriorVersion{Source: "a\x00b", Target: "c"}}.Digest(),
		Context{Prior: &PriorVersion{Source: "a", Target: "b\x00c"}}.Digest())
}

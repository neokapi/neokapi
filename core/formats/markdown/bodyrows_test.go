package markdown

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A line costs its cells and the columns it writes, and not the columns of the
// table. The steps are counted, because a time depends on the machine.
func TestBodyRows_WorkFollowsTheCells(t *testing.T) {
	const n = 20_000
	b := newBodyRows(n)
	wide := make([]mdCell, n)
	for i := range wide {
		wide[i] = mdCell{col: i, text: "x"}
	}
	b.line(wide)
	for range n {
		b.line(nil)
	}
	assert.Equal(t, "| y |", b.line([]mdCell{{col: 0, text: "y"}}), "a line begins empty")
	assert.LessOrEqual(t, b.steps, 25*n)
}

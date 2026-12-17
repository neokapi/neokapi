package tools

import (
	"sync/atomic"
	"testing"

	"github.com/neokapi/neokapi/core/panics"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A batch that panics raises on the caller, after every other batch ended.
func TestGoBatches_RaisesAPanicOnTheCaller(t *testing.T) {
	var ran atomic.Int32
	caught := panics.Catch(func() {
		_ = goBatches([][]int{{0}, {1}, {2}}, 3, func(idx int, _ []int) error {
			if idx == 0 {
				panic("bad reply")
			}
			ran.Add(1)
			return nil
		})
	})
	require.NotNil(t, caught)
	assert.Equal(t, "bad reply", caught.Value)
	assert.EqualValues(t, 2, ran.Load())
}

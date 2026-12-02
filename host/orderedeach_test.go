package host

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestOrderedEach_CollectsInItemOrder: items that finish out of order are
// still collected in their order, each once.
func TestOrderedEach_CollectsInItemOrder(t *testing.T) {
	for _, workers := range []int{1, 4, 64} {
		var got []int
		err := orderedEach(context.Background(), 50, workers, func(_ context.Context, i int) int {
			// Later items finish first.
			time.Sleep(time.Duration(50-i) * 50 * time.Microsecond)
			return i * i
		}, func(i, r int) error {
			assert.Equal(t, i*i, r)
			got = append(got, i)
			return nil
		})
		require.NoError(t, err)
		want := make([]int, 50)
		for i := range want {
			want[i] = i
		}
		assert.Equal(t, want, got, "workers=%d", workers)
	}
}

// TestOrderedEach_StopsAtTheFirstCollectError: an error from collect is
// returned, nothing after the failing item is collected, the work still
// running sees its context cancelled, and every worker has returned by the
// time orderedEach does.
func TestOrderedEach_StopsAtTheFirstCollectError(t *testing.T) {
	boom := errors.New("boom")
	var running atomic.Int32
	var collected []int
	err := orderedEach(context.Background(), 1000, 4, func(ctx context.Context, i int) int {
		running.Add(1)
		defer running.Add(-1)
		if i > 10 {
			<-ctx.Done()
		}
		return i
	}, func(i, _ int) error {
		collected = append(collected, i)
		if i == 5 {
			return boom
		}
		return nil
	})
	require.ErrorIs(t, err, boom)
	assert.Equal(t, []int{0, 1, 2, 3, 4, 5}, collected)
	assert.Zero(t, running.Load(), "no work is left running")
}

// TestOrderedEach_NoItems: an empty run collects nothing.
func TestOrderedEach_NoItems(t *testing.T) {
	err := orderedEach(context.Background(), 0, 8, func(context.Context, int) int {
		t.Fatal("no work expected")
		return 0
	}, func(int, int) error {
		t.Fatal("nothing to collect")
		return nil
	})
	require.NoError(t, err)
}

package server

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Everybody who asks for the same while it is read gets the answer of one read,
// and the next to ask reads again.
func TestSharedReads_OneReadForTheSameKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var reads sharedReads[int]
		var began atomic.Int32
		finish := make(chan struct{})
		read := func(context.Context) (int, error) {
			n := began.Add(1)
			<-finish
			return int(n), nil
		}
		var all sync.WaitGroup
		var joining atomic.Int32
		for range 5 {
			all.Go(func() {
				if got, joined, err := reads.do(t.Context(), "a", read); assert.NoError(t, err) {
					assert.Equal(t, 1, got)
					if joined {
						joining.Add(1)
					}
				}
			})
		}
		synctest.Wait()
		close(finish)
		all.Wait()
		assert.EqualValues(t, 4, joining.Load(), "everybody but the one who began it")
		got, joined, err := reads.do(t.Context(), "a", read)
		require.NoError(t, err)
		assert.Equal(t, 2, got)
		assert.False(t, joined)
	})
}

// Two reads run at a time, whatever is asked for.
func TestSharedReads_TwoAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var reads sharedReads[int]
		var running, most atomic.Int32
		next := make(chan struct{})
		var all sync.WaitGroup
		for i := range 6 {
			all.Go(func() {
				_, _, err := reads.do(t.Context(), strconv.Itoa(i), func(context.Context) (int, error) {
					most.Store(max(most.Load(), running.Add(1)))
					<-next
					running.Add(-1)
					return i, nil
				})
				assert.NoError(t, err)
			})
		}
		for range 6 {
			synctest.Wait()
			assert.LessOrEqual(t, running.Load(), int32(maxSharedReads))
			next <- struct{}{}
		}
		all.Wait()
		assert.Equal(t, int32(maxSharedReads), most.Load())
	})
}

// A caller who leaves gets no answer, the ones who stay do, and the last one to
// leave ends the read: one that is under way, and one that waits its turn.
func TestSharedReads_TheLastToLeaveCancels(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var reads sharedReads[string]
		finish := make(chan struct{})
		var cancelled atomic.Int32
		read := func(ctx context.Context) (string, error) {
			select {
			case <-finish:
				return "read", nil
			case <-ctx.Done():
				cancelled.Add(1)
				return "", ctx.Err()
			}
		}
		ask := func(key string) (leave func(), answer func() (string, error)) {
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			var got string
			var err error
			go func() { defer close(done); got, _, err = reads.do(ctx, key, read) }()
			synctest.Wait()
			return cancel, func() (string, error) { <-done; return got, err }
		}

		leave, first := ask("a")
		_, second := ask("a")
		leave()
		_, err := first()
		require.ErrorIs(t, err, context.Canceled)
		synctest.Wait()
		assert.Zero(t, cancelled.Load(), "another caller waits for it")

		leaveB, b := ask("b")
		leaveC, c := ask("c") // waits its turn behind a and b
		leaveC()
		_, err = c()
		require.ErrorIs(t, err, context.Canceled)
		synctest.Wait()
		assert.Zero(t, cancelled.Load(), "c had not begun")
		leaveB()
		_, err = b()
		require.ErrorIs(t, err, context.Canceled)
		synctest.Wait()
		assert.Equal(t, int32(1), cancelled.Load())

		_, again := ask("b")
		close(finish)
		for _, answer := range []func() (string, error){second, again} {
			got, err := answer()
			require.NoError(t, err)
			assert.Equal(t, "read", got)
		}
		synctest.Wait()
		assert.Empty(t, reads.open)
	})
}

// Everybody who waits is told of a read that failed, and a panic is a failure.
func TestSharedReads_AFailedRead(t *testing.T) {
	var reads sharedReads[int]
	failed := errors.New("no database")
	_, _, err := reads.do(t.Context(), "a", func(context.Context) (int, error) { return 0, failed })
	require.ErrorIs(t, err, failed)
	_, _, err = reads.do(t.Context(), "a", func(context.Context) (int, error) { panic("a bug") })
	require.ErrorContains(t, err, "a bug")
	got, _, err := reads.do(t.Context(), "a", func(context.Context) (int, error) { return 3, nil })
	require.NoError(t, err)
	assert.Equal(t, 3, got)
}

package server

import (
	"errors"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMemorySessionStore(t *testing.T) {
	store := NewMemorySessionStore()
	defer store.Close()
	runSessionStoreTests(t, store, time.Sleep)
}

// TestRedisSessionStore runs the same test suite against a real Redis instance.
// Skipped unless BOWRAIN_REDIS_URL is set (e.g. in CI or with local Docker).
func TestRedisSessionStore(t *testing.T) {
	redisURL := os.Getenv("BOWRAIN_REDIS_URL")
	if redisURL == "" {
		t.Skip("BOWRAIN_REDIS_URL not set; skipping Redis integration test")
	}

	store, err := NewRedisSessionStore(redisURL, "")
	require.NoError(t, err)
	defer store.Close()
	runSessionStoreTests(t, store, time.Sleep)
}

// TestRedisSessionStoreInProcess runs the suite against a Redis in the test's process,
// so the atomic steps are tested on every machine. Its clock moves when it is told to.
func TestRedisSessionStoreInProcess(t *testing.T) {
	mr := miniredis.RunT(t)
	store, err := NewRedisSessionStore("redis://"+mr.Addr(), "")
	require.NoError(t, err)
	defer store.Close()
	runSessionStoreTests(t, store, mr.FastForward)
}

// A Redis that lost the expiry of a counter must not count for ever.
func TestRedisCounterWithoutAnExpiryGetsOne(t *testing.T) {
	mr := miniredis.RunT(t)
	store, err := NewRedisSessionStore("redis://"+mr.Addr(), "")
	require.NoError(t, err)
	defer store.Close()
	require.NoError(t, mr.Set("test:stuck", "7"))
	n, resets, err := store.Count(t.Context(), "test:stuck", time.Minute)
	require.NoError(t, err)
	assert.EqualValues(t, 8, n)
	assert.Equal(t, time.Minute, resets)
	mr.FastForward(61 * time.Second)
	n, _, err = store.Count(t.Context(), "test:stuck", time.Minute)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
}

// runSessionStoreTests exercises the SessionStateStore contract. wait lets the time of
// the store pass.
func runSessionStoreTests(t *testing.T, store SessionStateStore, wait func(time.Duration)) {
	ctx := t.Context()

	t.Run("set and get", func(t *testing.T) {
		require.NoError(t, store.Set(ctx, "test:key1", []byte("value1"), 1*time.Minute))
		val, err := store.Get(ctx, "test:key1")
		require.NoError(t, err)
		assert.Equal(t, []byte("value1"), val)
	})

	t.Run("get missing key", func(t *testing.T) {
		_, err := store.Get(ctx, "test:nonexistent")
		assert.ErrorIs(t, err, ErrSessionNotFound)
	})

	t.Run("delete", func(t *testing.T) {
		require.NoError(t, store.Set(ctx, "test:key2", []byte("value2"), 1*time.Minute))
		require.NoError(t, store.Delete(ctx, "test:key2"))
		_, err := store.Get(ctx, "test:key2")
		assert.ErrorIs(t, err, ErrSessionNotFound)
	})

	t.Run("take is single use", func(t *testing.T) {
		require.NoError(t, store.Set(ctx, "test:take", []byte("once"), 1*time.Minute))
		val, err := store.Take(ctx, "test:take")
		require.NoError(t, err)
		assert.Equal(t, []byte("once"), val)
		_, err = store.Take(ctx, "test:take")
		require.ErrorIs(t, err, ErrSessionNotFound)
		_, err = store.Get(ctx, "test:take")
		assert.ErrorIs(t, err, ErrSessionNotFound)
	})

	t.Run("delete missing key", func(t *testing.T) {
		// Should not error.
		require.NoError(t, store.Delete(ctx, "test:nonexistent-delete"))
	})

	t.Run("overwrite", func(t *testing.T) {
		require.NoError(t, store.Set(ctx, "test:key3", []byte("original"), 1*time.Minute))
		require.NoError(t, store.Set(ctx, "test:key3", []byte("updated"), 1*time.Minute))
		val, err := store.Get(ctx, "test:key3")
		require.NoError(t, err)
		assert.Equal(t, []byte("updated"), val)
	})

	t.Run("expiry", func(t *testing.T) {
		require.NoError(t, store.Set(ctx, "test:expiring", []byte("temp"), 1*time.Millisecond))
		wait(10 * time.Millisecond)
		_, err := store.Get(ctx, "test:expiring")
		assert.ErrorIs(t, err, ErrSessionNotFound)
	})

	t.Run("a counter starts again after its window", func(t *testing.T) {
		const window = 200 * time.Millisecond
		for want := int64(1); want <= 3; want++ {
			n, resets, err := store.Count(ctx, "test:count", window)
			require.NoError(t, err)
			assert.Equal(t, want, n)
			assert.Positive(t, resets)
			assert.LessOrEqual(t, resets, window)
		}
		wait(250 * time.Millisecond)
		n, _, err := store.Count(ctx, "test:count", window)
		require.NoError(t, err)
		assert.EqualValues(t, 1, n)
		require.NoError(t, store.Delete(ctx, "test:count"))
		n, _, err = store.Count(ctx, "test:count", window)
		require.NoError(t, err)
		assert.EqualValues(t, 1, n)
	})

	t.Run("concurrent counts are all counted", func(t *testing.T) {
		const together = 20
		counts, errs := make([]int64, together), make([]error, together)
		var wg sync.WaitGroup
		for i := range together {
			wg.Go(func() { counts[i], _, errs[i] = store.Count(ctx, "test:count-together", time.Minute) })
		}
		wg.Wait()
		require.NoError(t, errors.Join(errs...))
		slices.Sort(counts)
		for i, n := range counts {
			assert.EqualValues(t, i+1, n, "each count has a number of its own")
		}
	})

	t.Run("typed helpers", func(t *testing.T) {
		entry := &deviceCodeEntry{
			UserCode:   "abcd-efgh",
			Interval:   5,
			ClientID:   "test-client",
			Authorized: true,
			UserEmail:  "test@example.com",
			UserName:   "Test User",
			OIDCSub:    "sub-123",
		}
		require.NoError(t, sessionSet(ctx, store, prefixDeviceCode, "dc-test", entry, 1*time.Minute))

		got, err := sessionGet[deviceCodeEntry](ctx, store, prefixDeviceCode, "dc-test")
		require.NoError(t, err)
		assert.Equal(t, entry.UserCode, got.UserCode)
		assert.Equal(t, entry.Authorized, got.Authorized)
		assert.Equal(t, entry.UserEmail, got.UserEmail)
		assert.Equal(t, entry.OIDCSub, got.OIDCSub)
	})
}

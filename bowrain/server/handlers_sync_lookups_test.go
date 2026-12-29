package server

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	corestorage "github.com/neokapi/neokapi/core/storage"
)

// lookupStore is a blob store that has the keys of has. A lookup returns once meet
// lookups run at the same time.
type lookupStore struct {
	corestorage.BlobStore
	has    map[string]bool
	broken string // the key whose lookup fails
	meet   int

	mu      sync.Mutex
	running int
	met     chan struct{}
	asked   []string
}

func (s *lookupStore) Exists(ctx context.Context, key string) (bool, error) {
	s.mu.Lock()
	s.asked = append(s.asked, key)
	s.running++
	if s.met == nil {
		s.met = make(chan struct{})
	}
	met := s.met
	if s.running == s.meet {
		close(met)
		s.running, s.met = 0, nil
	}
	s.mu.Unlock()
	if s.meet > 0 {
		select {
		case <-met:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	if key == s.broken {
		return false, errors.New("the store is away")
	}
	return s.has[key], nil
}

func lookupKeys(n int) []string {
	keys := make([]string, n)
	for i := range keys {
		keys[i] = fmt.Sprintf("k%03d", i)
	}
	return keys
}

// The lookups of a push run blobLookups at a time, and their answers come in the order
// of the keys. The test ends in an error when fewer run at the same time.
func TestEachStored_LooksSeveralUpAtATime(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	keys := lookupKeys(3 * blobLookups)
	store := &lookupStore{has: map[string]bool{}, meet: blobLookups}
	for i, key := range keys {
		store.has[key] = i%3 != 0
	}
	next := 0
	require.NoError(t, eachStored(ctx, store, keys, func(i int, stored bool, err error) error {
		require.NoError(t, err)
		assert.Equal(t, next, i)
		assert.Equal(t, i%3 != 0, stored, keys[i])
		next++
		return nil
	}))
	assert.Equal(t, len(keys), next)
	assert.ElementsMatch(t, keys, store.asked)
}

// A push whose chunk is missing ends there: the store gets no lookup for the chunks far
// behind it, however many the manifest lists.
func TestEachStored_EndsAtTheFirstError(t *testing.T) {
	keys := lookupKeys(100 * blobLookups)
	store := &lookupStore{has: map[string]bool{keys[0]: true}, broken: keys[2]}
	missing := errors.New("missing")
	var called []int
	err := eachStored(t.Context(), store, keys, func(i int, stored bool, err error) error {
		called = append(called, i)
		if !stored {
			return missing
		}
		return err
	})
	require.ErrorIs(t, err, missing)
	assert.Equal(t, []int{0, 1}, called)
	assert.Len(t, store.asked, blobLookups)

	// The error of a lookup reaches the caller for its own key.
	var failed []int
	require.NoError(t, eachStored(t.Context(), store, keys[:4], func(i int, _ bool, err error) error {
		if err != nil {
			failed = append(failed, i)
		}
		return nil
	}))
	assert.Equal(t, []int{2}, failed)

	require.NoError(t, eachStored(t.Context(), store, nil, func(int, bool, error) error {
		return errors.New("there is no key")
	}))
}

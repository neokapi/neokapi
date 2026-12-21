package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// forwarding is a decorator that forwards the review deck whatever it wraps,
// as the event-emitting store does.
type forwarding struct {
	ReviewDeckStore
	ContentStore
	inner ContentStore
}

func (f forwarding) Unwrap() ContentStore { return f.inner }

func TestCapability_TheStoreAtTheBottomDecides(t *testing.T) {
	deck := deckContentStore{}

	outer := forwarding{inner: deck}
	got, ok := Capability[ReviewDeckStore](outer)
	require.True(t, ok, "the decorated store keeps the deck")
	assert.Equal(t, outer, got, "the outermost store that forwards the deck answers")

	_, ok = Capability[ReviewDeckStore](forwarding{inner: struct{ ContentStore }{}})
	assert.False(t, ok, "a decorator over a store without the deck has none to forward")

	got, ok = Capability[ReviewDeckStore](decorator{inner: forwarding{inner: deck}})
	require.True(t, ok)
	assert.IsType(t, forwarding{}, got, "the search passes a decorator that does not forward")

	_, ok = Capability[ReviewDeckStore](forwarding{})
	assert.False(t, ok, "a decorator that wraps nothing has nothing underneath")

	_, ok = Capability[ReviewDeckStore](nil)
	assert.False(t, ok)
}

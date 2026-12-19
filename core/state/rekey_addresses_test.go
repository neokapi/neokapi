package state_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/state"
)

// RekeyAddresses moves a path it is given a key for, keeps the later of two
// records for one unit, and leaves a key and a path it has no key for where
// they are.
func TestRekeyAddresses(t *testing.T) {
	w, _ := openWork(t)
	ctx := t.Context()
	key := reconcile.DocumentKeyFor("docs/intro.md")
	other := reconcile.DocumentKeyFor("docs/other.md")

	approved := unit("u1", key, "Alpha")
	approved.Updated = "2026-12-01T10:00:00Z"
	rejected := unit("u1", "docs/intro.md", "Alpha")
	rejected.Decision.ReviewState = "rejected"
	rejected.Updated = "2026-12-01T10:00:00.5Z" // later, in fractional seconds
	older := unit("u2", "docs/intro.md", "Beta")
	older.Updated = "2026-11-01T10:00:00Z"
	newer := unit("u2", key, "Beta")
	newer.Updated = "2026-12-01T10:00:00Z"
	moved := unit("u3", "docs/intro.md", "Gamma")
	unmapped := unit("u4", "docs/unknown.md", "Delta")
	kept := unit("u5", other, "Epsilon")
	for _, u := range []state.UnitState{approved, rejected, older, newer, moved, unmapped, kept} {
		require.NoError(t, w.Put(ctx, u))
	}

	keys := map[string]string{"docs/intro.md": key, other: "d-0000000000000000"}
	require.NoError(t, w.RekeyAddresses(ctx, func(path string) string { return keys[path] }))

	got := func(scope, id string) (state.UnitState, bool) { return w.Get(ctx, nbKey(scope, id)) }
	u1, ok := got(key, "u1")
	require.True(t, ok)
	assert.Equal(t, "rejected", u1.Decision.ReviewState, "the later record stays")
	u2, ok := got(key, "u2")
	require.True(t, ok)
	assert.Equal(t, newer.Updated, u2.Updated, "the key's later record stays")
	_, ok = got(key, "u3")
	assert.True(t, ok, "a record only the path held moves")
	for _, id := range []string{"u1", "u2", "u3"} {
		_, ok := got("docs/intro.md", id)
		assert.False(t, ok, "%s left the path", id)
	}
	_, ok = got("docs/unknown.md", "u4")
	assert.True(t, ok, "a path with no key stays")
	_, ok = got(other, "u5")
	assert.True(t, ok, "a scope that is a key stays")
}

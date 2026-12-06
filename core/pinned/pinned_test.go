package pinned_test

import (
	"maps"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/pinned"
)

// apply applies a change to settings as a settings write does.
func apply(settings map[string]string, ch pinned.Change) {
	maps.Copy(settings, ch.Put)
	for _, k := range ch.Remove {
		delete(settings, k)
	}
}

func TestPinnedCollections(t *testing.T) {
	at := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	settings := map[string]string{"saved-filters": "[]"}

	h := pinned.Header{ID: "c1", Name: "Release blockers", CreatedBy: "ann", CreatedAt: at, UpdatedAt: at, Shared: true}
	ch, err := pinned.PutHeader(h)
	require.NoError(t, err)
	apply(settings, ch)

	// Two people pin at once: each change names its own setting, so both stay.
	berth := contextnav.Ref{Kind: contextnav.KindConcept, ID: "c-berth"}
	block := contextnav.Ref{Kind: contextnav.KindBlock, ID: "k1_abc"}
	a, err := pinned.AddItems("c1", []pinned.Item{{Ref: berth, AddedBy: "ann", AddedAt: at}})
	require.NoError(t, err)
	b, err := pinned.AddItems("c1", []pinned.Item{{Ref: block, AddedBy: "bo", AddedAt: at.Add(time.Minute)}})
	require.NoError(t, err)
	apply(settings, a)
	apply(settings, b)

	private, err := pinned.PutHeader(pinned.Header{ID: "c0", Name: "my scratch", CreatedBy: "bo", CreatedAt: at, UpdatedAt: at})
	require.NoError(t, err)
	apply(settings, private)

	got := pinned.FromSettings(settings)
	require.Len(t, got, 2)
	assert.Equal(t, "my scratch", got[0].Name)
	assert.Equal(t, "Release blockers", got[1].Name)
	require.Len(t, got[1].Items, 2)
	assert.Equal(t, berth, got[1].Items[0].Ref)
	assert.Equal(t, block, got[1].Items[1].Ref)
	assert.True(t, got[0].Visible("bo"))
	assert.False(t, got[0].Visible("ann"), "a collection that is not shared is its creator's")
	assert.True(t, got[1].Visible("cy"))

	apply(settings, pinned.RemoveItems("c1", []contextnav.Ref{berth}))
	c1, ok := pinned.Find(settings, "c1")
	require.True(t, ok)
	require.Len(t, c1.Items, 1)

	apply(settings, pinned.Delete(settings, "c1"))
	_, ok = pinned.Find(settings, "c1")
	assert.False(t, ok)
	assert.Equal(t, map[string]string{"saved-filters": "[]", "pinned.c0": settings["pinned.c0"]}, settings,
		"deleting a collection removes its items and nothing else")
}

func TestPinnedRefusesBadInput(t *testing.T) {
	_, err := pinned.PutHeader(pinned.Header{ID: "a.b", Name: "x"})
	require.Error(t, err)
	_, err = pinned.PutHeader(pinned.Header{ID: "a", Name: " "})
	require.Error(t, err)
	_, err = pinned.AddItems("a", []pinned.Item{{Ref: contextnav.Ref{Kind: contextnav.KindBlock}}})
	require.Error(t, err)
}

func TestMergeLetsTheLaterChangeWin(t *testing.T) {
	m := pinned.Merge(
		pinned.Change{Put: map[string]string{"a": "1", "b": "1"}},
		pinned.Change{Remove: []string{"a"}},
		pinned.Change{Put: map[string]string{"c": "1"}, Remove: []string{"b"}},
		pinned.Change{Put: map[string]string{"b": "2"}},
	)
	assert.Equal(t, map[string]string{"b": "2", "c": "1"}, m.Put)
	assert.Equal(t, []string{"a"}, m.Remove)
}

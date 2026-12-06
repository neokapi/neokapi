package projector_test

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/surface"
	"github.com/neokapi/neokapi/voice"
)

// TestSurfaceWritesGoThroughTheLog: a surface profile and an allowance are
// written as surface.write operations, read back from the projection, and
// come back the same from a rebuild that replays the log.
func TestSurfaceWritesGoThroughTheLog(t *testing.T) {
	p, ws, _ := open(t)
	ctx := t.Context()
	s := p.Surfaces()
	require.NotNil(t, s)

	phone := &surface.Profile{ID: "phone", FormFactor: "phone", Modality: surface.ModalityScreen,
		Slots: map[string]surface.Slot{"button": {MaxChars: 20, MaxLines: 1}}}
	require.NoError(t, s.Put(ctx, phone))
	require.NoError(t, s.Put(ctx, &surface.Profile{ID: "watch", Slots: map[string]surface.Slot{"label": {MaxChars: 12}}}))
	require.NoError(t, s.SetAllowance(ctx, "nb", 15))
	require.NoError(t, s.SetAllowance(ctx, "de", 30))
	require.NoError(t, s.Delete(ctx, "watch"))
	require.NoError(t, s.DeleteAllowance(ctx, "de"))

	check := func() {
		t.Helper()
		got, err := s.Get(ctx, "phone")
		require.NoError(t, err)
		assert.Equal(t, 20, got.Slots["button"].MaxChars)
		_, err = s.Get(ctx, "watch")
		require.ErrorIs(t, err, voice.ErrSurfaceNotFound)
		all, err := s.List(ctx)
		require.NoError(t, err)
		assert.Len(t, all, 1)
		allowance, err := s.Allowance(ctx)
		require.NoError(t, err)
		assert.Equal(t, map[string]float64{"nb": 15}, allowance)
	}
	check()

	// A venue holding only the log folds the same state from it.
	profiles, allowance, err := projector.SurfacesAsOf(ctx, ws, key, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, []string{"phone"}, slices.Collect(maps.Keys(profiles)))
	assert.Equal(t, map[string]float64{"nb": 15}, allowance)

	_, err = p.Rebuild(ctx)
	require.NoError(t, err)
	check()

	require.Error(t, s.Put(ctx, &surface.Profile{ID: "bad", Slots: map[string]surface.Slot{"button": {}}}),
		"a profile that does not validate is not written")
}

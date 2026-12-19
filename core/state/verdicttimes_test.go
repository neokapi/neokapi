package state_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/state"
)

func TestVerdictTimes(t *testing.T) {
	w, _ := openWork(t)
	ctx := t.Context()
	a := state.VenueUnit{Item: "en.json", Unit: "hello", Variant: "fr"}
	b := state.VenueUnit{Item: "en.json", Unit: "bye", Variant: "fr"}

	require.NoError(t, w.RecordVerdictTimes(ctx, "venue-1", map[state.VenueUnit]string{a: "t1", b: "t2"}))
	require.NoError(t, w.RecordVerdictTimes(ctx, "venue-2", map[state.VenueUnit]string{a: "other"}))
	require.NoError(t, w.RecordVerdictTimes(ctx, "venue-1", map[state.VenueUnit]string{a: "t3", b: ""}))

	got, err := w.VerdictTimes(ctx, "venue-1")
	require.NoError(t, err)
	assert.Equal(t, map[state.VenueUnit]string{a: "t3"}, got, "a later time replaces one, an empty time drops one")
	got, err = w.VerdictTimes(ctx, "venue-2")
	require.NoError(t, err)
	assert.Equal(t, map[state.VenueUnit]string{a: "other"}, got, "each venue keeps its own")
}

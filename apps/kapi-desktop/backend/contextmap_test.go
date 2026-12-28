package backend

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextnav"
)

func mapBlocks(m *contextnav.MapSummary) map[string]int {
	out := map[string]int{}
	for _, tile := range m.Tiles {
		out[tile.Value] = tile.Blocks
	}
	return out
}

func TestContextMapSlicesTheOpenProject(t *testing.T) {
	app := newTestApp(t)
	tab, _ := newContextProject(t, app)
	_, err := app.RunExtract(tab.ID)
	require.NoError(t, err)

	byChannel, err := app.ContextMap(tab.ID, ContextMapRequest{GroupBy: "channel"})
	require.NoError(t, err)
	assert.Equal(t, contextnav.MapByAxis, byChannel.By)
	assert.Equal(t, map[string]int{"docs": 2, "promo": 1, "": 1}, mapBlocks(byChannel),
		"the App collection sits on no channel")
	names := []string{}
	for _, a := range byChannel.Axes {
		names = append(names, a.Name)
	}
	assert.Contains(t, names, "brand", "a declared axis is offered beside the structural ones")

	// The Not set tile filters to the files on no value of the axis.
	unset, err := app.ContextMap(tab.ID, ContextMapRequest{GroupBy: "collection", Where: []string{"channel="}})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"App": 1}, mapBlocks(unset))

	points, err := app.ContextMap(tab.ID, ContextMapRequest{})
	require.NoError(t, err)
	assert.Equal(t, contextnav.MapByPoint, points.By, "with no slice it lays out the points")

	_, err = app.ContextMap(tab.ID, ContextMapRequest{Where: []string{"channel"}})
	require.Error(t, err, "a filter with no = is refused")
	_, err = app.ContextMap("no-such-tab", ContextMapRequest{})
	require.Error(t, err)
}

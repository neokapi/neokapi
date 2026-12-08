//go:build !js

package host_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextnav"
)

func lensTile(t *testing.T, tiles []contextnav.LensTile, id string) contextnav.LensTile {
	t.Helper()
	for _, tile := range tiles {
		if tile.Ref.ID == id {
			return tile
		}
	}
	t.Fatalf("no tile %q in %+v", id, tiles)
	return contextnav.LensTile{}
}

// The terms lens counts each concept's blocks off the uses_term edges, as the
// concept's own page does, and a filter narrows it to the files it keeps.
func TestContextLensTerms(t *testing.T) {
	a, p, cmd := navFixture(t)
	before := storeDigest(t, a, p)

	concept, err := a.ContextNeighbours(t.Context(), cmd, contextnav.NeighboursRequest{
		Node: contextnav.Ref{Kind: contextnav.KindConcept, ID: "c-memory"},
	})
	require.NoError(t, err)

	ans, err := a.ContextLens(t.Context(), cmd, contextnav.LensRequest{Lens: contextnav.LensTerms, GroupBy: "status"})
	require.NoError(t, err)
	assert.Equal(t, "blocks", ans.Size)
	memory := lensTile(t, ans.Tiles, "c-memory")
	assert.Equal(t, concept.Subject.Weight, memory.Size, "the lens counts the blocks the concept's page counts")
	assert.Equal(t, contextnav.KindConcept, memory.Ref.Kind)
	require.NotNil(t, memory.Shade.Breaks)
	require.NotNil(t, memory.Shade.Suggestions, "the project reads its context operations")
	assert.NotEmpty(t, memory.Group)
	require.Len(t, ans.Groups, 4, "every status is listed, held or not")

	// The App catalog holds none of the docs' terms: filtered to it, the
	// concept is gone.
	app, err := a.ContextLens(t.Context(), cmd, contextnav.LensRequest{
		Lens: contextnav.LensTerms, Where: []contextnav.AxisFilter{{Axis: "collection", Value: "App"}},
	})
	require.NoError(t, err)
	assert.True(t, app.Filtered)
	for _, tile := range app.Tiles {
		assert.NotEqual(t, "c-memory", tile.Ref.ID, "the App catalog does not use the concept")
	}

	assert.Equal(t, before, storeDigest(t, a, p), "the terms lens wrote nothing")
}

// The voices lens sizes each voice by the blocks of the files it governs, and
// says which measures the local project cannot give.
func TestContextLensVoices(t *testing.T) {
	a, p, cmd := navFixture(t)
	before := storeDigest(t, a, p)

	m, err := a.ContextMap(t.Context(), cmd, contextnav.MapRequest{})
	require.NoError(t, err)
	ans, err := a.ContextLens(t.Context(), cmd, contextnav.LensRequest{Lens: contextnav.LensVoices})
	require.NoError(t, err)
	require.NotEmpty(t, ans.Tiles)
	governed := 0
	for _, tile := range ans.Tiles {
		assert.Equal(t, contextnav.KindVoice, tile.Ref.Kind)
		assert.Nil(t, tile.Shade.Findings, "the local project records no check per file")
		require.NotNil(t, tile.Shade.Suggestions)
		governed += tile.Size
	}
	assert.LessOrEqual(t, governed, m.Blocks)
	assert.NotEmpty(t, ans.Unavailable)

	page, err := a.ContextNeighbours(t.Context(), cmd, contextnav.NeighboursRequest{Node: ans.Tiles[0].Ref})
	require.NoError(t, err)
	assert.Equal(t, ans.Tiles[0].Size, page.Subject.Weight, "the voice's page counts the blocks its tile counts")
	relations := []string{}
	for _, s := range page.Shelves {
		relations = append(relations, s.Relation)
	}
	assert.Equal(t, []string{"governs", "rules", "findings", "revisions", "suggestions"}, relations)

	assert.Equal(t, before, storeDigest(t, a, p), "the voices lens and the voice's page wrote nothing")
}

// The people lens and the time strip count the decisions the ledger holds,
// and agree with each other.
func TestContextLensPeopleAndTime(t *testing.T) {
	a, p, cmd := navFixture(t)
	before := storeDigest(t, a, p)

	people, err := a.ContextLens(t.Context(), cmd, contextnav.LensRequest{Lens: contextnav.LensPeople, GroupBy: "kind"})
	require.NoError(t, err)
	assert.Equal(t, "decisions", people.Size)
	decisions := 0
	for _, tile := range people.Tiles {
		assert.Equal(t, contextnav.KindPerson, tile.Ref.Kind)
		assert.Contains(t, []string{"person", "agent", "tool"}, tile.Group)
		decisions += tile.Size
	}
	require.Len(t, people.Groups, 3)

	strip, err := a.ContextLens(t.Context(), cmd, contextnav.LensRequest{
		Lens: contextnav.LensTime, Period: contextnav.PeriodWeek, Periods: 4,
		Until: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
	})
	require.NoError(t, err)
	require.Len(t, strip.Tiles, 4)
	assert.Equal(t, "2026-12-07", strip.Tiles[3].Ref.ID, "the strip ends with the week holding until, from its Monday")
	assert.Equal(t, "2026-11-16", strip.Tiles[0].Ref.ID)
	for i, tile := range strip.Tiles {
		assert.Equal(t, contextnav.KindPeriod, tile.Ref.Kind)
		require.NotNil(t, tile.From)
		require.NotNil(t, tile.Until)
		assert.Equal(t, 7*24*time.Hour, tile.Until.Sub(*tile.From))
		if i > 0 {
			assert.Equal(t, *strip.Tiles[i-1].Until, *tile.From, "the periods abut")
		}
	}

	_, err = a.ContextLens(t.Context(), cmd, contextnav.LensRequest{Lens: contextnav.LensTime, Period: "month"})
	var bad *contextnav.RequestError
	require.ErrorAs(t, err, &bad)
	_, err = a.ContextLens(t.Context(), cmd, contextnav.LensRequest{Lens: contextnav.LensTerms, GroupBy: "colour"})
	require.ErrorAs(t, err, &bad)

	assert.Equal(t, before, storeDigest(t, a, p), "the people lens and the strip wrote nothing")
}

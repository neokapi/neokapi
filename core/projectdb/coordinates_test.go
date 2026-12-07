package projectdb_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/kbf"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
)

// sliceRecipe declares the structural axes, three declared axes typed as a
// category, a geo axis and an ordered axis, a declared place made of
// countries, and coordinates at the defaults, a collection and an item.
const sliceRecipe = `version: v1
name: Slices
defaults:
  source_language: en
  target_languages: [nb]
  coordinates:
    brand: northsea
    mode: reference
places:
  nordics:
    name: Nordics
    of: [no, se, dk, fi, is]
axes:
  market:
    kind: geo
  lifecycle:
    kind: ordered
    values: [preview, current, sunset]
profiles:
  support:
    channels: [docs, app]
collections:
  - name: Docs
    channel: support/docs
    coordinates:
      market: no
      lifecycle: current
    content:
      - path: "docs/tutorials/**/*.md"
        coordinates:
          mode: tutorial
          lifecycle: preview
      - path: "docs/**/*.md"
  - name: App
    channel: support/app
    coordinates:
      market: de
      lifecycle: sunset
    content:
      - path: app/en.json
  - name: Notes
    coordinates:
      brand: acme
    content:
      - path: "notes/*.md"
`

type sliceFixture struct {
	db   *projectdb.DB
	proj *project.KapiProject
	src  contextnav.Sources
}

// newSliceFixture writes the recipe, stores blocks for five files in three
// collections, and records their coordinates as extraction does.
func newSliceFixture(t *testing.T) sliceFixture {
	t.Helper()
	dir := t.TempDir()
	recipe := filepath.Join(dir, "kapi.yaml")
	require.NoError(t, os.WriteFile(recipe, []byte(sliceRecipe), 0o644))
	proj, err := project.Load(recipe)
	require.NoError(t, err)

	db := openStore(t, newLayout(t))
	files := map[string][]string{
		"Docs":  {"docs/tutorials/first.md", "docs/guide.md", "docs/reference.md"},
		"App":   {"app/en.json"},
		"Notes": {"notes/a.md"},
	}
	blocks := map[string]int{
		"docs/tutorials/first.md": 3, "docs/guide.md": 2, "docs/reference.md": 4,
		"app/en.json": 5, "notes/a.md": 1,
	}
	sess, err := db.Blocks().Begin(t.Context())
	require.NoError(t, err)
	for collection, docs := range files {
		for _, doc := range docs {
			for i := range blocks[doc] {
				b := &kbf.Block{ID: string(rune('a' + i)), Hash: doc + "#" + string(rune('a'+i)), Translatable: true}
				b.Properties.File = doc
				require.NoError(t, sess.PutBlock(collection, b))
			}
		}
	}
	require.NoError(t, sess.Commit())
	require.NoError(t, db.RecordFileCoordinates(t.Context(), proj))

	return sliceFixture{db: db, proj: proj, src: contextnav.Sources{
		Blocks:          db.BlocksAutocommit(),
		Placements:      contextnav.RecipePlacements(proj),
		Coordinates:     contextnav.NewRecipeCoordinates(proj, ""),
		CoordinateIndex: db.Coordinates(),
		Axes:            proj.AxisSpace(),
		Venue:           "the test",
	}}
}

// tileBlocks is a slice's blocks per tile value.
func tileBlocks(ans *contextnav.MapSummary) map[string]int {
	out := map[string]int{}
	for _, tile := range ans.Tiles {
		out[tile.Value] = tile.Blocks
	}
	return out
}

func axisNames(ans *contextnav.MapSummary) []string {
	out := []string{}
	for _, a := range ans.Axes {
		out = append(out, a.Name)
	}
	return out
}

func TestMapSlice_GroupsAndFiltersByAxis(t *testing.T) {
	f := newSliceFixture(t)
	ctx := t.Context()

	brand, err := contextnav.MapSummaryOf(ctx, f.src, contextnav.MapRequest{GroupBy: "brand"})
	require.NoError(t, err)
	assert.Equal(t, contextnav.MapByAxis, brand.By)
	assert.Equal(t, map[string]int{"northsea": 14, "acme": 1}, tileBlocks(brand), "an item's collection overrides the defaults")
	assert.Equal(t, 5, brand.Files)
	assert.Equal(t, 15, brand.Blocks)
	require.NotNil(t, brand.Axis)
	assert.Equal(t, "category", brand.Axis.Kind)
	assert.Equal(t, []string{"brand", "product", "channel", "mode", "market", "lifecycle", "collection", "file"}, axisNames(brand),
		"the axes the files sit on, coarse to fine, then the structure groupings")

	mode, err := contextnav.MapSummaryOf(ctx, f.src, contextnav.MapRequest{GroupBy: "mode"})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"reference": 12, "tutorial": 3}, tileBlocks(mode), "an item refines its collection's point")

	// Containment: the Nordics are made of Norway, so the filter keeps the
	// files at no and none at de.
	nordics, err := contextnav.MapSummaryOf(ctx, f.src, contextnav.MapRequest{
		GroupBy: "channel", Where: []contextnav.AxisFilter{{Axis: "market", Value: "nordics"}},
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"docs": 9}, tileBlocks(nordics))
	assert.Equal(t, []contextnav.AxisFilter{{Axis: "market", Value: "nordics"}}, nordics.Where)

	market, err := contextnav.MapSummaryOf(ctx, f.src, contextnav.MapRequest{GroupBy: "market"})
	require.NoError(t, err)
	assert.Equal(t, "geo", market.Axis.Kind)
	assert.Equal(t, map[string]int{"no": 9, "de": 5, "": 1}, tileBlocks(market), "a file on no value of the axis has a tile of its own")
	assert.Empty(t, market.Tiles[len(market.Tiles)-1].Value, "the unset tile comes last")
	require.NotNil(t, market.Tiles[0].Place)
	assert.Equal(t, "Norway", market.Tiles[0].Place.Name)

	lifecycle, err := contextnav.MapSummaryOf(ctx, f.src, contextnav.MapRequest{GroupBy: "lifecycle"})
	require.NoError(t, err)
	order := []string{}
	for _, tile := range lifecycle.Tiles {
		order = append(order, tile.Value)
	}
	assert.Equal(t, []string{"preview", "current", "sunset", ""}, order, "an ordered axis draws in its declared order")

	// Two filters and a structure grouping.
	files, err := contextnav.MapSummaryOf(ctx, f.src, contextnav.MapRequest{
		GroupBy: "file", Where: []contextnav.AxisFilter{{Axis: "product", Value: "support"}, {Axis: "mode", Value: "reference"}},
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"docs/guide.md": 2, "docs/reference.md": 4, "app/en.json": 5}, tileBlocks(files))
	assert.Equal(t, contextnav.KindDocument, files.Tiles[0].Ref.Kind)

	byCollection, err := contextnav.MapSummaryOf(ctx, f.src, contextnav.MapRequest{
		Where: []contextnav.AxisFilter{{Axis: "collection", Value: "Docs"}},
	})
	require.NoError(t, err)
	assert.Equal(t, "collection", byCollection.GroupBy, "a filter alone slices by collection")
	assert.Equal(t, map[string]int{"Docs": 9}, tileBlocks(byCollection))
	assert.Equal(t, "support/docs", byCollection.Tiles[0].Point)

	none, err := contextnav.MapSummaryOf(ctx, f.src, contextnav.MapRequest{
		GroupBy: "brand", Where: []contextnav.AxisFilter{{Axis: "market", Value: "jp"}},
	})
	require.NoError(t, err)
	assert.Empty(t, none.Tiles)
	assert.Contains(t, none.Notes, "No file matches every filter.")
}

// The index and the resolver are two ways to one answer: a slice read from
// the table filled at extraction equals the slice resolved file by file, and
// an index filled under other governance is not read.
func TestMapSlice_IndexAndResolverAgree(t *testing.T) {
	f := newSliceFixture(t)
	ctx := t.Context()
	resolved := f.src
	resolved.CoordinateIndex = nil

	for _, req := range []contextnav.MapRequest{
		{GroupBy: "brand"},
		{GroupBy: "market", Where: []contextnav.AxisFilter{{Axis: "brand", Value: "northsea"}}},
		{GroupBy: "mode", Where: []contextnav.AxisFilter{{Axis: "market", Value: "europe"}, {Axis: "collection", Value: "Docs"}}},
		{GroupBy: "file", Where: []contextnav.AxisFilter{{Axis: "file", Value: "app/en.json"}}},
		{GroupBy: "collection", Where: []contextnav.AxisFilter{{Axis: "market", Value: ""}}},
		{GroupBy: "file", Where: []contextnav.AxisFilter{{Axis: "lifecycle", Value: ""}, {Axis: "brand", Value: "acme"}}},
	} {
		fromIndex, err := contextnav.MapSummaryOf(ctx, f.src, req)
		require.NoError(t, err)
		fromRecipe, err := contextnav.MapSummaryOf(ctx, resolved, req)
		require.NoError(t, err)
		assert.Equal(t, fromRecipe, fromIndex, "%+v", req)
	}

	digest, files, err := f.db.Coordinates().CoordinateState(ctx)
	require.NoError(t, err)
	assert.Equal(t, 5, files)
	assert.Equal(t, f.src.Coordinates.CoordinateDigest(), digest)

	// The recipe moves the App collection to another market after
	// extraction: the table still holds de, and the answer follows the
	// recipe.
	moved := *f.proj
	moved.Collections = append([]project.Collection(nil), f.proj.Collections...)
	moved.Collections[1].Coordinates = map[string]string{"market": "se", "lifecycle": "sunset"}
	f.src.Coordinates = contextnav.NewRecipeCoordinates(&moved, "")
	ans, err := contextnav.MapSummaryOf(ctx, f.src, contextnav.MapRequest{GroupBy: "market"})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"no": 9, "se": 5, "": 1}, tileBlocks(ans))
}

// An empty filter value keeps the files on no value of the axis, the files of
// the slice's "not set" tile, on the index and through the resolver alike.
func TestMapSlice_FiltersTheFilesOnNoValue(t *testing.T) {
	f := newSliceFixture(t)
	ctx := t.Context()
	resolved := f.src
	resolved.CoordinateIndex = nil

	for name, src := range map[string]contextnav.Sources{"index": f.src, "resolver": resolved} {
		unset, err := contextnav.MapSummaryOf(ctx, src, contextnav.MapRequest{
			GroupBy: "file", Where: []contextnav.AxisFilter{{Axis: "market", Value: ""}},
		})
		require.NoError(t, err, name)
		assert.Equal(t, map[string]int{"notes/a.md": 1}, tileBlocks(unset), "%s: the file the market tile calls not set", name)
		assert.Equal(t, []contextnav.AxisFilter{{Axis: "market", Value: ""}}, unset.Where, name)

		// A file the defaults place on the axis is never unset on it.
		brand, err := contextnav.MapSummaryOf(ctx, src, contextnav.MapRequest{
			GroupBy: "file", Where: []contextnav.AxisFilter{{Axis: "brand", Value: ""}},
		})
		require.NoError(t, err, name)
		assert.Empty(t, brand.Tiles, name)
	}

	_, err := contextnav.MapSummaryOf(ctx, f.src, contextnav.MapRequest{
		GroupBy: "file", Where: []contextnav.AxisFilter{{Axis: "collection", Value: ""}},
	})
	require.ErrorContains(t, err, "every file has a collection")
}

package store

import (
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// The statement calls a block a heading where a passage draws one.
func TestHeadingsAbove_AHeadingIsWhatAPassageCallsOne(t *testing.T) {
	s, err := NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	ctx := t.Context()
	p := &platstore.Project{Name: "Headings", DefaultSourceLanguage: "en"}
	require.NoError(t, s.CreateProject(ctx, p))

	roles := []string{"", model.RoleHeading, model.RoleTitle, model.RoleParagraph, model.RoleListItem, model.RoleCaption,
		model.RoleTableCell, model.RoleTableHeader, model.RoleCode, model.RoleFootnote, "something-new"}
	types := []string{"", "heading", "Title", "h1", "h6", "p", "li", "button", "td", "code", "admonition-title", "docusaurus-admonition-title", "property"}
	for _, role := range roles {
		for _, typ := range types {
			above := &model.Block{ID: "h", Name: "h", Type: typ}
			above.SetSourceText("Prices")
			if role != "" {
				above.SetStructure(&model.StructureAnnotation{Role: role})
			}
			below := &model.Block{ID: "p", Name: "p"}
			below.SetSourceText("Adult")
			item := "doc-" + role + "-" + typ
			above.ID, below.ID = item+"-h", item+"-p"
			blocks := []*model.Block{above, below}
			require.NoError(t, s.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: item, Format: "html", ItemType: "file"}))
			require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", item, blocks))
			require.NoError(t, s.SetBlockOrder(ctx, p.ID, "main", item, platstore.DocumentOrderKeys(blocks)))

			got, err := s.HeadingsAbove(ctx, p.ID, "", []string{below.ID, "no such block"})
			require.NoError(t, err)
			require.Len(t, got, 1)
			want := ""
			if is, _ := passage.RoleOf(above); is == passage.RoleHeading {
				want = "Prices"
			}
			assert.Equal(t, want, model.RunsText(got[below.ID].Runs), "role %q, type %q", role, typ)
			assert.Equal(t, "html", got[below.ID].Format)
		}
	}
}

// A text stands under the heading nearest above it, and never under one that
// comes after it or stands in another document.
func TestHeadingsAbove_TheNearestOneAbove(t *testing.T) {
	s, err := NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	ctx := t.Context()
	p := &platstore.Project{Name: "Headings", DefaultSourceLanguage: "en"}
	require.NoError(t, s.CreateProject(ctx, p))

	named := map[string]string{} // the store gives each block its id
	store := func(item string, texts ...string) {
		blocks := make([]*model.Block, len(texts))
		for i, text := range texts {
			b := &model.Block{ID: item + "/" + text, Name: text, Type: "p"}
			if text[0] == '#' {
				b.Type = "heading"
			}
			b.SetSourceText(text)
			blocks[i] = b
		}
		require.NoError(t, s.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: item, Format: "html", ItemType: "file"}))
		require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", item, blocks))
		require.NoError(t, s.SetBlockOrder(ctx, p.ID, "main", item, platstore.DocumentOrderKeys(blocks)))
		for _, b := range blocks {
			named[b.ID] = item + "/" + b.Name
		}
	}
	store("a", "intro", "#Berths", "north", "#Prices", "adult", "child", "#Hours", "monday")
	store("b", "#Notes", "one")

	got, err := s.HeadingsAbove(ctx, p.ID, "main", slices.Collect(maps.Keys(named)))
	require.NoError(t, err)
	under := make(map[string]string, len(got))
	for id, h := range got {
		under[named[id]] = model.RunsText(h.Runs)
	}
	assert.Equal(t, map[string]string{
		"a/intro": "", "a/#Berths": "", "a/north": "#Berths",
		"a/#Prices": "#Berths", "a/adult": "#Prices", "a/child": "#Prices",
		"a/#Hours": "#Prices", "a/monday": "#Hours",
		"b/#Notes": "", "b/one": "#Notes",
	}, under)
}

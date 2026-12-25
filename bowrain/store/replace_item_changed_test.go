package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/model"
)

// A replacement says whether the item's texts to translate changed, in the
// store that replaces in one transaction and in the one that replaces in
// steps. An upload and a fetch start work on that answer alone.
func TestReplaceItem_ReportsWhetherATextChanged(t *testing.T) {
	pg, err := bstore.NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	lite, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "store.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = lite.Close() })

	text := func(name, source string) *model.Block {
		b := &model.Block{Name: name, Translatable: true}
		b.SetSourceText(source)
		return b
	}
	link := func(name, href string) *model.Block {
		b := &model.Block{Name: name, Translatable: true}
		b.SetSourceRuns([]model.Run{
			model.TextR("Read the "),
			model.PcOpenR(model.PcOpenRun{ID: "1", Type: "link:hyperlink", Data: `<a href="` + href + `">`, Attrs: map[string]string{"href": href}}),
			model.TextR("guide"),
			model.PcCloseR(model.PcCloseRun{ID: "1", Type: "link:hyperlink", Data: "</a>"}),
		})
		return b
	}
	code := func(name, source string) *model.Block {
		b := text(name, source)
		b.Translatable = false
		return b
	}
	described := func(b *model.Block, note string) *model.Block {
		b.Properties = map[string]string{"description": note}
		return b
	}

	for name, s := range map[string]interface {
		platstore.ItemWriter
		platstore.ProjectStore
	}{"one transaction": pg, "in steps": lite} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			p := &platstore.Project{Name: "Changed", DefaultSourceLanguage: model.LocaleEnglish}
			require.NoError(t, s.CreateProject(ctx, p))
			// Each read replaces the one before it.
			for _, read := range []struct {
				what    string
				blocks  []*model.Block
				changed bool
				removed int
			}{
				{"the first read", []*model.Block{text("a", "Welcome"), link("b", "/old"), code("c", "x = 1")}, true, 0},
				{"the same file", []*model.Block{text("a", "Welcome"), link("b", "/old"), code("c", "x = 1")}, false, 0},
				{"the same texts in another order", []*model.Block{link("b", "/old"), code("c", "x = 1"), text("a", "Welcome")}, false, 0},
				{"a note to the translator", []*model.Block{link("b", "/old"), code("c", "x = 1"), described(text("a", "Welcome"), "On the front page")}, false, 0},
				{"a block nobody translates", []*model.Block{link("b", "/old"), code("c", "x = 2"), text("a", "Welcome")}, false, 0},
				{"a link's address", []*model.Block{link("b", "/new"), code("c", "x = 2"), text("a", "Welcome")}, true, 0},
				{"a wording", []*model.Block{link("b", "/new"), code("c", "x = 2"), text("a", "Welcome back")}, true, 0},
				{"a new text", []*model.Block{link("b", "/new"), code("c", "x = 2"), text("a", "Welcome back"), text("d", "Sign in")}, true, 0},
				{"a text that is gone", []*model.Block{link("b", "/new"), code("c", "x = 2"), text("a", "Welcome back")}, true, 1},
				{"a block that is now translated", []*model.Block{link("b", "/new"), text("c", "x = 2"), text("a", "Welcome back")}, true, 0},
				{"the same file again", []*model.Block{link("b", "/new"), text("c", "x = 2"), text("a", "Welcome back")}, false, 0},
				{"an empty file", nil, true, 3},
				{"an empty file again", nil, false, 0},
			} {
				got, err := platstore.ReplaceItem(ctx, s, p.ID, "main",
					&platstore.Item{Name: "guide.html", Format: "html", ItemType: "file"}, read.blocks, nil)
				require.NoError(t, err, read.what)
				assert.Equal(t, platstore.Replaced{Removed: read.removed, Changed: read.changed}, got, read.what)
			}
		})
	}
}

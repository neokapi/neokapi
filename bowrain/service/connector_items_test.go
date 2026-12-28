package service

// Connector ingest must write the same item bookkeeping every other ingest
// venue writes (editor upload, sync push, desktop): an item row per fetched
// ContentItem plus item-scoped blocks. Blocks stored item-less were invisible
// to the item-scoped dashboard stats, the convergence derive/produce steps
// (jobs are per item), and forge delivery — the Journey-C "Up to date over
// five untranslated blocks" drill. SQLite-backed so it runs without Docker.

import (
	"context"
	"errors"
	"testing"

	venueconn "github.com/neokapi/neokapi/core/venue/connector"

	"github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// freshItemsConnector builds its ContentItems anew on every Fetch/List — the
// behavior of real file/git connectors, which re-read their source (the store
// remaps reader block IDs in place, so reusing pointers would leak the
// remapped IDs into the next fetch).
type freshItemsConnector struct {
	id   string
	make func() []*connector.ContentItem
}

func (c *freshItemsConnector) ID() string                   { return c.id }
func (c *freshItemsConnector) Name() string                 { return "test" }
func (c *freshItemsConnector) Category() venueconn.Category { return venueconn.CategoryFile }
func (c *freshItemsConnector) Fetch(_ context.Context, _ connector.FetchOptions) ([]*connector.ContentItem, error) {
	return c.make(), nil
}
func (c *freshItemsConnector) List(_ context.Context) ([]*connector.ContentItem, error) {
	return c.make(), nil
}
func (c *freshItemsConnector) Status(_ context.Context) (*venueconn.SyncStatus, error) {
	return &venueconn.SyncStatus{ConnectorID: c.id}, nil
}
func (c *freshItemsConnector) Configure(_ map[string]string) error { return nil }
func (c *freshItemsConnector) Close() error                        { return nil }

func TestConnectorServiceFetch_CreatesItemBookkeeping(t *testing.T) {
	cs, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "content.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	ctx := t.Context()

	p := &store.Project{
		Name:                  "journey-c",
		DefaultSourceLanguage: model.LocaleEnglish,
		TargetLanguages:       []model.LocaleID{model.LocaleFrench},
	}
	require.NoError(t, cs.CreateProject(ctx, p))

	// Two files with a COLLIDING format-reader block ID ("greeting"): per-file
	// reader IDs are only unique within their file, so item-less storage
	// silently clobbered one file's block with the other's. Items are built
	// FRESH per Fetch, like a real connector re-reading its source.
	reg := connector.NewRegistry()
	reg.Register("test", venueconn.CategoryFile, func(config map[string]string) (connector.IntegrationConnector, error) {
		return &freshItemsConnector{
			id: "test-1",
			make: func() []*connector.ContentItem {
				return []*connector.ContentItem{
					{
						ID: "locales/en/app.json", Name: "app.json", Path: "locales/en/app.json", Format: "json",
						Blocks: []*model.Block{
							model.NewBlock("greeting", "Hello from the app"),
							model.NewBlock("farewell", "Goodbye from the app"),
						},
					},
					{
						ID: "locales/en/home.json", Name: "home.json", Path: "locales/en/home.json", Format: "json",
						Blocks: []*model.Block{
							model.NewBlock("greeting", "Welcome home"),
						},
					},
				}
			},
		}, nil
	})

	svc := NewConnectorService(cs, reg)
	_, err = svc.AddConnector("ws-a", "test", nil)
	require.NoError(t, err)

	fetched, err := svc.Fetch(ctx, "ws-a", "test-1", p.ID, connector.FetchOptions{})
	require.NoError(t, err)
	require.Len(t, fetched, 2)

	// Item rows exist, named by source-relative path.
	items, err := cs.ListItems(ctx, p.ID, "main")
	require.NoError(t, err)
	require.Len(t, items, 2, "each fetched file gets an item row")
	names := []string{items[0].Name, items[1].Name}
	assert.ElementsMatch(t, []string{"locales/en/app.json", "locales/en/home.json"}, names)

	// All three blocks stored, scoped per item — no cross-file reader-ID clobber.
	appBlocks, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: p.ID, Stream: "main", ItemName: "locales/en/app.json"})
	require.NoError(t, err)
	assert.Len(t, appBlocks, 2)
	homeBlocks, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: p.ID, Stream: "main", ItemName: "locales/en/home.json"})
	require.NoError(t, err)
	require.Len(t, homeBlocks, 1)
	assert.Equal(t, "Welcome home", homeBlocks[0].Block.SourceText())

	// The item-scoped stats path — what the convergence derive reads — sees
	// every ingested block.
	stats, err := cs.GetBlockStats(ctx, p.ID, "main")
	require.NoError(t, err)
	assert.Len(t, stats, 3)

	// Re-fetching is idempotent: same items, same blocks, no duplicates.
	_, err = svc.Fetch(ctx, "ws-a", "test-1", p.ID, connector.FetchOptions{})
	require.NoError(t, err)
	all, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: p.ID, Stream: "main"})
	require.NoError(t, err)
	assert.Len(t, all, 3)
	items, err = cs.ListItems(ctx, p.ID, "main")
	require.NoError(t, err)
	assert.Len(t, items, 2)
}

// A fetch makes each fetched file's blocks the item's whole block set. A block
// the file no longer has is removed, the blocks it still has keep their rows,
// and a file that reads to no blocks leaves its item with none.
func TestConnectorServiceFetch_RemovesTheBlocksAFileNoLongerHas(t *testing.T) {
	cs, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "content.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	ctx := t.Context()

	p := &store.Project{
		Name:                  "refetch",
		DefaultSourceLanguage: model.LocaleEnglish,
		TargetLanguages:       []model.LocaleID{model.LocaleFrench},
	}
	require.NoError(t, cs.CreateProject(ctx, p))

	round := 0
	reg := connector.NewRegistry()
	reg.Register("test", venueconn.CategoryFile, func(config map[string]string) (connector.IntegrationConnector, error) {
		return &freshItemsConnector{
			id: "test-1",
			make: func() []*connector.ContentItem {
				app := []*model.Block{model.NewBlock("greeting", "Hello from the app")}
				home := []*model.Block{}
				if round == 0 {
					app = append(app, model.NewBlock("farewell", "Goodbye from the app"))
					home = append(home, model.NewBlock("greeting", "Welcome home"))
				}
				return []*connector.ContentItem{
					{ID: "locales/en/app.json", Path: "locales/en/app.json", Format: "json", Blocks: app},
					{ID: "locales/en/home.json", Path: "locales/en/home.json", Format: "json", Blocks: home},
				}
			},
		}, nil
	})

	svc := NewConnectorService(cs, reg)
	_, err = svc.AddConnector("ws-a", "test", nil)
	require.NoError(t, err)

	blocksOf := func(item string) []string {
		got, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: p.ID, Stream: "main", ItemName: item})
		require.NoError(t, err)
		rows := make([]string, 0, len(got))
		for _, sb := range got {
			rows = append(rows, sb.SourceID+"="+sb.Block.ID)
		}
		return rows
	}

	_, err = svc.Fetch(ctx, "ws-a", "test-1", p.ID, connector.FetchOptions{})
	require.NoError(t, err)
	first := blocksOf("locales/en/app.json")
	require.Len(t, first, 2)
	require.Len(t, blocksOf("locales/en/home.json"), 1)

	round = 1
	_, err = svc.Fetch(ctx, "ws-a", "test-1", p.ID, connector.FetchOptions{})
	require.NoError(t, err)
	second := blocksOf("locales/en/app.json")
	require.Len(t, second, 1, "the farewell block is gone")
	assert.Contains(t, first, second[0], "the greeting keeps its row")
	assert.Empty(t, blocksOf("locales/en/home.json"), "a file that reads to nothing keeps no block")
}

// refusingStore fails to store one item.
type refusingStore struct {
	*sqlitestore.SQLiteStore
	refuse string
}

func (s *refusingStore) StoreItem(ctx context.Context, projectID, stream string, item *store.Item) error {
	if item.Name == s.refuse {
		return errors.New("the store is busy")
	}
	return s.SQLiteStore.StoreItem(ctx, projectID, stream, item)
}

// A fetch tells which items' texts it changed, once for each change: a fetch of
// the same content names none, and one that fails partway names what it stored,
// since the next fetch finds those items unchanged.
func TestConnectorServiceFetch_TellsWhatItChanged(t *testing.T) {
	lite, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "content.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = lite.Close() })
	ctx := t.Context()
	p := &store.Project{Name: "site", DefaultSourceLanguage: model.LocaleEnglish}
	require.NoError(t, lite.CreateProject(ctx, p))

	home := "Welcome"
	cs := &refusingStore{SQLiteStore: lite, refuse: "pages/pricing"}
	svc := NewConnectorService(cs, connector.NewRegistry())
	svc.Activate("ws", &freshItemsConnector{id: "site", make: func() []*connector.ContentItem {
		return []*connector.ContentItem{
			{Path: "pages/home", Format: "html", Blocks: []*model.Block{model.NewBlock("p1", home)}},
			{Path: "pages/empty", Format: "html"},
			{Path: "pages/pricing", Format: "html", Blocks: []*model.Block{model.NewBlock("p1", "Pricing")}},
		}
	}}, p.ID)
	var told [][]string
	var complete []bool
	svc.SetFetched(func(_ context.Context, f Fetched) {
		assert.Equal(t, "ws", f.WorkspaceID)
		assert.Equal(t, "site", f.ConnectorID)
		assert.Equal(t, p.ID, f.ProjectID)
		assert.Equal(t, "main", f.Stream)
		told = append(told, f.Changed)
		complete = append(complete, f.Complete)
	})
	fetch := func() error {
		_, err := svc.Fetch(ctx, "ws", "site", p.ID, connector.FetchOptions{})
		return err
	}

	require.Error(t, fetch(), "the second page does not store")
	cs.refuse = ""
	require.NoError(t, fetch())
	require.NoError(t, fetch())
	home = "Welcome back"
	require.NoError(t, fetch())
	assert.Equal(t, [][]string{{"pages/home"}, {"pages/pricing"}, nil, {"pages/home"}}, told)
	assert.Equal(t, []bool{false, true, true, true}, complete, "the first one failed partway")

	// A sync returns the names, for the event of the caller, and tells no one.
	home = "Welcome home"
	read, changed, err := svc.Sync(ctx, "ws", "site", p.ID)
	require.NoError(t, err)
	assert.Equal(t, 3, read)
	assert.Equal(t, []string{"pages/home"}, changed)
	assert.Len(t, told, 4)
	home, cs.refuse = "Hello", "pages/pricing"
	_, changed, err = svc.Sync(ctx, "ws", "site", p.ID)
	require.Error(t, err)
	assert.Equal(t, []string{"pages/home"}, changed)
}

// What runs around storing gets every item before the first one is stored, and
// afterwards the ones whose texts changed, also when the fetch stopped partway.
// When it returns an error nothing is stored.
func TestConnectorServiceFetch_CallsStoringAroundTheStore(t *testing.T) {
	lite, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "content.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = lite.Close() })
	ctx := t.Context()
	p := &store.Project{Name: "site", DefaultSourceLanguage: model.LocaleEnglish}
	require.NoError(t, lite.CreateProject(ctx, p))
	cs := &refusingStore{SQLiteStore: lite, refuse: "pages/pricing"}
	svc := NewConnectorService(cs, connector.NewRegistry())
	svc.Activate("ws", &freshItemsConnector{id: "site", make: func() []*connector.ContentItem {
		return []*connector.ContentItem{
			{Path: "pages/home", Format: "html", Blocks: []*model.Block{model.NewBlock("p1", "Welcome")}},
			{Path: "pages/pricing", Format: "html", Blocks: []*model.Block{model.NewBlock("p1", "Pricing")}},
		}
	}}, p.ID)
	stored := func() []*store.Item {
		t.Helper()
		items, err := lite.ListItems(ctx, p.ID, "main")
		require.NoError(t, err)
		return items
	}

	refuse := errors.New("not now")
	svc.SetStoring(func(context.Context, Storing) (StoredFunc, error) { return nil, refuse })
	_, _, err = svc.Sync(ctx, "ws", "site", p.ID)
	require.ErrorIs(t, err, refuse)
	assert.Empty(t, stored())

	var changed []string
	svc.SetStoring(func(_ context.Context, f Storing) (StoredFunc, error) {
		assert.Equal(t, Storing{WorkspaceID: "ws", ConnectorID: "site", ProjectID: p.ID, Stream: "main",
			Items: []string{"pages/home", "pages/pricing"}}, f)
		assert.Empty(t, stored())
		return func(_ context.Context, names []string) error {
			changed = names
			return nil
		}, nil
	})
	_, _, err = svc.Sync(ctx, "ws", "site", p.ID)
	require.Error(t, err, "the second page does not store")
	assert.Equal(t, []string{"pages/home"}, changed)
}

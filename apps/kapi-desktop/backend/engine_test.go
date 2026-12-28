package backend

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/neokapi/neokapi/core/dataroot"
	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms/termtypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// storeProject scaffolds a saved project whose store already exists, and returns
// its tab and root. The projects of these tests share a name, so each test gets a
// workspace of its own.
func storeProject(t *testing.T, app *App) (*TabInfo, string) {
	t.Helper()
	devenvtest.DataRoot(t)
	root := t.TempDir()
	path := filepath.Join(root, project.RecipeFileName)
	require.NoError(t, project.Save(path, &project.KapiProject{Version: project.CurrentVersion, Name: "Engine"}))

	tab, err := app.OpenProject(path)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })
	return tab, root
}

// Run-scoped Apps must borrow the engine's project stores. Separate connection
// pools for one database cannot share the in-process write gate and may starve
// review writes. The run, tab and review loop must use the same store handle.
func TestBorrowEngine_RunAppReachesTheTabsStore(t *testing.T) {
	app := newTestApp(t)
	tab, root := storeProject(t, app)

	fromTab, err := app.projectStore(app.getOpenProject(tab.ID))
	require.NoError(t, err)

	run := app.newProjectEngine(app.getOpenProject(tab.ID))
	fromRun, err := run.ProjectDB(context.Background(), root)
	require.NoError(t, err)

	assert.Same(t, fromTab, fromRun, "a run reads and writes the tab's handle")
	assert.Same(t, fromTab.Memory(), fromRun.Memory())
	assert.Same(t, fromTab.Work(), fromRun.Work())
}

// The checks App is a second App for a real reason — it owns the document cache
// a checks run opens — but it is not a second store owner.
func TestChecksApp_BorrowsTheEnginesStores(t *testing.T) {
	app := newTestApp(t)
	tab, root := storeProject(t, app)

	fromTab, err := app.projectStore(app.getOpenProject(tab.ID))
	require.NoError(t, err)

	app.checksMu.Lock()
	checks := app.checksCLI()
	app.checksMu.Unlock()
	fromChecks, err := checks.ProjectDB(context.Background(), root)
	require.NoError(t, err)

	assert.Same(t, fromTab, fromChecks)
}

// Service teardown releases the project stores. Nothing else may: every other
// host.App the desktop builds borrows these handles.
func TestServiceShutdown_ReleasesTheProjectStores(t *testing.T) {
	app := newTestApp(t)
	tab, _ := storeProject(t, app)
	db, err := app.projectStore(app.getOpenProject(tab.ID))
	require.NoError(t, err)
	require.NotNil(t, db.Raw())

	require.NoError(t, app.ServiceShutdown())
	assert.Nil(t, db.Raw(), "the store's pool is released on the way out")
}

// A project gets its first term while its tab is open, when a person keeps a
// suggestion. The next read of the handles finds it, and later reads keep it.
func TestGetProjectHandles_FindsTheFirstTermOfAnOpenProject(t *testing.T) {
	app := newTestApp(t)
	tab, _ := storeProject(t, app)
	db, err := app.projectStore(app.getOpenProject(tab.ID))
	require.NoError(t, err)
	require.Empty(t, app.GetProjectHandles(tab.ID).TermsHandle)

	require.NoError(t, db.Terms().AddConcept(t.Context(), termtypes.Concept{
		ID: "sign-in", Terms: []termtypes.Term{{Text: "sign in", Locale: "en", Status: model.TermPreferred}},
	}))
	h := app.GetProjectHandles(tab.ID)
	require.NotEmpty(t, h.TermsHandle)
	assert.Empty(t, h.MemoryHandle)
	assert.Equal(t, 1, app.SearchTerms(h.TermsHandle, "", "", "", 0, 10).TotalCount)
	assert.Equal(t, h, app.GetProjectHandles(tab.ID))
}

// A borrowed handle is forgotten on Close, not closed: a project's content
// memory and terms are two schemas of one store, so closing either through the
// handle store would take the block cache and the working set with it.
func TestHandleStore_AdoptedHandlesAreNotClosed(t *testing.T) {
	app := newTestApp(t)
	tab, _ := storeProject(t, app)
	db, err := app.projectStore(app.getOpenProject(tab.ID))
	require.NoError(t, err)
	require.NoError(t, db.Memory().Add(t.Context(), sampleMemoryEntry()))

	op := app.getOpenProject(tab.ID)
	app.autoOpenProjectResources(op)
	require.NotEmpty(t, op.memoryHandle, "a store holding entries yields a handle")

	require.NoError(t, app.memoryHandles.Close(op.memoryHandle))
	_, ok := app.memoryHandles.Get(op.memoryHandle)
	assert.False(t, ok, "the handle is forgotten")

	// The store behind it is untouched: the engine still owns the pool.
	n, cerr := db.Memory().Count(t.Context())
	require.NoError(t, cerr, "closing a borrowed handle must not close the pool")
	assert.Equal(t, 1, n)
}

// Recovering a PROJECT store moves the whole file aside — every subsystem at
// once, the documented trade of merging them — and releases the handle first, so
// the replacement is not written through a pool sitting on the moved inode.
func TestRecoverResource_ProjectStoreReleasesTheHandle(t *testing.T) {
	app := newTestApp(t)
	tab, root := storeProject(t, app)
	db, err := app.projectStore(app.getOpenProject(tab.ID))
	require.NoError(t, err)
	require.NotNil(t, db.Raw())

	storePath := project.LayoutAt(root).StorePath()
	bak, err := app.RecoverResource(storePath)
	require.NoError(t, err)

	assert.Equal(t, storePath+".bak", bak)
	assert.NoFileExists(t, storePath)
	assert.FileExists(t, bak)
	assert.Nil(t, db.Raw(), "the handle is released before the move")

	// And the project opens again, on a fresh handle over a fresh store.
	reopened, err := app.projectStore(app.getOpenProject(tab.ID))
	require.NoError(t, err)
	assert.NotSame(t, db, reopened)
	assert.FileExists(t, storePath)
}

// A standalone store keeps the per-file behaviour: it is one content memory or
// one terms store, nothing else rides on it, and no project handle is involved.
func TestRecoverResource_StandaloneStoreMovesOnlyItsOwnFile(t *testing.T) {
	app := newTestApp(t)
	path := filepath.Join(t.TempDir(), "corp.db")
	require.NoError(t, os.WriteFile(path, []byte("not a database"), 0o644))

	bak, err := app.RecoverResource(path)
	require.NoError(t, err)
	assert.Equal(t, path+".bak", bak)
	assert.NoFileExists(t, path)
	assert.FileExists(t, bak)
}

// projectStoreRoot must recognize a project's own store and nothing else: a
// named store that happens to be called store.db is still standalone.
func TestProjectStoreRoot(t *testing.T) {
	checkout := t.TempDir()
	require.NoError(t, project.EnsureLayout(project.LayoutAt(checkout)))
	layout := project.LayoutAt(checkout)
	root, ok := projectStoreRoot(layout.StorePath())
	assert.True(t, ok)
	assert.Equal(t, dataroot.NormalizePath(checkout), root)

	_, ok = projectStoreRoot(filepath.Join(layout.LocalStateDir(), project.StoreFileName))
	assert.False(t, ok, "the store sits under work/, not at the top of the state directory")

	_, ok = projectStoreRoot(filepath.Join(checkout, project.StateDirName, project.WorkDirName, project.StoreFileName))
	assert.False(t, ok, "a store inside a checkout is not the project's")

	_, ok = projectStoreRoot(filepath.Join("/p", "stores", project.StoreFileName))
	assert.False(t, ok, "the store must sit in the state directory's work dir")

	_, ok = projectStoreRoot(filepath.Join("/p", project.StateDirName, project.WorkDirName, "corp.db"))
	assert.False(t, ok, "a differently-named file under work/ is not the project store")
}

func sampleMemoryEntry() memory.Entry {
	return memory.Entry{
		ID:          "e1",
		HintSrcLang: "en",
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: "Hello"}}},
			"fr": {{Text: &model.TextRun{Text: "Bonjour"}}},
		},
	}
}

func TestServiceShutdownStopsOpenTabWatchers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		app := newTestApp(t)
		dir := t.TempDir()
		op := &openProject{ID: "tab", Path: filepath.Join(dir, project.RecipeFileName)}
		events := make(chan string, 2)
		InjectEventSink(app, func(name string, _ any) { events <- name })
		app.startWatcher(op)
		defer op.watcher.stop()
		synctest.Wait()

		require.NoError(t, os.WriteFile(filepath.Join(dir, "before.txt"), []byte("before"), 0o600))
		time.Sleep(3 * time.Second)
		synctest.Wait()
		require.Len(t, events, 1)
		require.Equal(t, "project-files-changed", <-events)

		require.NoError(t, app.ServiceShutdown())
		require.NoError(t, os.WriteFile(filepath.Join(dir, "after.txt"), []byte("after"), 0o600))
		time.Sleep(3 * time.Second)
		synctest.Wait()
		require.Empty(t, events)
	})
}

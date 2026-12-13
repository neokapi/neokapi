package host

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// storeRoot scaffolds a project directory the store can be opened for.
func storeRoot(t *testing.T) string {
	t.Helper()
	devenvtest.DataRoot(t)
	root := t.TempDir()
	require.NoError(t, project.EnsureLayout(project.Layout{
		Root: root, StateDir: filepath.Join(root, project.StateDirName),
	}))
	return root
}

// One App, one project, one handle — however many times it is asked for. Two
// handles would be two connection pools on one SQLite file, which is exactly the
// arrangement the merged store exists to remove: nothing in this process could
// then serialize the two sets of writers against each other.
func TestProjectDB_OneHandlePerRoot(t *testing.T) {
	a := &App{}
	defer a.Shutdown()
	root := storeRoot(t)

	first, err := a.ProjectDB(t.Context(), root)
	require.NoError(t, err)
	second, err := a.ProjectDB(t.Context(), root)
	require.NoError(t, err)
	assert.Same(t, first, second, "the handle is memoized per project root")

	// And the subsystem handles come off the one pool.
	assert.Same(t, first.Memory(), second.Memory())
	assert.Same(t, first.Terms(), second.Terms())
	assert.Same(t, first.Work(), second.Work())
}

// A path that names the same directory differently must not open a second
// handle: the memo is keyed by the resolved root, not by the string.
func TestProjectDB_KeyedByResolvedRoot(t *testing.T) {
	a := &App{}
	defer a.Shutdown()
	root := storeRoot(t)

	first, err := a.ProjectDB(t.Context(), root)
	require.NoError(t, err)
	second, err := a.ProjectDB(t.Context(), filepath.Join(root, "sub", ".."))
	require.NoError(t, err)
	assert.Same(t, first, second, "a differently-spelled path is the same project")
}

// Two projects are two handles. The memo must key on the root, not collapse
// every project in a process onto one store.
func TestProjectDB_DistinctRootsGetDistinctHandles(t *testing.T) {
	a := &App{}
	defer a.Shutdown()

	one, err := a.ProjectDB(t.Context(), storeRoot(t))
	require.NoError(t, err)
	two, err := a.ProjectDB(t.Context(), storeRoot(t))
	require.NoError(t, err)
	assert.NotSame(t, one, two)
}

// A convergence pass clones the App once per locale and runs them concurrently.
// Every worker must land on the parent's handle: a worker opening its own would
// put a second pool on `.kapi/work/store.db` for the duration of the pass, and the
// per-locale writes would contend with each other through the filesystem instead
// of through one process's writer.
//
// The clone pre-seeds the holder the way it pre-seeds the plugin runtime, so
// this also pins that a NEW App field of this kind must be shared rather than
// owned — the accounting TestConvergeWorker_CoversEveryAppField enforces.
func TestProjectDB_SharedAcrossConvergeWorkers(t *testing.T) {
	a := &App{}
	defer a.Shutdown()
	root := storeRoot(t)

	parent, err := a.ProjectDB(t.Context(), root)
	require.NoError(t, err)

	locales := []string{"fr", "de", "nb", "ja", "es", "it", "pt", "nl"}
	handles := make([]*projectdb.DB, len(locales))
	errs := make([]error, len(locales))
	var wg sync.WaitGroup
	for i, locale := range locales {
		wg.Go(func() {
			worker := a.convergeWorker(locale, newConvergeTap(locale))
			db, werr := worker.ProjectDB(context.Background(), root)
			if werr != nil {
				errs[i] = werr
				return
			}
			handles[i] = db
		})
	}
	wg.Wait()

	for i, db := range handles {
		require.NoError(t, errs[i])
		assert.Same(t, parent, db, "worker %d (%s) must share the parent's handle", i, locales[i])
	}
}

// The same, without a parent handle to inherit: the workers race to be first.
// Exactly one open must win, because the holder — not the handle — is what the
// clone shares, and it is what serializes them.
func TestProjectDB_ConcurrentFirstOpenYieldsOneHandle(t *testing.T) {
	a := &App{}
	defer a.Shutdown()
	root := storeRoot(t)

	const workers = 8
	handles := make([]*projectdb.DB, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			worker := a.convergeWorker("fr", newConvergeTap("fr"))
			db, err := worker.ProjectDB(context.Background(), root)
			if err != nil {
				errs[i] = err
				return
			}
			handles[i] = db
		})
	}
	wg.Wait()

	for i := range workers {
		require.NoError(t, errs[i])
	}
	for i := 1; i < workers; i++ {
		assert.Same(t, handles[0], handles[i], "concurrent first opens must settle on one handle")
	}
}

// Shutdown closes what the App opened. Without this the desktop — which holds
// one App for the life of the process and opens a store per project the user
// visits — would accumulate connection pools until it ran out of file handles.
func TestProjectDB_ShutdownClosesEveryStore(t *testing.T) {
	a := &App{}
	rootA, rootB := storeRoot(t), storeRoot(t)

	dbA, err := a.ProjectDB(t.Context(), rootA)
	require.NoError(t, err)
	dbB, err := a.ProjectDB(t.Context(), rootB)
	require.NoError(t, err)

	a.Shutdown()

	assert.Nil(t, dbA.Raw(), "the pool is released")
	assert.Nil(t, dbB.Raw())

	// Idempotent: a second teardown after an early one must not panic.
	a.Shutdown()

	// And the App still works afterwards — Shutdown releases the stores, it does
	// not poison the accessor.
	reopened, err := a.ProjectDB(t.Context(), rootA)
	require.NoError(t, err)
	assert.NotNil(t, reopened.Raw())
	a.Shutdown()
}

// An empty root is a caller error, not a silently-skipped open: "there is no
// project" is a decision the caller makes before asking.
func TestProjectDB_EmptyRootIsAnError(t *testing.T) {
	a := &App{}
	defer a.Shutdown()
	_, err := a.ProjectDB(t.Context(), "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no project root")
}

// Opening does not inherit the caller's cancellation. The open runs every
// subsystem's migrations and seeds the working set, and the first caller happens
// to carry whichever context that command was cancelled with — a run cancelled
// before it started would otherwise fail with "context canceled" from the store
// layer, and could leave a half-migrated store for the next one.
func TestProjectDB_OpenSurvivesACancelledCaller(t *testing.T) {
	a := &App{}
	defer a.Shutdown()
	root := storeRoot(t)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	db, err := a.ProjectDB(ctx, root)
	require.NoError(t, err, "a cancelled caller must not leave the project unopenable")
	require.NotNil(t, db.Raw())
	assert.FileExists(t, project.LayoutAt(root).StorePath())
}

// A borrower reaches the owner's handle. An embedding host that must build a
// second App — the desktop builds one per run so per-run state stays owned —
// would otherwise put a second connection pool on `.kapi/work/store.db`, and the
// write gate, which is per pool, could no longer order the two sets of writers.
func TestShareProjectStores_BorrowerReachesTheSameHandle(t *testing.T) {
	owner := &App{}
	defer owner.Shutdown()
	root := storeRoot(t)

	borrower := &App{}
	owner.ShareProjectStores(borrower)

	fromBorrower, err := borrower.ProjectDB(t.Context(), root)
	require.NoError(t, err)
	fromOwner, err := owner.ProjectDB(t.Context(), root)
	require.NoError(t, err)
	assert.Same(t, fromOwner, fromBorrower, "one handle per project across both Apps")

	// And the direction is symmetric: a store the OWNER opened first is the one
	// the borrower gets, not merely the other way round.
	otherRoot := storeRoot(t)
	first, err := owner.ProjectDB(t.Context(), otherRoot)
	require.NoError(t, err)
	second, err := borrower.ProjectDB(t.Context(), otherRoot)
	require.NoError(t, err)
	assert.Same(t, first, second)
}

// Sharing is a no-op in the degenerate cases rather than a panic: a nil
// borrower, or an App handed to itself.
func TestShareProjectStores_IgnoresNilAndSelf(t *testing.T) {
	a := &App{}
	defer a.Shutdown()
	a.ShareProjectStores(nil)
	a.ShareProjectStores(a)

	db, err := a.ProjectDB(t.Context(), storeRoot(t))
	require.NoError(t, err)
	assert.NotNil(t, db.Raw())
}

// Closing one project's store leaves the others alone and lets the next open
// build a fresh handle. A host whose projects come and go inside one process —
// the desktop closing a tab, or renaming a sample's directory out from under
// itself — needs that, or the reopened project gets a handle on the old file.
func TestCloseProjectDB_ClosesOneAndReopensFresh(t *testing.T) {
	a := &App{}
	defer a.Shutdown()
	rootA, rootB := storeRoot(t), storeRoot(t)

	dbA, err := a.ProjectDB(t.Context(), rootA)
	require.NoError(t, err)
	dbB, err := a.ProjectDB(t.Context(), rootB)
	require.NoError(t, err)

	require.NoError(t, a.CloseProjectDB(rootA))
	assert.Nil(t, dbA.Raw(), "the closed project's pool is released")
	assert.NotNil(t, dbB.Raw(), "the other project is untouched")

	reopened, err := a.ProjectDB(t.Context(), rootA)
	require.NoError(t, err)
	assert.NotSame(t, dbA, reopened, "the next open builds a fresh handle")
	assert.NotNil(t, reopened.Raw())
}

// Closing a project this App never opened — or closing before anything has been
// opened at all — is not an error. Tab teardown runs on paths that may never
// have reached a store.
func TestCloseProjectDB_UnknownRootIsNotAnError(t *testing.T) {
	a := &App{}
	defer a.Shutdown()
	require.NoError(t, a.CloseProjectDB(storeRoot(t)))
	require.NoError(t, a.CloseProjectDB(""))
}

// Forgetting the projects under a directory closes their stores and removes
// them from the workspace, so a project seeded there again starts with an
// empty context: what the browser playground's reset needs before it clears
// the directory. A project elsewhere keeps its store and its context.
func TestForgetProjectsUnder_StartsTheProjectsThereAfresh(t *testing.T) {
	a := &App{}
	defer a.Shutdown()
	a.SetWorkspaceRoot(t.TempDir())
	ctx := t.Context()

	parent := t.TempDir()
	inside := filepath.Join(parent, "demo")
	outside := storeRoot(t)
	for _, root := range []string{inside, outside} {
		require.NoError(t, project.EnsureLayout(project.Layout{
			Root: root, StateDir: filepath.Join(root, project.StateDirName),
		}))
		require.NoError(t, os.WriteFile(filepath.Join(root, project.RecipeFileName),
			[]byte("version: v1\nname: "+filepath.Base(root)+"\n"), 0o644))
		p, err := a.Projector(ctx, root)
		require.NoError(t, err)
		require.NoError(t, p.Terms().AddConcept(ctx, termtypes.Concept{
			ID:    "c-dashboard",
			Terms: []termtypes.Term{{Text: "dashboard", Locale: model.LocaleEnglish}},
		}))
	}
	concepts := func(root string) int {
		db, err := a.ProjectDB(ctx, root)
		require.NoError(t, err)
		cs, err := db.Terms().Concepts(ctx)
		require.NoError(t, err)
		return len(cs)
	}
	before, err := a.ProjectDB(ctx, inside)
	require.NoError(t, err)
	kept, err := a.ProjectDB(ctx, outside)
	require.NoError(t, err)

	require.NoError(t, a.ForgetProjectsUnder(ctx, parent))
	assert.Nil(t, before.Raw(), "the project's store is closed")
	assert.NotNil(t, kept.Raw(), "a project outside the directory keeps its store")

	assert.Zero(t, concepts(inside), "the project opens again with an empty context")
	assert.Equal(t, 1, concepts(outside))
	require.NoError(t, a.ForgetProjectsUnder(ctx, t.TempDir()), "a directory holding no project is not an error")
}

// The workspace outlives the process that wrote it: in the browser the
// databases persist while the page's files do not, and a new page holds no
// store open. Forgetting the projects under a directory reaches the ones the
// workspace registers with a checkout there, so the project a previous page
// left begins again with an empty context rather than keeping it beside files
// that are gone.
func TestForgetProjectsUnder_ReachesProjectsNoStoreIsOpenOn(t *testing.T) {
	// Both Apps resolve the one workspace the data root holds, the way the
	// browser's engine does, and the second has opened nothing when it forgets.
	devenvtest.DataRoot(t)
	ctx := t.Context()
	parent := t.TempDir()
	inside := filepath.Join(parent, "demo")
	outside := storeRoot(t)
	seed := func(a *App, root string) {
		require.NoError(t, project.EnsureLayout(project.Layout{
			Root: root, StateDir: filepath.Join(root, project.StateDirName),
		}))
		require.NoError(t, os.WriteFile(filepath.Join(root, project.RecipeFileName),
			[]byte("version: v1\nname: "+filepath.Base(root)+"\n"), 0o644))
		p, err := a.Projector(ctx, root)
		require.NoError(t, err)
		require.NoError(t, p.Terms().AddConcept(ctx, termtypes.Concept{
			ID:    "c-dashboard",
			Terms: []termtypes.Term{{Text: "dashboard", Locale: model.LocaleEnglish}},
		}))
	}
	first := &App{}
	seed(first, inside)
	seed(first, outside)
	first.Shutdown()

	second := &App{}
	defer second.Shutdown()
	require.NoError(t, second.ForgetProjectsUnder(ctx, parent))

	concepts := func(root string) int {
		db, err := second.ProjectDB(ctx, root)
		require.NoError(t, err)
		cs, err := db.Terms().Concepts(ctx)
		require.NoError(t, err)
		return len(cs)
	}
	assert.Zero(t, concepts(inside), "the project a previous process left opens with an empty context")
	assert.Equal(t, 1, concepts(outside), "a project checked out elsewhere keeps its context")
}

// Two checkouts of one project share one context, and the project is forgotten
// whole: a reset under one checkout starts the project over at the other too.
// It is what lets a browser page that seeds the same sample in several
// directories begin each one from nothing.
func TestForgetProjectsUnder_ForgetsAProjectWhole(t *testing.T) {
	a := &App{}
	defer a.Shutdown()
	a.SetWorkspaceRoot(t.TempDir())
	ctx := t.Context()

	labs := t.TempDir()
	one := filepath.Join(labs, "lab-one")
	two := filepath.Join(labs, "lab-two")
	for _, root := range []string{one, two} {
		require.NoError(t, project.EnsureLayout(project.Layout{
			Root: root, StateDir: filepath.Join(root, project.StateDirName),
		}))
		require.NoError(t, os.WriteFile(filepath.Join(root, project.RecipeFileName),
			[]byte("version: v1\nname: sample\n"), 0o644))
	}
	p, err := a.Projector(ctx, one)
	require.NoError(t, err)
	require.NoError(t, p.Terms().AddConcept(ctx, termtypes.Concept{
		ID:    "c-dashboard",
		Terms: []termtypes.Term{{Text: "dashboard", Locale: model.LocaleEnglish}},
	}))
	concepts := func(root string) int {
		db, err := a.ProjectDB(ctx, root)
		require.NoError(t, err)
		cs, err := db.Terms().Concepts(ctx)
		require.NoError(t, err)
		return len(cs)
	}
	require.Equal(t, 1, concepts(two), "the second checkout reads the context the first wrote")

	require.NoError(t, a.ForgetProjectsUnder(ctx, one))
	assert.Zero(t, concepts(one))
	assert.Zero(t, concepts(two))
}

func TestShareProjectStores_KeepsAnExistingHolder(t *testing.T) {
	owner, borrower := &App{}, &App{}
	t.Cleanup(owner.Shutdown)
	t.Cleanup(borrower.Shutdown)
	root := storeRoot(t)
	db, err := borrower.ProjectDB(t.Context(), root)
	require.NoError(t, err)

	owner.ShareProjectStores(borrower)
	again, err := borrower.ProjectDB(t.Context(), root)
	require.NoError(t, err)
	require.Same(t, db, again)
}

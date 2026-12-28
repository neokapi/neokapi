package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"gopkg.in/yaml.v3"

	"github.com/neokapi/neokapi/core/axis"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/storage/graph"
	"github.com/neokapi/neokapi/terms"
)

// projectStores memoizes the open project stores an App is using: at most one
// per project root, however many times and from however many goroutines the
// commands running under that App ask for one.
//
// The holder is a pointer so a converge worker, a field-by-field copy, shares
// the parent's. Two copies each opening `work/store.db` in the checkout's state
// directory would be two connection pools on one SQLite file, the writer
// contention the merged store exists to remove.
type projectStores struct {
	mu        sync.Mutex
	checkouts map[string]*checkoutStore
	// graphs holds the property-graph handle bound to the workspace database. It
	// is memoized beside the stores rather than inside projectdb because the
	// graph implementation lives in the host module: core/projectdb is framework
	// code and the arrow only points the other way.
	graphs map[string]*graph.SQLiteGraphStore
	// keyed holds the writer of each project store opened by workspace key
	// alone, for a project with no checkout on this machine (ProjectorFor).
	keyed map[boundProject]*projector.Projector
	// admitted is the workspace's log as a checkout writes to it, every
	// append admitted (AdmittedLog).
	admitted func(*workspace.Workspace) *AdmittedLog

	// root is the workspace directory this App was told to use. Empty means the
	// machine account's default, resolved on first use so a test that sets
	// $KAPI_DATA_DIR after building an App still lands in its own directory.
	root string
	// ws holds the open workspaces by directory, and wsErrs the failures opening
	// them met. A workspace that will not open will not open on the next project
	// either, so the failure is remembered rather than retried once per project.
	//
	// Every project on a machine account shares one workspace, so there is one
	// entry unless SetWorkspaceRoot or $KAPI_DATA_DIR changed between opens.
	ws    map[string]*workspace.Workspace
	wsErr map[string]error
	// keptKeys holds, by project root, the document keys the workspace home
	// files kept editions under (host/workhome.go), and keptRedact the
	// redaction policy it applies, as the recipe last read declared it.
	keptKeys   map[string]*keptDocKeys
	keptRedact map[string]keptRedactionRead
	// drafts holds, by project root, the folders an embedding host opened on a
	// recipe that is not on disk yet (projectdraft.go).
	drafts map[string]draftProject
}

// ensureProjectStores returns the App's store holder, creating it on first use.
// It mirrors ensurePluginRuntime: the clone pre-seeds the parent's value so a
// worker's fresh sync.Once never builds a second holder.
func (a *App) ensureProjectStores() *projectStores {
	a.projectStoresOnce.Do(func() {
		if a.projectStores != nil {
			return // pre-seeded from a parent App (converge worker clone)
		}
		a.projectStores = &projectStores{
			checkouts: map[string]*checkoutStore{},
			graphs:    map[string]*graph.SQLiteGraphStore{},
			keyed:     map[boundProject]*projector.Projector{},
			admitted:  a.AdmittedLog,
			ws:        map[string]*workspace.Workspace{},
			wsErr:     map[string]error{},
			keptKeys:  map[string]*keptDocKeys{},
		}
	})
	return a.projectStores
}

// SetWorkspaceRoot points this App at a particular workspace directory instead
// of the machine account's default one.
//
// Every project this App opens afterwards uses it. A test uses it to give an
// App that stands for another machine a workspace of its own. An App that shares
// its stores (ShareProjectStores) shares the setting with them.
func (a *App) SetWorkspaceRoot(root string) {
	s := a.ensureProjectStores()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.root = root
}

// Workspace returns this App's open workspace, opening it on first use.
//
// Every project this App touches registers here and keeps its context store
// here: the terms, the voice profiles, the content memory and the unit-state
// working set, one database per project, shared by every checkout of that
// project on this machine. The context graph is the workspace's own database,
// because a node id already carries the project it belongs to.
//
// The App owns the handle: do not Close it, and do not Close the databases it
// hands out. Shutdown releases them.
func (a *App) Workspace(ctx context.Context) (*workspace.Workspace, error) {
	s := a.ensureProjectStores()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workspaceAt(ctx, s.workspaceRoot())
}

// workspaceDir is the directory App.Workspace opens.
func (a *App) workspaceDir() string {
	s := a.ensureProjectStores()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workspaceRoot()
}

// workspaceAt opens the workspace in a directory once and remembers the
// outcome. The caller holds s.mu.
func (s *projectStores) workspaceAt(ctx context.Context, root string) (*workspace.Workspace, error) {
	if ws, ok := s.ws[root]; ok {
		return ws, nil
	}
	if err, ok := s.wsErr[root]; ok {
		return nil, err
	}
	// Opening is App lifecycle, not request work: the same reasoning as
	// ProjectDB's open below, and the workspace is opened from inside it.
	ws, err := workspace.OpenLocal(context.WithoutCancel(ctxOrBackground(ctx)), root)
	if err != nil {
		err = fmt.Errorf("open the workspace at %s: %w", root, err)
		s.wsErr[root] = err
		return nil, err
	}
	s.ws[root] = ws
	return ws, nil
}

// workspaceRoot is the workspace directory every project this App opens
// belongs to: the one SetWorkspaceRoot named, or the data root's default
// workspace. One machine account has one workspace, in a test binary as in a
// release; a test isolates itself by giving itself a data root of its own
// (devenvtest.DataRoot). The caller holds s.mu.
func (s *projectStores) workspaceRoot() string {
	if s.root != "" {
		return s.root
	}
	return DefaultWorkspaceDir()
}

// errNoProjectStore is ProjectDB's answer, under a context
// withExistingStoresOnly marks, for a project that has no store.
var errNoProjectStore = errors.New("the project has no store yet")

// existingStoresOnlyKey marks a context under which ProjectDB opens a store
// a project has and creates none.
type existingStoresOnlyKey struct{}

// withExistingStoresOnly marks ctx so that ProjectDB, called with it or with a
// command carrying it, opens the store a project has and answers
// errNoProjectStore for a project that has none, rather than create one. A
// preview's commit check reads under it.
func withExistingStoresOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, existingStoresOnlyKey{}, true)
}

// WithExistingStoresOnly marks ctx as withExistingStoresOnly does, for a
// caller outside host: a surface that only looks at a project, such as the
// desktop's status panel, reads through it and leaves a project with no store
// without one.
func WithExistingStoresOnly(ctx context.Context) context.Context {
	return withExistingStoresOnly(ctx)
}

// existingStoresOnly reports whether ctx is marked by withExistingStoresOnly.
func existingStoresOnly(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(existingStoresOnlyKey{}).(bool)
	return v
}

// ProjectDB returns the open store for the project rooted at root: its block
// cache and overlays in the checkout's state directory, and its content memory,
// terms, voice profiles and unit working set in the workspace (core/projectdb).
//
// The App owns the handle. It is opened once per (App, project root), memoized
// and safe to call concurrently, so every caller under one App gets the same
// handle. Do not Close it or the subsystem handles it hands out; Shutdown
// closes them.
//
// Opening runs the migrations and registers the project in the workspace, once
// per project per process. One handle per file is also what the write gate in
// core/projectdb needs: two pools on one SQLite file cannot serialize their
// writers in process.
//
// root is the directory holding the recipe; an empty root is an error, because
// "no project" is a decision the caller makes.
func (a *App) ProjectDB(ctx context.Context, root string) (*projectdb.DB, error) {
	checkout, err := a.openCheckout(ctx, root)
	if err != nil {
		return nil, err
	}
	return checkout.db, nil
}

func (a *App) openCheckout(ctx context.Context, root string) (*checkoutStore, error) {
	if root == "" {
		return nil, errors.New("project store: no project root")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("project store: resolve root %q: %w", root, err)
	}
	s := a.ensureProjectStores()
	s.mu.Lock()
	defer s.mu.Unlock()
	if checkout, ok := s.checkouts[abs]; ok {
		return checkout, nil
	}
	layout := s.layoutFor(abs)
	// The store is opened by path inside the state directory, so a state
	// directory that leads out of the project is refused before it opens. A
	// draft keeps its state under the data directory, outside the folder.
	if _, draft := s.drafts[abs]; !draft {
		if err := layout.CheckState(); err != nil {
			return nil, err
		}
	}
	if existingStoresOnly(ctx) {
		exists, err := storage.Exists(layout.StorePath())
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, errNoProjectStore
		}
	}
	// Opening is App lifecycle, not request work, so it does not inherit the
	// caller's cancellation: the open runs every subsystem's migrations and
	// seeds the working set from the committed record, and the FIRST caller
	// happens to carry whichever context that command was cancelled with. A
	// cancelled run would otherwise fail to open the store, reporting
	// "count units: context canceled" as a run error, and, worse, could leave
	// a half-migrated store behind for the next one. Values still propagate;
	// only the deadline and cancellation are dropped.
	openCtx := context.WithoutCancel(ctxOrBackground(ctx))

	stores, bound, err := s.bindWorkspace(openCtx, abs)
	if err != nil {
		return nil, err
	}

	db, err := projectdb.Open(openCtx, layout, projectdb.WithWorkspace(stores))
	if err != nil {
		return nil, err
	}
	// The projector is bound with the store, so the decision ledger records
	// through it from the first write, and whatever the log holds that the
	// store has not seen is applied before anything reads it.
	p, err := s.bindProjector(openCtx, bound, db)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	checkout := &checkoutStore{db: db, projector: p, project: bound}
	s.checkouts[abs] = checkout
	return checkout, nil
}

// existingProjectDB returns nil when an optional read cannot open the store.
// Reading an uninitialized checkout leaves it untouched.
func (a *App) existingProjectDB(ctx context.Context, root string) *projectdb.DB {
	db, _ := a.openExistingProjectDB(ctx, root)
	return db
}

// openExistingProjectDB is existingProjectDB with the error of a store that is
// there and cannot be opened. A project with no store has no error.
func (a *App) openExistingProjectDB(ctx context.Context, root string) (*projectdb.DB, error) {
	db, err := a.ProjectDB(withExistingStoresOnly(ctxOrBackground(ctx)), root)
	if errors.Is(err, errNoProjectStore) {
		return nil, nil
	}
	return db, err
}

// bindProjector builds the projector for a store just opened and routes the
// store's decision ledger through it. The caller holds s.mu.
func (s *projectStores) bindProjector(ctx context.Context, bound boundProject, db *projectdb.DB) (*projector.Projector, error) {
	var log projector.Log
	if !bound.ws.Describe().ReadOnly {
		log = s.admitted(bound.ws)
	}
	p, err := projector.ForProject(log, bound.key, db)
	if err != nil {
		return nil, err
	}
	if log == nil {
		return p, nil
	}
	if work := db.Work(); work != nil {
		work.SetJournal(p.Decisions())
	}
	if err := p.CatchUp(ctx); err != nil {
		return nil, fmt.Errorf("apply the context log to the project store: %w", err)
	}
	return p, nil
}

// checkoutIdentity resolves the same project for a workspace read and for
// a checkout registration. The caller holds s.mu.
func (s *projectStores) checkoutIdentity(abs string) (workspace.ProjectKey, string, bool) {
	identity, name := recipeIdentity(filepath.Join(abs, project.RecipeFileName))
	key := workspace.ProjectKey(identity)
	draft, isDraft := s.drafts[abs]
	if isDraft {
		key = draft.key
	}
	if key == "" {
		key = workspace.KeyForCheckout(NormalizeCheckoutPath(abs))
	}
	return key, name, isDraft
}

// bindWorkspace registers the project rooted at abs and returns the databases
// its store binds to. The caller holds s.mu.
func (s *projectStores) bindWorkspace(ctx context.Context, abs string) (projectdb.Stores, boundProject, error) {
	ws, err := s.workspaceAt(ctx, s.workspaceRoot())
	if err != nil {
		return projectdb.Stores{}, boundProject{}, err
	}
	key, name, isDraft := s.checkoutIdentity(abs)
	contextDB, err := ws.Context(ctx, key)
	if err != nil {
		return projectdb.Stores{}, boundProject{}, fmt.Errorf("open the context store of %s: %w", key, err)
	}
	// A workspace opened for reading records nothing, which is the honest
	// outcome in a sandbox that refuses writes and no reason to fail the open.
	// A draft registers nothing until its recipe is on disk.
	if !ws.Describe().ReadOnly && !isDraft {
		if _, err := ws.Register(ctx, key, name, NormalizeCheckoutPath(abs)); err != nil {
			return projectdb.Stores{}, boundProject{}, fmt.Errorf("register %s in the workspace: %w", key, err)
		}
	}
	return projectdb.Stores{Context: contextDB, Graph: ws.Registry()}, boundProject{ws: ws, key: key}, nil
}

// projectStoreKey reports the workspace key the store rooted at root was
// opened under, and false when no store is open there.
func (a *App) projectStoreKey(root string) (workspace.ProjectKey, bool) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	s := a.ensureProjectStores()
	s.mu.Lock()
	defer s.mu.Unlock()
	checkout := s.checkouts[abs]
	if checkout == nil {
		return "", false
	}
	return checkout.project.key, true
}

// checkoutStore groups the handles opened together for one checkout.
type checkoutStore struct {
	db        *projectdb.DB
	projector *projector.Projector
	project   boundProject
}

// boundProject is the workspace a project store was opened in and the key it
// is kept under there.
type boundProject struct {
	ws  *workspace.Workspace
	key workspace.ProjectKey
}

// Projector returns the one writer of the project store rooted at root: every
// write to its terms, content memory, voice profiles, decision ledger and
// widened rules is recorded in the workspace's log and applied from there
// (core/projector).
//
// Reads go through ProjectDB; a caller that writes asks for the store it
// writes from here instead. The projector is bound when the store opens, and
// it applies then whatever the log holds that the store has not yet seen:
// writes another process made, or operations merged in from another machine.
//
// A store whose workspace opened read-only gets a projector with no log, which
// applies each write directly.
func (a *App) Projector(ctx context.Context, root string) (*projector.Projector, error) {
	checkout, err := a.openCheckout(ctx, root)
	if err != nil {
		return nil, err
	}
	return checkout.projector, nil
}

// ProjectorFor returns the one writer of a registered project's stores by its
// workspace key, bound to the project's context store in the workspace and to
// nothing in a checkout. It is how a decision lands for a project that has no
// checkout on this machine: the terms store, the content memory and the log
// all live in the workspace, so a kept rule is written where every checkout of
// the project reads it.
//
// Each workspace caches a writer per key. Writers opened through a checkout
// share its context store and write lock.
func (a *App) ProjectorFor(ctx context.Context, key workspace.ProjectKey) (*projector.Projector, error) {
	if key == "" {
		return nil, workspace.ErrNoProjectKey
	}
	s := a.ensureProjectStores()
	s.mu.Lock()
	defer s.mu.Unlock()
	p, _, err := s.projectorFor(ctx, key)
	return p, err
}

// existingContext opens the shared context and applies pending operations
// without creating a checkout cache or registering a checkout. A project
// with no context store returns two nil handles.
func (a *App) existingContext(ctx context.Context, root string) (*projector.Projector, *storage.DB, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve project root %q: %w", root, err)
	}
	s := a.ensureProjectStores()
	s.mu.Lock()
	defer s.mu.Unlock()
	if checkout := s.checkouts[abs]; checkout != nil {
		return checkout.projector, checkout.db.Raw(), nil
	}
	key, _, _ := s.checkoutIdentity(abs)
	// Opening the workspace itself creates its registry. Probe first so a
	// lookup in a new project leaves an empty data root untouched.
	held, err := workspace.Local(s.workspaceRoot()).HasProject(ctx, key)
	if err != nil || !held {
		return nil, nil, err
	}
	return s.projectorFor(ctx, key)
}

// projectorFor opens a project by key. The caller holds s.mu.
func (s *projectStores) projectorFor(ctx context.Context, key workspace.ProjectKey) (*projector.Projector, *storage.DB, error) {
	// Opening is App lifecycle, not request work: the same reasoning as
	// ProjectDB's.
	openCtx := context.WithoutCancel(ctxOrBackground(ctx))
	ws, err := s.workspaceAt(openCtx, s.workspaceRoot())
	if err != nil {
		return nil, nil, err
	}
	binding := boundProject{ws: ws, key: key}
	raw, err := ws.Context(openCtx, key)
	if err != nil {
		return nil, nil, fmt.Errorf("open the context store of %s: %w", key, err)
	}
	if p := s.keyed[binding]; p != nil {
		return p, raw, nil
	}
	st, err := projector.ContextStores(raw)
	if err != nil {
		return nil, nil, err
	}
	var log projector.Log
	if !ws.Describe().ReadOnly {
		log = s.admitted(ws)
	}
	p, err := projector.New(log, key, st)
	if err != nil {
		return nil, nil, err
	}
	if err := p.CatchUp(openCtx); err != nil {
		return nil, nil, fmt.Errorf("apply the context log to the store of %s: %w", key, err)
	}
	s.keyed[binding] = p
	return p, raw, nil
}

// contextStorePath names the file a project's terms, content memory and voice
// profiles are written to, for a command to report: the workspace's database
// for the project, or the checkout's store in the embedded layout.
func (a *App) contextStorePath(ctx context.Context, root string) string {
	if db, err := a.ProjectDB(ctx, root); err == nil {
		if path := db.ContextPath(); path != "" {
			return path
		}
	}
	return a.ProjectStorePath(root)
}

// recipeIdentity reads the two fields of a recipe that say which project this
// is: the stable `id:` the workspace keys on, and the `name:` a person reads.
//
// It decodes those two fields and nothing else. A full load resolves
// collections, governance and plugin requirements, any of which can fail for
// reasons that have no bearing on which project the file describes, and the
// store has to open for a recipe that does not yet load.
func recipeIdentity(recipePath string) (identity, name string) {
	data, err := os.ReadFile(recipePath)
	if data, err = project.OrDraft(recipePath, data, err); err != nil {
		return "", ""
	}
	var head struct {
		ID   string `yaml:"id"`
		Name string `yaml:"name"`
	}
	if err := yaml.Unmarshal(data, &head); err != nil {
		return "", ""
	}
	if project.ValidateID(head.ID) != nil {
		head.ID = ""
	}
	if head.ID != "" {
		return head.ID, head.Name
	}
	return head.Name, head.Name
}

// recipeSourceLanguage reads the recipe's `defaults.source_language` and
// nothing else, for a reader that does not load the recipe; "" when the recipe
// is unreadable or names none.
func recipeSourceLanguage(recipePath string) model.LocaleID {
	data, err := os.ReadFile(recipePath)
	if data, err = project.OrDraft(recipePath, data, err); err != nil {
		return ""
	}
	var head struct {
		Defaults struct {
			SourceLanguage model.LocaleID `yaml:"source_language"`
		} `yaml:"defaults"`
	}
	if err := yaml.Unmarshal(data, &head); err != nil {
		return ""
	}
	return head.Defaults.SourceLanguage
}

// ProjectGraph returns the property graph this project's context-graph rows are
// written into: the `graph_nodes` / `graph_edges` tables of the WORKSPACE
// database, migrated under their own `graph` ledger (AD-039).
//
// The graph is workspace-wide because a node id already carries the project it
// belongs to, so every project's subgraph fits in one place and a question that
// spans projects is one query rather than a fan-out. Each project's
// materialization clears only what it owns, keyed by its own scope tuple.
//
// Lifetime matches ProjectDB: memoized, safe to call concurrently. Do NOT Close
// it, it never owned the pool, and Shutdown releases the workspace.
//
// The graph relates what the other subsystems hold; it does not duplicate them.
// Edges key on durable identity (a block's content key, a unit key), never on a
// reader's positional id, so a re-parse that renumbers a document leaves the
// graph intact.
func (a *App) ProjectGraph(ctx context.Context, root string) (*graph.SQLiteGraphStore, error) {
	db, err := a.ProjectDB(ctx, root)
	if err != nil {
		return nil, err
	}
	if db.Graph() == nil {
		return nil, errors.New("project graph: the project store is closed")
	}
	s := a.ensureProjectStores()
	s.mu.Lock()
	defer s.mu.Unlock()
	// Keyed by the database rather than by the project root: one workspace is
	// one graph, and two projects open in one App share it.
	key := db.Graph().Path()
	if g, ok := s.graphs[key]; ok {
		return g, nil
	}
	g, err := graph.NewSQLiteGraphStore(db.Graph())
	if err != nil {
		return nil, fmt.Errorf("project graph: %w", err)
	}
	s.graphs[key] = g
	return g, nil
}

// projectLayoutAt is the layout of the project rooted at an absolute root. Only
// the state directory matters to the store, the recipe may be named anything
// when it arrived via `-p`, so the recipe path is deliberately left unset
// rather than guessed.
func projectLayoutAt(root string) project.Layout {
	return project.LayoutAt(root)
}

// ShareProjectStores binds other to the stores this App holds, so the two Apps
// reach one *projectdb.DB, and one connection pool, per project.
//
// A converge worker gets this by construction. An embedding host that builds a
// fresh App per run (the desktop does, so per-run state such as TargetLang
// stays owned) would otherwise open the project store once per App. The FIFO
// write gate is per pool, and two pools on one file cannot order their writers
// against each other.
//
// Ownership does not move. Shutdown on the receiver closes the stores; the
// borrower must not be shut down, since it would close handles the owner still
// hands out. Call this before the borrower opens anything: a borrower that has
// built its own holder keeps it.
func (a *App) ShareProjectStores(other *App) {
	if other == nil || other == a {
		return
	}
	stores := a.ensureProjectStores()
	other.projectStoresOnce.Do(func() {
		if other.projectStores == nil {
			other.projectStores = stores
		}
	})
}

// CloseProjectDB closes and forgets the store this App holds for one project,
// so the next ProjectDB for that root opens a fresh handle.
//
// Shutdown is the ordinary way to release stores; this is for a host whose
// projects come and go inside one process. The desktop closes a tab, or resets
// a sample project by renaming its directory out from under itself, and an
// open handle would keep a file descriptor on the moved file and then hand that
// stale handle to the reopened tab.
//
// It is the caller's job to know nothing is using the store: a run in flight
// holds subsystem handles whose pool this closes. An unknown root is not an
// error.
func (a *App) CloseProjectDB(root string) error {
	if root == "" {
		return nil
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("project store: resolve root %q: %w", root, err)
	}
	s := a.projectStores
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeCheckout(abs)
}

// closeCheckout releases the checkout's handles and cached recipe data.
// The caller holds s.mu.
func (s *projectStores) closeCheckout(root string) error {
	checkout, open := s.checkouts[root]
	delete(s.checkouts, root)
	delete(s.keptKeys, root)
	delete(s.keptRedact, root)
	if !open {
		return nil
	}
	return checkout.db.Close()
}

// ForgetProject removes a project from this App's workspace (workspace.Forget):
// its registration, its checkouts and the context store that holds its terms,
// voice profiles, content memory and recorded decisions.
//
// The workspace closes that context store, so every handle this App keeps on
// it goes first: the store of each checkout of the project and the writer
// opened by its key alone. A handle left behind would answer the project's
// next open with "database is closed".
//
// As with CloseProjectDB, nothing may be using the stores.
func (a *App) ForgetProject(ctx context.Context, key workspace.ProjectKey) error {
	if key == "" {
		return workspace.ErrNoProjectKey
	}
	s := a.ensureProjectStores()
	s.mu.Lock()
	defer s.mu.Unlock()
	ws, err := s.workspaceAt(ctx, s.workspaceRoot())
	if err != nil {
		return err
	}
	if ws.Describe().ReadOnly {
		return workspace.ErrReadOnly
	}
	return s.forgetProjects(ctx, map[boundProject]bool{{ws: ws, key: key}: true})
}

// forgetProjects closes every checkout and cached writer that borrows a
// selected project's context store before the workspace removes it.
// The caller holds s.mu.
func (s *projectStores) forgetProjects(ctx context.Context, projects map[boundProject]bool) error {
	var errs []error
	for root, checkout := range s.checkouts {
		if projects[checkout.project] {
			errs = append(errs, s.closeCheckout(root))
		}
	}
	for bound := range projects {
		delete(s.keyed, bound)
		errs = append(errs, bound.ws.Forget(ctx, bound.key))
	}
	return errors.Join(errs...)
}

// ForgetProjectsUnder forgets every project checked out at or below dir in its
// workspace (workspace.Forget), so kapi run there again registers the project
// afresh with an empty context. It is for a host about to clear such a
// directory inside one process: the browser playground's reset.
//
// A store this App holds open for a root under dir is closed and its project
// forgotten. A project the workspace registers with a checkout under dir is
// forgotten too, open or not, because the workspace outlives the page. A
// project is forgotten whole: one also checked out outside dir loses the
// context those checkouts shared.
//
// As with CloseProjectDB, nothing may be using the stores.
func (a *App) ForgetProjectsUnder(ctx context.Context, dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("project store: resolve %q: %w", dir, err)
	}
	s := a.ensureProjectStores()
	s.mu.Lock()
	defer s.mu.Unlock()

	var errs []error
	// A fresh process can reset a project a previous process registered.
	if _, err := s.workspaceAt(ctx, s.workspaceRoot()); err != nil {
		errs = append(errs, err)
	}
	projects := map[boundProject]bool{}
	for root, checkout := range s.checkouts {
		if !pathWithin(root, abs) {
			continue
		}
		if checkout.project.ws.Describe().ReadOnly {
			errs = append(errs, s.closeCheckout(root))
			continue
		}
		projects[checkout.project] = true
	}
	within := NormalizeCheckoutPath(abs)
	for _, ws := range s.ws {
		if ws.Describe().ReadOnly {
			continue
		}
		regs, err := ws.Projects(ctx)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, reg := range regs {
			for _, checkout := range reg.Checkouts {
				if pathWithin(checkout, within) {
					projects[boundProject{ws: ws, key: reg.Key}] = true
					break
				}
			}
		}
	}
	errs = append(errs, s.forgetProjects(ctx, projects))
	return errors.Join(errs...)
}

// pathWithin reports whether path is dir or lies below it. Both are absolute
// and clean.
func pathWithin(path, dir string) bool {
	if path == dir {
		return true
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// closeProjectStores releases every store this App opened. Called by Shutdown;
// idempotent, so a second call after an early teardown is harmless.
func (a *App) closeProjectStores() {
	s := a.projectStores
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, g := range s.graphs {
		_ = g.Close() // detaches; the pool belongs to the workspace below
		delete(s.graphs, key)
	}
	for _, checkout := range s.checkouts {
		_ = checkout.db.Close()
	}
	clear(s.checkouts)
	clear(s.keyed)
	clear(s.keptKeys)
	clear(s.keptRedact)
	// Last: a project store reads and writes the context database the workspace
	// handed it, so the workspace outlives every store that borrowed from it.
	for root, ws := range s.ws {
		_ = ws.Close()
		delete(s.ws, root)
	}
	clear(s.wsErr)
}

// StoreSelection says where a project-aware store command reads and writes: a
// STANDALONE store file, or the project's own merged store.
//
// The two are genuinely different things, which is why one type distinguishes
// them rather than a path with a magic value. A standalone store is a file the
// user named (`--memory ./corp.db`, `--termstore acme`, a profile's `terms:`),
// opened on its own pool and closed when the command ends. The project store is
// the App's shared handle, which the command must not close.
//
// The zero value means neither: nothing is bound, and the caller falls through
// to whatever "no store" means for it (usually: no leverage, no terminology).
type StoreSelection struct {
	// Path is the standalone store file. Empty when Root is set.
	Path string
	// Root is the project whose store governs. Empty when Path is set.
	Root string
	// Explicit records that the user named this store on the command line
	// (--termstore / --memory), as opposed to it being resolved from the
	// recipe. It is the difference between a store that is created on demand
	// because the user asked for it and one that is skipped because it does not
	// exist yet.
	Explicit bool
	// Profile is the profile governing the point the selection was made for,
	// empty at the project's default point. A concept scoped to another
	// profile does not hold there (terms.AtProfile).
	Profile string
	// Coordinates are the coordinates of the point the selection was made
	// for. A concept scoped to other coordinates does not hold there
	// (terms.AtPoint).
	Coordinates map[string]string
	// Axes types the project's axes, so a concept scoped to a region holds at
	// a country inside it (terms.AtPointIn). The zero Space compares by
	// equality.
	Axes axis.Space
	// At is the instant the point was resolved at. A term whose window
	// excludes it does not hold there (terms.InForceAt). The zero instant is
	// the as-declared view.
	At time.Time
}

// Holding keeps the concepts that hold at the selection's point: scoped to its
// profile and coordinates, read through the project's axis space, with only
// the terms in force at its instant.
func (s StoreSelection) Holding(concepts []termtypes.Concept) []termtypes.Concept {
	return terms.InForceAt(terms.AtPointIn(concepts, s.Profile, s.Coordinates, s.Axes), s.At)
}

// InProject reports whether the project's own store governs this selection.
func (s StoreSelection) InProject() bool { return s.Root != "" }

// Bound reports whether the selection names a store at all.
func (s StoreSelection) Bound() bool { return s.Path != "" || s.Root != "" }

// ProjectStoreFor opens the project store for the project whose recipe path the
// command resolves to, and reports the project root alongside it. It returns
// (nil, "", nil) when no project is in scope, the shape every project-aware
// store resolution needs, since "no project" is not a failure.
func (a *App) ProjectStoreFor(cmd Command) (*projectdb.DB, string, error) {
	projectPath, err := ResolveProjectPath(cmd)
	if err != nil || projectPath == "" {
		return nil, "", err
	}
	root := filepath.Dir(projectPath)
	db, err := a.ProjectDB(CmdContext(cmd), root)
	if err != nil {
		return nil, "", err
	}
	return db, root, nil
}

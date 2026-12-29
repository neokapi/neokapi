// Package backend implements the Wails service for kapi-desktop. It manages
// project tabs and connects the frontend to the shared host services.
package backend

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/dataroot"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/format"
	fmtschema "github.com/neokapi/neokapi/core/format/schema"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/i18n"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
	pluginmanifest "github.com/neokapi/neokapi/core/plugin/manifest"
	"github.com/neokapi/neokapi/core/preset"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/tool"
	libtools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/core/version"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
	appconfig "github.com/neokapi/neokapi/host/config"
	"github.com/neokapi/neokapi/host/credentials"
	cliI18n "github.com/neokapi/neokapi/host/i18n"
	"github.com/neokapi/neokapi/host/pluginhost"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/wailsapp/wails/v3/pkg/application"
	"gopkg.in/yaml.v3"
)

// App is the Wails service that bridges Go backend to the React frontend.
type App struct {
	// venue holds one transport per venue server the Share page's
	// preview reads (venue_preview.go).
	venue venueSignIns

	app       *application.App
	formatReg *registry.FormatRegistry
	usage     usageData
	toolReg   *registry.ToolRegistry
	schemaReg *fmtschema.SchemaRegistry
	pluginDir string

	// pluginRuntime owns plugin discovery and the daemon pool for plugin formats.
	pluginRuntime *pluginhost.Runtime

	// Directory watchers live until the service shuts down. Each project tab
	// can cancel its own watcher earlier when it closes or changes folders.
	watchCtx        context.Context
	stopWatching    context.CancelFunc
	pluginWatchOnce sync.Once

	// i18n localizes metadata on the way out of Wails methods so the
	// React frontend's tool palette and schema forms render in the
	// user's chosen locale without the frontend having to know anything
	// about the backend's string table. Built lazily on first SetLocale.
	i18nMu     sync.RWMutex
	translator i18n.Translator

	// Open projects (multiple tabs)
	mu       sync.RWMutex
	projects map[string]*openProject // keyed by tab ID

	// Flow runner
	runState *runner

	// storeSyncMu serialises SyncProjectStore, so two callers never extract
	// the same project at once.
	storeSyncMu sync.Mutex

	// aiActivity is the session's rolling record of what this app sent to a
	// model and what came back. Registered as a provider recorder in NewApp, so
	// every AI surface feeds it: review actions, AI pre-review, convergence
	// runs, tools run from the toolbox.
	aiActivity *aiActivityLog
	// aiActivityStop deregisters the recorder on shutdown.
	aiActivityStop func()

	// aiToolFactory builds the AI tool a review AI action / pre-review uses.
	// Nil in production (the default path resolves provider config exactly
	// like the flow runner: shared ai.provider/ai.model defaults + the
	// credential store); tests inject a MockProvider-backed factory so no
	// network is touched.
	aiToolFactory func(name string, cfg map[string]any, targetLang string) (tool.Tool, error)

	// engine owns the shared host runtime and project stores. It derives the
	// same convergence reports and review decisions as the CLI. Lazy creation
	// registers formats and tools once per process.
	//
	// Run-scoped Apps need independent TargetLang and tool slots, but borrow this
	// App's stores through host.ShareProjectStores. Separate connection pools for
	// the same database would bypass the per-pool write gate and allow extraction
	// to starve review writes. Borrowing Apps must not call Shutdown;
	// engineShutdown closes the owned stores once.
	engine   *host.App
	engineMu sync.Mutex

	// checks is the shared host.App behind RunChecks: the exported bilingual
	// check pipeline (ReadBlocksForCheck / OverlayTargets / RunCheckTool /
	// FindingsFromBlock), sharing the desktop's plugin-wired format registry.
	// checksMu is held for the duration of a checks run: the run opens the
	// project document cache on the app (WithDocumentCache), which is
	// single-occupancy state.
	checks   *host.App
	checksMu sync.Mutex

	// Content-memory and terms handles the frontend addresses by ID. Two kinds
	// live here: standalone stores the user opened or created by path (owned:
	// closing the handle closes the file), and a project's own content memory and
	// terms, which are two schemas inside the `work/store.db` in its checkout's
	// state directory and are therefore borrowed (see handleStore.Adopt). Closing a borrowed handle drops the ID
	// only; the store belongs to the engine.
	memoryHandles *handleStore[*projector.Memory]
	tbHandles     *handleStore[*projector.Terms]

	// Persistence
	credentials *credentials.Store
	settings    *settingsStore

	// wsWatcher polls the workspace's operation log so the home screen follows
	// what other kapi processes do while the app is open.
	wsWatcher *workspaceWatcher

	// aiConfig is the shared kapi app config (~/.config/kapi/kapi.yaml), the
	// same file the kapi CLI reads. It supplies the default AI provider/model
	// (ai.provider / ai.model) so a desktop run with no pinned provider uses the
	// user's configured default, identical to the CLI.
	aiConfig *appconfig.AppConfig

	// lookModels keeps whether a model is connected for the deeper look, so
	// showing the Overview reads no saved key from the keychain (lookmodel.go).
	lookModels lookModelCache

	// eventSink, when non-nil, receives every emitted event in addition to the
	// Wails app. The recording wbridge (cmd/wbridge) sets this to stream events
	// to the browser over SSE, since a plain browser has no Wails event channel.
	// Nil in production.
	eventMu   sync.RWMutex
	eventSink func(name string, data any)

	// closing holds a window close or a quit while a tab has unsaved changes
	// or a running flow (closeguard.go).
	closing closeState

	logger *log.Logger

	// initFormatsReg is the registry of built-in formats a folder opened
	// without a recipe has its collections proposed from (see initFormats).
	initFormatsOnce sync.Once
	initFormatsReg  *registry.FormatRegistry
}

// NewApp creates a new Kapi backend service.
// Plugins are loaded later via LoadPlugins().
func NewApp() *App {
	formatReg := registry.NewFormatRegistry()
	schemaReg := fmtschema.NewSchemaRegistry()
	formats.RegisterAll(formatReg, formats.RegisterOptions{
		SchemaReg: schemaReg,
	})

	toolReg := registry.NewToolRegistry()
	libtools.RegisterAll(toolReg)
	aitools.RegisterAll(toolReg)

	logger := log.New(os.Stderr, "[kapi-desktop] ", log.LstdFlags)
	pluginDir := defaultPluginDir()

	// The provider-config store at its shared default location
	// (credentials.DefaultPath honors KAPI_CONFIG_DIR, so an isolated config
	// dir fully isolates credentials from the user's own).
	credStore := credentials.NewStore(credentials.DefaultPath())

	// Load the shared kapi config (honors KAPI_CONFIG_DIR like the CLI) so the
	// desktop reads the same ai.provider/ai.model default the CLI does.
	aiCfg := appconfig.NewAppConfig()
	if err := aiCfg.Load(); err != nil {
		logger.Printf("ai config: %v", err)
	}
	// The config's formats.engine is the engine detection prefers when the
	// recipe names none, here as in the CLI, so a file resolves to the same
	// format from both.
	formatReg.SetDefaultEngine(aiCfg.FormatEngine())

	watchCtx, stopWatching := context.WithCancel(context.Background())
	app := &App{
		watchCtx:      watchCtx,
		stopWatching:  stopWatching,
		runState:      newRunner(),
		formatReg:     formatReg,
		toolReg:       toolReg,
		schemaReg:     schemaReg,
		pluginDir:     pluginDir,
		projects:      make(map[string]*openProject),
		memoryHandles: newHandleStore[*projector.Memory](),
		tbHandles:     newHandleStore[*projector.Terms](),
		credentials:   credStore,
		settings:      newSettingsStore(),
		aiConfig:      aiCfg,
		logger:        logger,
		aiActivity:    newAIActivityLog(),
	}
	// Register before any provider is constructed: NewProvider wraps a provider
	// for recording at construction time, so one built earlier would never
	// report. Nothing in this constructor builds one.
	app.aiActivityStop = aiprovider.AddRecorder(app.aiActivity.add)
	formatReg.SetOnUse(app.formatUsed)

	// Wire AI defaulting + credential resolution, exactly like the CLI: first
	// fill the default provider/model (ai.provider/ai.model) for AI tools that
	// pin none (the shared convention), then resolve the API key for that
	// provider from the credential store.
	toolReg.SetConfigPreprocessor(app.aiConfigPreprocessor())

	// The plugin runtime owns discovery, the host, the daemon pool, and the
	// schema/format wiring, through the same pluginhost.Runtime the CLI uses. Cache is
	// off so a rescan always reflects on-disk truth (live installs); connectors
	// are off because the desktop doesn't source through plugin connectors.
	app.pluginRuntime = pluginhost.NewRuntime(pluginhost.RuntimeOptions{
		Discover:  withWarn(pluginhost.DefaultDiscoverOptions(), func(msg string) { logger.Printf("plugin: %s", msg) }),
		FormatReg: formatReg,
		OnWarn:    func(msg string) { logger.Printf("plugin: %s", msg) },
		PoolLogger: func(format string, args ...any) {
			logger.Printf("[daemon] "+format, args...)
		},
		// Recompose the segmentation tool schema when a plugin contributes a
		// segmentation engine, so the new engine appears in the selector.
		OnSegmentersChanged: func() {
			libtools.RegisterSegmentation(toolReg)
		},
	})
	return app
}

// openProject holds the state for a single open project tab.
type openProject struct {
	ID      string
	Path    string
	Project *project.KapiProject
	watcher *fileWatcher

	// workspaceKey is the project's identity in the workspace, which is what
	// ties this tab to the row the home screen lists and to the context store
	// every checkout of the project shares.
	workspaceKey workspace.ProjectKey

	// contextOnly marks a tab opened from the workspace for a project no
	// checkout on this machine carries. It has no recipe and no files, so its
	// Path is empty and the content surfaces stay out of it; contextName is
	// what the tab is called, since there is no recipe to read a name from.
	contextOnly bool
	contextName string

	// Project-scoped content memory and terms: borrowed handles onto the two
	// schemas of the project's own store, registered so the frontend can address
	// them by ID like any other. Empty when the project has no store yet, or when
	// that subsystem holds nothing: the state the pages read as "this project
	// has none of its own" and fall back to the named stores from.
	memoryHandle string // handle ID in App.memoryHandles, empty if none
	tbHandle     string // handle ID in App.tbHandles, empty if none

	// missingWarned latches the one-time "recipe missing on disk" log so a
	// polling surface (the home hero) doesn't spam ERR lines while the tab's
	// directory is moved (e.g. mid sample reset). Reset when the file is back.
	missingWarned atomic.Bool
	lastRunError  atomic.Pointer[RunError]
	filtersMu     sync.RWMutex

	// What the Overview shows from this session's own reads (mapsummary.go): when
	// the store sync last found the block cache current, and the counts of
	// the last checks run over the whole project. mapMu guards both.
	mapMu       sync.Mutex
	storeReadAt time.Time
	lastCheck   *mapCheckTally
	// recycled is what the last recycle pass filled (recycle.go), and
	// recycleChecked latches the first sync's pass, so a tab looks for exact
	// matches once on opening and again after each extraction.
	recycled       *RecycledNote
	recycleChecked atomic.Bool

	// The questions Decide last read (rulesdecide.go), with the blocks they
	// were counted over, so what keeping a typed form does is stated without
	// reading the project's files again. decideMu guards it.
	decideMu   sync.Mutex
	decideView *host.RulesDecideView

	// look is the first look at the project (firstlook.go).
	look firstLook

	// unsaved marks a tab over a folder that holds no kapi.yaml. Its Project
	// is the recipe `kapi init` would write there, held in memory, and draft
	// is that recipe as the bytes ensureRecipe writes. recipeMu serializes the
	// write.
	unsaved  atomic.Bool
	draft    []byte
	recipeMu sync.Mutex
}

// GetProjectMemoryHandle returns the auto-opened content-memory handle for a
// project tab, or empty string if the project's store holds no content memory.
func (a *App) GetProjectMemoryHandle(tabID string) string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if op := a.projects[tabID]; op != nil {
		return op.memoryHandle
	}
	return ""
}

// GetProjectTermsHandle returns the auto-opened terms handle for a project tab,
// or empty string if the project's store holds no terms.
func (a *App) GetProjectTermsHandle(tabID string) string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if op := a.projects[tabID]; op != nil {
		return op.tbHandle
	}
	return ""
}

// ProjectHandles bundles the project-scoped content memory and terms handle IDs for a
// tab so the frontend can preselect both in a single call. Each id is the
// string handle the content memory/terms Wails methods (and handleStore.Get) accept;
// an empty id means the project has no auto-opened resource of that kind.
// The json tags carry the same memory/terms vocabulary as the Go fields and the
// frontend's ProjectHandles type. They were left as tmHandle/termbaseHandle when
// the fields were renamed, so the wire never matched what the frontend reads
// (`memoryHandle`), so MemoriesPage and the Terms page saw undefined and showed
// their "no project content memory found" empty state for every project. That
// type is hand-written, so tsc could not catch it either.
type ProjectHandles struct {
	TabID        string `json:"tabID"`
	MemoryHandle string `json:"memoryHandle"`
	TermsHandle  string `json:"termsHandle"`
}

// GetProjectHandles returns the project-scoped content memory and terms handle IDs for a
// tab in one call. Convenience wrapper over GetProjectMemoryHandle /
// GetProjectTermsHandle for frontends that preselect both at once. A project can
// get its first term or content-memory entry while its tab is open, so a handle
// that is missing is looked for again.
func (a *App) GetProjectHandles(tabID string) ProjectHandles {
	a.mu.Lock()
	defer a.mu.Unlock()
	h := ProjectHandles{TabID: tabID}
	if op := a.projects[tabID]; op != nil {
		a.autoOpenProjectResources(op)
		h.MemoryHandle = op.memoryHandle
		h.TermsHandle = op.tbHandle
	}
	return h
}

// ServiceStartup is called by Wails v3 during application startup.
// All initialization happens here, so data is ready before
// the frontend renders.
func (a *App) ServiceStartup(ctx context.Context, options application.ServiceOptions) error {
	a.logger.Println("service starting")
	a.wsWatcher = newWorkspaceWatcher(a, workspaceWatchInterval)
	a.wsWatcher.Start(ctx)
	return nil
}

// ServiceShutdown is called by Wails v3 during application shutdown.
func (a *App) ServiceShutdown() error {
	a.logger.Println("service shutting down")
	a.reportUsageAtClose()
	a.stopWatching()
	if a.wsWatcher != nil {
		a.wsWatcher.Stop()
	}
	if a.aiActivityStop != nil {
		a.aiActivityStop()
	}
	a.memoryHandles.CloseAll()
	a.tbHandles.CloseAll()
	a.pluginRuntime.Shutdown()
	// Last: the project stores. The handle stores above may hold borrowed
	// content-memory and terms handles onto them, and a plugin daemon shutting
	// down may still be writing through one.
	a.shutdownEngine()
	return nil
}

// SetApplication stores the Wails app reference for dialogs and events.
func (a *App) SetApplication(app *application.App) {
	a.app = app
}

// host returns the live plugin host, or nil before plugins are first loaded.
// All host reads go through the runtime so a background rescan (the directory
// watcher) can swap the host in safely.
func (a *App) host() *pluginhost.Host {
	return a.pluginRuntime.Host()
}

// LoadPlugins discovers manifest-driven plugins and registers their schema
// extensions and formats on the app's registries, then starts watching the
// plugin directories so plugins installed or removed by another process (e.g.
// the kapi CLI) are picked up live. Runs in the foreground; callers needing
// async startup wrap with a goroutine.
func (a *App) LoadPlugins() {
	if moved := a.migrateLegacyPlugins(); len(moved) > 0 {
		a.emitEvent("plugins-moved", map[string]any{"plugins": moved, "to": a.pluginDir})
	}
	a.rescanPlugins()
	// Prime the metadata Translator from the persisted UI language so
	// tool/format listings come back localized on the very first
	// ListTools/ListFormats call, before the frontend has a chance to
	// invoke SetLocale.
	a.SetLocale(a.GetUILanguage())
	a.emitEvent("plugins-loaded", nil)
	a.startPluginWatch()
}

// rescanPlugins re-discovers manifest plugins and rebuilds the host via the
// shared runtime, which wires schema extensions and registers the formats
// plugins provide (e.g. okapi-bridge's okf_* filters) as daemon-backed
// readers/writers. A project using plugin formats therefore becomes readable as
// soon as the plugin is installed, with no app restart (issue #4).
func (a *App) rescanPlugins() {
	a.pluginRuntime.Rescan()
}

// startPluginWatch begins watching the plugin directories. When the installed
// set changes out-of-band (a CLI install/remove, or another desktop window),
// the runtime rebuilds the host + formats and we notify the frontend so open
// projects re-check their plugin requirements and reload. In-app install/remove
// already rescans synchronously, so the watcher only fires for external change.
func (a *App) startPluginWatch() {
	a.pluginWatchOnce.Do(func() {
		go a.pluginRuntime.Watch(a.watchCtx, 3*time.Second, func(*pluginhost.Host) {
			a.logger.Println("plugin change detected on disk, rescanned")
			a.pluginsChanged(false)
		})
	})
}

// --- Project operations (multi-tab) ---

// TabInfo is returned to the frontend to describe an open tab.
type TabInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
	// ContextOnly marks a tab over a project's context alone, opened from the
	// workspace for a project no checkout on this machine carries. Its Path is
	// empty and the surfaces that read files are not offered.
	ContextOnly bool `json:"context_only,omitempty"`
	// RecipeWritten reports whether the project's kapi.yaml is on disk. A
	// folder opened without one has it written the first time a person
	// changes something the recipe holds; until then this is false.
	RecipeWritten bool `json:"recipe_written"`
}

// NewProject creates a new project, saves it to disk, and opens it as a tab.
// If savePath is empty, defaults to ~/KapiProjects/{name}/. The recipe file is
// always kapi.yaml; the project's identity is its folder, so savePath may be a
// project folder or a full path to kapi.yaml; either is normalized to
// <folder>/kapi.yaml. The name is not stored in the YAML: the display name is
// derived from the folder name. Users can override it later on the project page.
func (a *App) NewProject(name, sourceLang string, targetLangs []string, savePath string) (*TabInfo, error) {
	a.actionUsed("create_project")
	if err := dataroot.CheckBuild(); err != nil {
		return nil, err
	}
	// Default save location: ~/KapiProjects/{name}/
	if savePath == "" {
		if name == "" {
			return nil, errors.New("project name or save path is required")
		}
		home, err := userHomeDir()
		if err != nil {
			return nil, fmt.Errorf("cannot determine home directory: %w", err)
		}
		savePath = filepath.Join(home, "KapiProjects", name)
	}

	// Expand ~ to the actual home directory (frontend may send ~/... paths).
	if strings.HasPrefix(savePath, "~/") || savePath == "~" {
		home, err := userHomeDir()
		if err == nil {
			savePath = filepath.Join(home, savePath[2:])
		}
	}

	// Normalize to <folder>/kapi.yaml: the recipe filename is fixed, so a
	// savePath that isn't already the recipe is treated as the project folder.
	if filepath.Base(savePath) != project.RecipeFileName {
		savePath = filepath.Join(savePath, project.RecipeFileName)
	}

	// Create parent directory.
	if err := os.MkdirAll(filepath.Dir(savePath), 0o755); err != nil {
		return nil, fmt.Errorf("create project directory: %w", err)
	}

	// The recipe this writes is a file a person will read and git will review,
	// so the locales go into it canonically whatever the form filled them with,
	// and a locale that names no language is refused before it is persisted.
	source := model.LocaleID("")
	if sourceLang != "" {
		id, lerr := locale.Canonical(sourceLang)
		if lerr != nil {
			return nil, fmt.Errorf("source language: %w", lerr)
		}
		source = id
	}
	targets := make([]model.LocaleID, 0, len(targetLangs))
	for _, l := range targetLangs {
		if l == "" {
			continue
		}
		id, lerr := locale.Canonical(l)
		if lerr != nil {
			return nil, fmt.Errorf("target language: %w", lerr)
		}
		targets = append(targets, id)
	}

	proj := &project.KapiProject{
		Version: project.CurrentVersion,
		Defaults: project.Defaults{
			SourceLanguage:  source,
			TargetLanguages: targets,
		},
		Flows: make(map[string]*flow.StepsSpec),
	}

	// Auto-populate plugins from installed plugins so the project
	// is immediately compatible with the user's environment.
	project.PopulatePlugins(proj, a.installedPluginList())

	if err := project.Save(savePath, proj); err != nil {
		return nil, fmt.Errorf("save project: %w", err)
	}

	displayName := projectDisplayName(proj, savePath)

	tabID := id.New()
	op := &openProject{
		ID:           tabID,
		Path:         savePath,
		Project:      proj,
		workspaceKey: workspaceKeyFor(proj, filepath.Dir(savePath)),
	}
	a.startWatcher(op)
	a.mu.Lock()
	a.projects[tabID] = op
	a.mu.Unlock()

	a.registerInWorkspace(op)
	return &TabInfo{ID: tabID, Name: displayName, Path: savePath, RecipeWritten: true}, nil
}

// startWatcher begins file system polling for a project tab.
func (a *App) startWatcher(op *openProject) {
	if op.Path == "" {
		return
	}
	dir := filepath.Dir(op.Path)
	if broadFolder(dir) {
		return
	}
	op.watcher = watchProjectFiles(a, op.ID, dir)
}

// projectDisplayName returns the project name for display purposes.
// If the project has an explicit name set in the YAML, use it.
// Otherwise derive it from the parent directory of the kapi.yaml recipe.
func projectDisplayName(proj *project.KapiProject, path string) string {
	if proj.Name != "" {
		return proj.Name
	}
	return filepath.Base(filepath.Dir(path))
}

// OpenProject opens a project folder as a tab and returns it. The path may be
// the folder, its kapi.yaml, or a file inside the folder, which opens the
// folder. If the project is already open in another tab, that tab is returned.
//
// A folder with no kapi.yaml opens on the recipe `kapi init` would write
// there, held in memory until a person changes something it holds (see
// ensureRecipe). A folder the workspace knows as a project whose recipe has
// since gone is refused, as is a folder that is gone.
//
// A development build opens no project over a person's own workspace
// (dataroot.CheckBuild): the tab would show the project without its context.
func (a *App) OpenProject(path string) (*TabInfo, error) {
	if err := dataroot.CheckBuild(); err != nil {
		return nil, err
	}
	target, err := resolveOpenTarget(path)
	if err != nil {
		return nil, err
	}
	path = target.recipe
	// A recipe that is gone from disk yields no tab. The check comes before
	// the already-open lookup on purpose: a tab opened before the file went
	// away still matches by path, and handing it back gives the frontend a
	// project that looks live until a page reads the recipe and fails. That is
	// what the walkthrough recorder filmed, its home wiped underneath a
	// backend that stayed up (#2560).
	if !target.exists {
		ok, reason := recipeStatus(path)
		if !ok && (reason == recipeGoneMoved || a.registeredCheckout(filepath.Dir(path))) {
			return nil, recipeGoneError(path, reason)
		}
	}

	// Check if already open. Two spellings of one file (one through a
	// symlink, as the workspace registry's canonical path and a path typed by
	// hand can be) are one project and one tab.
	a.mu.RLock()
	for _, op := range a.projects {
		if op.contextOnly {
			continue
		}
		if sameRecipePath(op.Path, path) || (op.unsaved.Load() && sameDir(filepath.Dir(op.Path), filepath.Dir(path))) {
			a.mu.RUnlock()
			info := tabInfoOf(op)
			return &info, nil
		}
	}
	a.mu.RUnlock()

	if !target.exists {
		return a.openFolder(path)
	}

	proj, err := project.Load(path)
	if err != nil {
		// A sample an older version of the app scaffolded is refreshed to the
		// one this version ships, its old copy kept beside it.
		name, _, refreshed, rerr := a.refreshStaleSample(filepath.Dir(path))
		if rerr != nil {
			return nil, fmt.Errorf("%w (refreshing the sample failed: %w)", err, rerr)
		}
		if !refreshed {
			return nil, err
		}
		a.seedSampleSessions(name, path)
		if proj, err = project.Load(path); err != nil {
			return nil, err
		}
	}
	tabID := id.New()
	op := &openProject{
		ID:           tabID,
		Path:         path,
		Project:      proj,
		workspaceKey: workspaceKeyFor(proj, filepath.Dir(path)),
	}

	// Auto-open project-scoped content memory and terms if present.
	a.autoOpenProjectResources(op)

	a.startWatcher(op)
	a.mu.Lock()
	a.projects[tabID] = op
	a.mu.Unlock()

	a.registerInWorkspace(op)
	a.startFirstLook(op)
	info := tabInfoOf(op)
	return &info, nil
}

// openFolder opens a folder that holds no kapi.yaml, on the recipe kapi init
// would write there. recipe is the path that recipe will have.
//
// The tab watches the folder and reads its block cache like any other. It is
// not registered in the workspace until its recipe is written: a registered
// checkout without a recipe reads everywhere as a project whose recipe was
// deleted.
func (a *App) openFolder(recipe string) (*TabInfo, error) {
	dir := filepath.Dir(recipe)
	// The draft keeps its state under the data root, so the folder is left as
	// it was found until its recipe is written.
	stateDir := host.DraftStateDir(dir)
	if err := dataroot.AdmitBuild(stateDir); err != nil {
		return nil, err
	}
	proj, draft, err := draftRecipe(context.Background(), dir, draftID(stateDir), a.draftSourceLocale(), a.initFormats())
	if err != nil {
		return nil, err
	}
	op := &openProject{
		ID:           id.New(),
		Path:         recipe,
		Project:      proj,
		draft:        draft,
		workspaceKey: workspaceKeyFor(proj, dir),
	}
	op.unsaved.Store(true)
	if err := a.hostEngine().BindDraftProject(dir, op.workspaceKey, stateDir, draft); err != nil {
		return nil, err
	}

	a.autoOpenProjectResources(op)

	a.startWatcher(op)
	a.mu.Lock()
	a.projects[op.ID] = op
	a.mu.Unlock()

	a.startFirstLook(op)
	info := tabInfoOf(op)
	return &info, nil
}

// UpdateProject replaces the in-memory project state for a tab.
// Called by the frontend to sync edits (content patterns, languages, etc.)
// back to the backend before operations like MatchContent.
func (a *App) UpdateProject(tabID string, proj *project.KapiProject) error {
	a.mu.Lock()
	op := a.projects[tabID]
	if op == nil {
		a.mu.Unlock()
		return fmt.Errorf("tab %q not found", tabID)
	}
	recipeChanged := !sameRecipe(op.Project, proj)
	a.languagesUsed(op.Project, proj)
	if proj != nil {
		// The recipe the frontend sends is the tab's own as edited, so a save
		// writes it over the file the tab read.
		proj.CarryBasis(op.Project)
	}
	op.Project = proj
	var err error
	if recipeChanged && op.unsaved.Load() {
		// A person changed a setting the recipe holds, in a folder opened
		// without a kapi.yaml. The first such change writes the file.
		err = a.ensureRecipeLocked(op)
	}
	a.mu.Unlock()
	if recipeChanged && err == nil {
		// A new collection or pattern names files the block cache has not
		// read, and the edit lives in memory until it is saved, so no file
		// changes for the watcher to see. The event asks the frontend to sync
		// the cache. It is not project-files-changed: a listener of that one
		// pushes its own copy of the recipe back through UpdateProject, which
		// would race the save this update may be part of.
		a.emitEvent("project-recipe-changed", tabID)
	}
	return err
}

// CloseProject removes a project tab, stops its file watcher,
// and closes any auto-opened content memory/terms handles.
func (a *App) CloseProject(tabID string) {
	a.mu.Lock()
	op := a.projects[tabID]
	delete(a.projects, tabID)
	a.mu.Unlock()
	if op == nil {
		return
	}
	a.releaseProjectResources(op)
}

// releaseProjectResources stops the file watcher and the first look, and
// releases the tab's borrowed store handles and memoized project store without
// removing the tab entry.
// CloseProject calls it before closing a tab. ResetSampleProject calls it before
// renaming the directory, then reloads the tab in place.
//
// Closing the memoized store prevents the reloaded tab from receiving a handle
// to a database at its old location.
func (a *App) releaseProjectResources(op *openProject) {
	op.stopFirstLook()
	if op.watcher != nil {
		op.watcher.stop()
		op.watcher = nil
	}
	if op.memoryHandle != "" {
		a.memoryHandles.Close(op.memoryHandle)
		op.memoryHandle = ""
	}
	if op.tbHandle != "" {
		a.tbHandles.Close(op.tbHandle)
		op.tbHandle = ""
	}
	if root, ok := projectRoot(op); ok {
		// A draft's binding goes with its tab, so a recipe written in the
		// folder from elsewhere is found the next time it opens.
		release := a.hostEngine().CloseProjectDB
		if op.unsaved.Load() {
			release = a.hostEngine().UnbindDraftProject
		}
		if err := release(root); err != nil {
			a.logger.Printf("close project store for %s: %v", root, err)
		}
	}
}

// autoOpenProjectResources registers the project's own content memory and terms
// as tab-scoped handles, when the project has them.
//
// Both are schemas inside the one store, so this borrows rather than opens: the
// handles share the engine's connection pool and closing one must not close it.
// Presence is a row question: every subsystem's schema exists from the store's
// first open, so the file says only that some command ran here. A project whose
// store holds nothing yet gets no handles, which is the state the Memories and
// Terms pages already read as "this project has none of its own" and fall back
// to the named stores from.
//
// It never CREATES the store: opening a tab is browsing, and browsing must not
// write. A project with no `work/store.db` in its checkout's state directory
// is left alone until something that genuinely has state to keep (an
// extract, a run, a seeded sample) makes one.
//
// A handle that is open stays as it is. The caller holds a.mu for a tab that
// other calls can reach.
func (a *App) autoOpenProjectResources(op *openProject) {
	root, ok := projectRoot(op)
	if !ok || (op.memoryHandle != "" && op.tbHandle != "") {
		return
	}
	if _, err := os.Stat(a.hostEngine().ProjectStorePath(root)); err != nil {
		return
	}
	db, err := a.hostEngine().ProjectDB(context.Background(), root)
	if err != nil {
		a.logger.Printf("open project store for %s: %v", root, err)
		return
	}
	ctx := context.Background()
	// Edits made in these views are context writes like any other, so the
	// handles are the projector's stores: each write is recorded in the
	// workspace's log before it is applied.
	writer, err := a.hostEngine().Projector(ctx, root)
	if err != nil {
		a.logger.Printf("open the context writer for %s: %v", root, err)
		return
	}
	if has, err := db.HasMemory(ctx); err == nil && has && op.memoryHandle == "" {
		if tm := writer.Memory(); tm != nil {
			op.memoryHandle = a.memoryHandles.Adopt(tm)
		}
	}
	if has, err := db.HasTerms(ctx); err == nil && has && op.tbHandle == "" {
		if tb := writer.Terms(); tb != nil {
			op.tbHandle = a.tbHandles.Adopt(tb)
		}
	}
}

// projectRoot is the directory holding a tab's recipe and its `.kapi/` state
// folder. False when the tab has no on-disk path yet (an unsaved project).
func projectRoot(op *openProject) (string, bool) {
	if op == nil || op.Path == "" {
		return "", false
	}
	if op.unsaved.Load() {
		// A folder opened without a recipe: its root is the folder, and the
		// recipe it will hold is not there to resolve from.
		return filepath.Dir(op.Path), true
	}
	layout, err := project.LayoutFor(op.Path)
	if err != nil {
		return "", false
	}
	return layout.Root, true
}

// ListTabs returns all open project tabs.
func (a *App) ListTabs() []TabInfo {
	a.mu.RLock()
	defer a.mu.RUnlock()
	var tabs []TabInfo
	for _, op := range a.projects {
		tabs = append(tabs, tabInfoOf(op))
	}
	return tabs
}

// SavedProjectSnapshot identifies the written recipe and the name stored in it.
type SavedProjectSnapshot struct {
	Tab  TabInfo `json:"tab"`
	Name string  `json:"name"`
}

// SaveProject writes a project to its file path.
func (a *App) SaveProject(tabID string) error {
	a.actionUsed("save_project")
	_, err := a.persistProject(tabID, nil, "", false)
	return err
}

// SaveProjectAs writes a project to a new file path.
func (a *App) SaveProjectAs(tabID, path string) error {
	a.actionUsed("save_project")
	if path == "" {
		return errors.New("project destination is empty")
	}
	_, err := a.persistProject(tabID, nil, path, false)
	return err
}

func (a *App) persistProject(tabID string, snapshot *project.KapiProject, path string, nameFromFolder bool) (*SavedProjectSnapshot, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	op := a.projects[tabID]
	if op == nil {
		return nil, fmt.Errorf("tab %q not found", tabID)
	}
	if op.contextOnly {
		return nil, errors.New("open a project folder to save its kapi.yaml")
	}
	if path == "" {
		path = op.Path
	}
	if path == "" {
		return nil, errors.New("project has no file path (use SaveProjectAs)")
	}
	if snapshot == nil {
		snapshot = op.Project
	}
	recipe := *snapshot
	root := filepath.Dir(path)
	if nameFromFolder {
		if name := filepath.Base(root); name != "" && name != "." && name != string(filepath.Separator) {
			recipe.Name = name
		}
	}
	previous := op.Project
	if path == op.Path {
		// The snapshot is the tab's recipe as edited: it is written only
		// while the file still holds what the tab read.
		recipe.CarryBasis(previous)
		op.Project = &recipe
		if err := a.saveRecipe(op); err != nil {
			op.Project = previous
			return nil, err
		}
	} else {
		for _, tab := range a.projects {
			if tab != op && sameRecipePath(tab.Path, path) {
				return nil, errors.New("the destination project is already open")
			}
		}
		if broadFolder(root) {
			return nil, errBroadFolder(root)
		}
		if err := project.Save(path, &recipe); err != nil {
			return nil, err
		}
		a.releaseProjectResources(op)
		op.Path, op.Project = path, &recipe
		op.unsaved.Store(false)
		op.draft = nil
		op.workspaceKey = workspaceKeyFor(&recipe, root)
		if err := project.EnsureLayout(project.LayoutAt(root)); err != nil {
			a.logger.Printf("create %s for %s: %v", project.StateDirName, path, err)
		}
		a.autoOpenProjectResources(op)
		a.registerInWorkspace(op)
		a.startWatcher(op)
		a.emitEvent("project:recipe-written", map[string]any{"tabID": tabID, "path": path})
	}
	a.languagesUsed(previous, &recipe)
	if !sameRecipe(previous, &recipe) {
		a.emitEvent("project-recipe-changed", tabID)
	}
	return &SavedProjectSnapshot{Tab: tabInfoOf(op), Name: recipe.Name}, nil
}

// GetProject returns the project for a tab.
func (a *App) GetProject(tabID string) *project.KapiProject {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if op := a.projects[tabID]; op != nil {
		return op.Project
	}
	return nil
}

// GetProjectPath returns the file path for a tab.
func (a *App) GetProjectPath(tabID string) string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if op := a.projects[tabID]; op != nil {
		return op.Path
	}
	return ""
}

// getOpenProject is a helper to get an open project by tab ID (caller must not hold mu).
func (a *App) getOpenProject(tabID string) *openProject {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.projects[tabID]
}

// --- Flow operations ---

// FlowInfo is the frontend-facing flow summary.
type FlowInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Source is where the project declares the flow: "inline" under the
	// recipe's flows:, or "file" in its flows_dir:.
	Source string `json:"source"`
	// Path is the flow's file, for a flow from flows_dir:. Such a flow is
	// edited in its file; saving it here would add an inline flow of its name.
	Path      string `json:"path,omitempty"`
	StepCount int    `json:"step_count"`
	// Steps names each step for the card's chip strip, in order.
	Steps []string `json:"steps,omitempty"`
	// Default is true when this flow is the project's defaults.flow.
	Default bool            `json:"default,omitempty"`
	Valid   bool            `json:"valid"`
	Issues  []FlowIssueInfo `json:"issues,omitempty"`
}

// FlowIssueInfo is a validation issue for a flow step.
type FlowIssueInfo struct {
	Tool    string `json:"tool"`
	Type    string `json:"type"` // "unknown" or "undeclared_plugin"
	Message string `json:"message"`
}

// ListFlows returns the project's own flows in a project tab with validation
// status: the recipe's inline flows, then the files in its flows_dir: that no
// inline flow shadows, each set ordered by name. They are the flows `kapi
// flows` lists for the project, and RunFlow resolves each name to the flow
// listed here.
func (a *App) ListFlows(tabID string) []FlowInfo {
	op := a.getOpenProject(tabID)
	if op == nil {
		return nil
	}

	// Validate all flows against the tool registry.
	pctx := project.NewProjectContext(op.Project, op.Path)
	allIssues := pctx.ValidateFlows(a.toolReg.ListWithSchemas())

	// Index issues by flow name.
	issuesByFlow := make(map[string][]FlowIssueInfo)
	for _, issue := range allIssues {
		issuesByFlow[issue.FlowName] = append(issuesByFlow[issue.FlowName], FlowIssueInfo{
			Tool:    issue.StepTool,
			Type:    issue.Type,
			Message: issue.Message,
		})
	}

	defaultFlow := op.Project.Defaults.Flow
	info := func(name, source, description, path string, spec *flow.StepsSpec) FlowInfo {
		issues := issuesByFlow[name]
		return FlowInfo{
			Name:        name,
			Description: description,
			Source:      source,
			Path:        path,
			StepCount:   len(spec.Steps),
			Steps:       flowStepLabels(spec.Steps),
			Default:     name == defaultFlow,
			Valid:       len(issues) == 0,
			Issues:      issues,
		}
	}
	infos := []FlowInfo{}
	inline := op.Project.FlowNames()
	slices.Sort(inline)
	for _, name := range inline {
		infos = append(infos, info(name, host.FlowSourceInline, "", "", op.Project.Flow(name)))
	}
	for _, def := range project.ListDirFlowsIn(filepath.Dir(op.Path), op.Project.FlowsDirIn(filepath.Dir(op.Path))) {
		if op.Project.Flow(def.Name) != nil {
			continue
		}
		if def.Err != nil {
			infos = append(infos, FlowInfo{
				Name:    def.Name,
				Source:  host.FlowSourceFile,
				Path:    def.Path,
				Default: def.Name == defaultFlow,
				Issues:  []FlowIssueInfo{{Type: "invalid", Message: def.Err.Error()}},
			})
			continue
		}
		infos = append(infos, info(def.Name, host.FlowSourceFile, def.Description, def.Path, def.Spec))
	}
	return infos
}

// projectFlow resolves a flow name against a tab's project the way `kapi run`
// does (host.ResolveProjectFlow): the recipe's inline flow, then the file of
// that name in its flows_dir:, then kapi's built-in flow of that name. An
// error when nothing declares the name or its file does not load.
func projectFlow(op *openProject, name string) (*flow.StepsSpec, error) {
	pf, err := host.ResolveProjectFlow(op.Project, filepath.Dir(op.Path), name, nil)
	if err != nil {
		return nil, err
	}
	if pf == nil {
		return nil, fmt.Errorf("flow %q not found", name)
	}
	return pf.Spec, nil
}

// GetFlow returns the StepsSpec of the flow a name resolves to in the tab's
// project (projectFlow), or nil when none does.
func (a *App) GetFlow(tabID, name string) *flow.StepsSpec {
	op := a.getOpenProject(tabID)
	if op == nil {
		return nil
	}
	spec, err := projectFlow(op, name)
	if err != nil {
		return nil
	}
	return spec
}

// SaveFlow saves or updates a flow in a project tab.
func (a *App) SaveFlow(tabID, name string, spec *flow.StepsSpec) error {
	a.actionUsed("edit_flow")
	a.mu.Lock()
	defer a.mu.Unlock()

	op := a.projects[tabID]
	if op == nil {
		return fmt.Errorf("tab %q not found", tabID)
	}
	if op.Project.Flows == nil {
		op.Project.Flows = make(map[string]*flow.StepsSpec)
	}
	op.Project.Flows[name] = spec
	return nil
}

// DeleteFlow removes a flow from a project tab.
func (a *App) DeleteFlow(tabID, name string) error {
	a.actionUsed("delete_flow")
	a.mu.Lock()
	defer a.mu.Unlock()

	op := a.projects[tabID]
	if op == nil {
		return fmt.Errorf("tab %q not found", tabID)
	}
	delete(op.Project.Flows, name)
	return nil
}

// --- Tool & format operations ---

// ToolInfo is the frontend-facing tool summary.
type ToolInfo struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name,omitempty"`
	Description string   `json:"description"`
	Category    string   `json:"category"`
	Source      string   `json:"source,omitempty"` // "built-in" or plugin name
	HasSchema   bool     `json:"has_schema"`
	Tags        []string `json:"tags,omitempty"`
	Requires    []string `json:"requires,omitempty"`

	// IO contract fields (Framework AD-006): port Consumes/Produces (IOPort).
	Cardinality   string   `json:"cardinality,omitempty"`    // "monolingual", "bilingual", "multilingual"
	DefaultLocale string   `json:"default_locale,omitempty"` // e.g., "qps" for pseudo-translate
	Consumes      []IOPort `json:"consumes,omitempty"`       // ports read upstream
	Produces      []IOPort `json:"produces,omitempty"`       // ports written
	SideEffects   []string `json:"side_effects,omitempty"`   // external interactions

	// IsSourceTransform reports whether the tool is a transformer: it may
	// rewrite source (AD-006); the placement pass validates its position.
	IsSourceTransform bool `json:"is_source_transform,omitempty"`

	// Recoverable marks a transformer that vaults originals for later restore
	// (redaction); the placement pass holds it to the remote-egress rule.
	Recoverable bool `json:"recoverable,omitempty"`
}

// IOPort is one entry of a tool's IO contract surfaced to the flow
// editor: the port type, the side it pertains to, and whether // port is optional (graceful degradation) vs required.
type IOPort struct {
	Type     string `json:"type"`
	Side     string `json:"side,omitempty"`
	Optional bool   `json:"optional,omitempty"`
	Layer    string `json:"layer,omitempty"`
}

// SetLocale configures the active locale for metadata Wails methods.
// Called from the React frontend whenever the user changes UI language.
// Empty or "en" disables localization; non-English locales load the
// matching MO catalog (embedded builtins + installed plugin catalogs).
// Returns the resolved locale so the frontend can confirm what took
// effect, which is useful when the request was "auto" and the backend chose.
func (a *App) SetLocale(locale string) string {
	// cliI18n.Resolve merges the framework catalogs with the CLI catalog
	// (command help, output chrome, and the desktop.menu.* labels), so the
	// native menu localizes from the same catalogs as the rest of the app.
	a.i18nMu.Lock()
	tr := a.resolveTranslator(locale)
	a.translator = tr
	a.i18nMu.Unlock()
	// Let the native menu (built in main) rebuild against the new translator.
	a.emitEvent("locale:changed", string(tr.Locale()))
	return string(tr.Locale())
}

// resolveTranslator makes the Translator for locale from kapi's own catalogs and
// those of the installed plugins. The caller holds i18nMu, so a change of the
// language and a change of the plugins cannot overwrite each other.
func (a *App) resolveTranslator(locale string) i18n.Translator {
	return cliI18n.Resolve(i18n.ResolveOptions{
		Flag:       locale,
		PluginDirs: pluginhost.Dirs(a.discoveredPlugins()),
		Warn:       func(err error) { a.logger.Printf("plugin: texts stay in English: %v", err) },
	})
}

// reloadPluginTexts takes in the translations of the plugins installed now, in
// the language already in use.
func (a *App) reloadPluginTexts() {
	a.i18nMu.Lock()
	defer a.i18nMu.Unlock()
	if a.translator != nil {
		a.translator = a.resolveTranslator(string(a.translator.Locale()))
	}
}

// T returns the active Translator. Safe to call before SetLocale:
// returns a NoopTranslator that passes source text through unchanged.
// Not exposed to Wails (lowercase methods are private); backend code
// reaches for it directly.
func (a *App) T() i18n.Translator {
	a.i18nMu.RLock()
	defer a.i18nMu.RUnlock()
	if a.translator == nil {
		return i18n.NoopTranslator{}
	}
	return a.translator
}

// ListTools returns all registered tools (built-in + plugin).
func (a *App) ListTools() []ToolInfo {
	return a.toolInfosFrom(a.toolReg.ListWithSchemas())
}

// ListProjectTools returns tools available for a project, filtered by the
// project's declared plugins. Built-in tools are always included; plugin
// tools are only included if the project declares the plugin.
func (a *App) ListProjectTools(tabID string) []ToolInfo {
	op := a.getOpenProject(tabID)
	if op == nil {
		return a.ListTools()
	}
	ctx := project.NewProjectContext(op.Project, op.Path)
	filtered := ctx.AllowedTools(a.toolReg.ListWithSchemas())
	return a.toolInfosFrom(filtered)
}

// ValidateProjectFlows checks all flows in a project for tool references
// that require undeclared plugins. Returns nil if all tools are available.
func (a *App) ValidateProjectFlows(tabID string) []project.FlowValidationIssue {
	op := a.getOpenProject(tabID)
	if op == nil {
		return nil
	}
	ctx := project.NewProjectContext(op.Project, op.Path)
	return ctx.ValidateFlows(a.toolReg.ListWithSchemas())
}

func (a *App) toolInfosFrom(all []registry.ToolInfo) []ToolInfo {
	t := a.T()
	infos := make([]ToolInfo, len(all))
	for i, info := range all {
		toIOPort := func(fs []schema.IOPort) []IOPort {
			if len(fs) == 0 {
				return nil
			}
			out := make([]IOPort, len(fs))
			for i, f := range fs {
				out[i] = IOPort{Type: f.Type, Side: f.Side.String(), Optional: f.Optional, Layer: f.Layer}
			}
			return out
		}
		consumes := toIOPort(info.Consumes)
		produces := toIOPort(info.Produces)
		var sideEffects []string
		for _, s := range info.SideEffects {
			sideEffects = append(sideEffects, string(s))
		}
		name := string(info.Name)
		scope := "tools." + name
		infos[i] = ToolInfo{
			Name:              name,
			DisplayName:       t.T(i18n.Scope(scope+".displayName"), info.DisplayName),
			Description:       t.T(i18n.Scope(scope+".description"), info.Description),
			Category:          info.Category,
			Source:            info.Source,
			HasSchema:         info.HasSchema,
			Tags:              info.Tags,
			Requires:          info.Requires,
			Cardinality:       string(info.Cardinality),
			DefaultLocale:     string(info.DefaultLocale),
			Consumes:          consumes,
			Produces:          produces,
			SideEffects:       sideEffects,
			IsSourceTransform: info.IsSourceTransform,
			Recoverable:       info.Recoverable,
		}
	}
	slices.SortFunc(infos, func(a, b ToolInfo) int { return cmp.Compare(a.Name, b.Name) })
	return infos
}

// GetToolSchema returns the configuration schema for a tool.
// When the schema has pre-built RawJSON (e.g. from a plugin schema file),
// it is used directly so that all extension metadata (x-editor, x-enumLabels,
// x-step, $defs, etc.) passes through to the frontend unchanged.
//
// For tools that require credentials, a "credential" property is injected
// into the schema with a credential-picker widget, and the manual provider
// fields (provider, apiKey, model) are made conditionally visible.
func (a *App) GetToolSchema(name string) map[string]any {
	s := a.toolReg.Schema(registry.ToolID(name))
	if s == nil {
		return nil
	}
	// Prefer raw JSON to preserve all extension fields.
	data := s.RawJSON
	if len(data) == 0 {
		var err error
		data, err = json.Marshal(s)
		if err != nil {
			return nil
		}
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		return nil
	}

	// Inject credential picker for tools that require credentials.
	if s.ToolMeta != nil && slices.Contains(s.ToolMeta.Requires, "credentials") {
		a.injectCredentialPicker(result)
	}

	return result
}

// injectCredentialPicker adds a "credential" property with a credential-picker
// widget to the schema and makes the manual provider/apiKey/model fields
// conditionally visible only when no credential is selected.
func (a *App) injectCredentialPicker(schema map[string]any) {
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		return
	}

	// Build credential options from the store.
	options := []map[string]any{
		{"value": "", "label": "Custom (manual entry)"},
	}
	for _, c := range a.credentials.List() {
		label := c.Name
		if c.Model != "" {
			label += " (" + c.Model + ")"
		}
		options = append(options, map[string]any{
			"value": c.Name,
			"label": label,
		})
	}

	// Add the credential property.
	props["credential"] = map[string]any{
		"type":        "string",
		"title":       "Credential",
		"description": "Saved credential to use for this tool",
		"default":     "",
		"options":     options,
		"ui:widget":   "credential-picker",
		"ui:order":    float64(-1), // show first in group
	}

	// Make manual provider fields conditionally visible (only when credential is empty).
	manualCondition := map[string]any{
		"field": "credential",
		"eq":    "",
	}
	for _, fieldName := range []string{"provider", "api_key", "model"} {
		if prop, ok := props[fieldName].(map[string]any); ok {
			prop["ui:visible"] = manualCondition
		}
	}

	// Add the credential field to whichever group holds the provider fields, so
	// it inherits that group's visibility. For a ToolGroup tool the provider
	// fields live in a member group (e.g. "ai:provider" for qa, "llm:provider"
	// for entity-extract) gated by the discriminator, so the credential picker
	// then appears only when that AI backend is selected, not in rules/ner mode.
	// Match by the group that contains "provider", which covers both the plain
	// "provider" group (translate) and the namespaced member groups.
	if groups, ok := schema["ui:groups"].([]any); ok {
		for _, g := range groups {
			group, ok := g.(map[string]any)
			if !ok {
				continue
			}
			fields, ok := group["fields"].([]any)
			if !ok {
				continue
			}
			if slices.Contains(fields, any("provider")) {
				// Prepend credential to the group fields.
				group["fields"] = append([]any{"credential"}, fields...)
				break
			}
		}
	}
}

// FormatInfo is the frontend-facing format summary.
type FormatInfo struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name,omitempty"`
	Extensions  []string `json:"extensions,omitempty"`
	MimeTypes   []string `json:"mime_types,omitempty"`
	HasReader   bool     `json:"has_reader"`
	HasWriter   bool     `json:"has_writer"`
	// Source is the registry source: "built-in" or a plugin's name. Engine is
	// the same provider under the name a person uses: "native" or the plugin.
	Source string `json:"source,omitempty"`
	Engine string `json:"engine"`
	// Priority ranks the format among its engine's formats claiming the same
	// extension; it never moves a file to another engine.
	Priority int `json:"priority"`
	// SharedExtensions lists the extensions a format of another engine also
	// claims: the ones the engine order decides for a file.
	SharedExtensions []string `json:"shared_extensions,omitempty"`
	HasSchema        bool     `json:"has_schema"`
}

// ListFormats returns all registered formats with full metadata.
func (a *App) ListFormats() []FormatInfo {
	// Deduplicate versioned entries: if both "okf_html" and "okf_html@1.48.0"
	// exist, keep only the bare name. Same logic as the CLI's formats list.
	allInfos := a.formatReg.FormatInfos()
	bareNames := make(map[string]bool, len(allInfos))
	for _, fi := range allInfos {
		name := string(fi.Name)
		if !strings.Contains(name, "@") {
			bareNames[name] = true
		}
	}

	t := a.T()
	engines := a.formatReg.ExtensionEngines()
	detector := a.formatReg.Detector()
	var infos []FormatInfo
	for _, fi := range allInfos {
		name := string(fi.Name)
		if idx := strings.LastIndex(name, "@"); idx > 0 {
			if bareNames[name[:idx]] {
				continue
			}
		}
		_, hasSchema := a.schemaReg.GetSchema(name)
		var shared []string
		for _, ext := range fi.Extensions {
			if len(engines[strings.ToLower(ext)]) > 1 {
				shared = append(shared, ext)
			}
		}
		infos = append(infos, FormatInfo{
			Name:             name,
			DisplayName:      t.T(i18n.Scope("formats."+name+".displayName"), fi.DisplayName),
			Extensions:       fi.Extensions,
			MimeTypes:        fi.MimeTypes,
			HasReader:        fi.HasReader,
			HasWriter:        fi.HasWriter,
			Source:           fi.Source,
			Engine:           registry.EngineName(fi.Source),
			Priority:         detector.Priority(name),
			SharedExtensions: shared,
			HasSchema:        hasSchema,
		})
	}
	return infos
}

// ListProjectFormats returns formats available for a project, filtered by
// the project's declared plugins. Built-in formats are always included.
func (a *App) ListProjectFormats(tabID string) []FormatInfo {
	op := a.getOpenProject(tabID)
	if op == nil {
		return a.ListFormats()
	}
	ctx := project.NewProjectContext(op.Project, op.Path)
	allowed := make(map[string]bool, len(ctx.AllowedSources))
	for _, s := range ctx.AllowedSources {
		allowed[s] = true
	}

	all := a.ListFormats()
	var filtered []FormatInfo
	for _, fi := range all {
		source := fi.Source
		if source == "" {
			source = registry.SourceBuiltIn
		}
		if allowed[source] {
			filtered = append(filtered, fi)
		}
	}
	return filtered
}

// DetectProjectFormat detects a format scoped to a project's declared plugins.
func (a *App) DetectProjectFormat(tabID, path string) string {
	op := a.getOpenProject(tabID)
	if op == nil {
		return a.DetectFormat(path)
	}
	ctx := project.NewProjectContext(op.Project, op.Path)
	return ctx.DetectFormat(a.formatReg, path)
}

// GetFormatSchema returns the configuration schema for a format filter.
// When the schema has pre-built RawJSON (e.g. loaded from a plugin schema file),
// it is used directly so that all extension metadata (x-editor, x-enumLabels,
// x-format, $defs, etc.) passes through to the frontend unchanged.
func (a *App) GetFormatSchema(formatName string) map[string]any {
	s, ok := a.schemaReg.GetSchema(formatName)
	if !ok {
		return nil
	}
	// Prefer raw JSON to preserve all extension fields.
	data := s.RawJSON
	if len(data) == 0 {
		var err error
		data, err = json.Marshal(s)
		if err != nil {
			return nil
		}
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		return nil
	}
	return result
}

// GetPluginDocs returns a summary of available plugin-contributed
// documentation. The manifest plugin model does not currently surface
// docs through the host, so this always returns nil, and the frontend
// degrades to "no docs available" gracefully.
func (a *App) GetPluginDocs() map[string]any {
	return nil
}

// GetFilterDoc returns documentation for a single filter by ID. The
// manifest plugin model does not currently surface docs, so this
// always returns nil.
func (a *App) GetFilterDoc(filterID string) map[string]any {
	return nil
}

// GetStepDoc returns documentation for a single pipeline step. The
// manifest plugin model does not currently surface docs, so this
// always returns nil.
func (a *App) GetStepDoc(stepID string) map[string]any {
	return nil
}

// --- Preset operations ---

// PresetInfo is the frontend-facing framework preset summary.
type PresetInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// FormatPresetInfo is the frontend-facing format preset summary.
type FormatPresetInfo struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Format      string         `json:"format"`
	Config      map[string]any `json:"config,omitempty"`
	Source      string         `json:"source,omitempty"` // "built-in", "plugin", "user", "bridge", "schema"
}

// ListPresets returns all available framework presets.
func (a *App) ListPresets() []PresetInfo {
	reg := preset.NewPresetRegistry()
	preset.RegisterBuiltins(reg)
	var infos []PresetInfo
	for _, p := range reg.ListFrameworkPresets() {
		infos = append(infos, PresetInfo{
			Name:        p.Name,
			Description: p.Description,
		})
	}
	return infos
}

// GetPresetDetails returns the full details of a framework preset.
func (a *App) GetPresetDetails(name string) map[string]any {
	reg := preset.NewPresetRegistry()
	preset.RegisterBuiltins(reg)
	for _, p := range reg.ListFrameworkPresets() {
		if p.Name == name {
			return map[string]any{
				"name":           p.Name,
				"description":    p.Description,
				"mappings":       p.Mappings,
				"exclude":        p.Exclude,
				"format_presets": p.FormatPresets,
				"flows":          p.Flows,
			}
		}
	}
	return nil
}

// ApplyPreset applies a framework preset to a project tab,
// setting content mappings, exclude patterns, and format presets.
func (a *App) ApplyPreset(tabID, presetName string) (*project.KapiProject, error) {
	a.actionUsed("apply_preset")
	a.mu.Lock()
	defer a.mu.Unlock()

	op := a.projects[tabID]
	if op == nil {
		return nil, fmt.Errorf("tab %q not found", tabID)
	}

	reg := preset.NewPresetRegistry()
	preset.RegisterBuiltins(reg)

	var fp *preset.FrameworkPreset
	for _, p := range reg.ListFrameworkPresets() {
		if p.Name == presetName {
			fp = p
			break
		}
	}
	if fp == nil {
		return nil, fmt.Errorf("preset %q not found", presetName)
	}

	// Apply mappings as content entries (bare entries).
	var entries []project.Collection
	for _, m := range fp.Mappings {
		var fmtSpec *project.FormatSpec
		if m.Format != "" {
			fmtSpec = &project.FormatSpec{Name: m.Format}
		}
		entries = append(entries, project.Collection{
			Path:   m.Local,
			Format: fmtSpec,
			Target: m.TargetPath,
		})
	}
	op.Project.Collections = entries
	op.Project.Preset = presetName

	return op.Project, nil
}

// DetectPreset scans the project directory for telltale files defined by
// each framework preset's Detect field and returns the matching preset name,
// or empty string if none match.
func (a *App) DetectPreset(tabID string) string {
	a.mu.RLock()
	op := a.projects[tabID]
	a.mu.RUnlock()
	if op == nil {
		return ""
	}
	basePath := filepath.Dir(op.Path)
	if basePath == "" {
		return ""
	}

	reg := preset.NewPresetRegistry()
	preset.RegisterBuiltins(reg)
	return reg.DetectFrameworkPreset(basePath)
}

// ListFormatPresets returns format presets for a specific format.
func (a *App) ListFormatPresets(format string) []FormatPresetInfo {
	reg := preset.NewPresetRegistry()
	preset.RegisterBuiltins(reg)
	// Also extract presets from loaded schemas (bridge configurations).
	a.schemaReg.ExtractPresets(reg)
	var infos []FormatPresetInfo
	for _, p := range reg.ListFormatPresets(format) {
		source := p.Source
		if source == "" {
			source = registry.SourceBuiltIn
		}
		infos = append(infos, FormatPresetInfo{
			Name:        p.Name,
			Description: p.Description,
			Format:      p.Format,
			Config:      p.Config,
			Source:      source,
		})
	}

	// Merge user presets from ~/.config/kapi/format-presets/{format}/*.json
	userPresets, _ := a.loadUserPresets(format)
	infos = append(infos, userPresets...)

	return infos
}

// SaveFormatPreset saves a user format preset to ~/.config/kapi/format-presets/{format}/{name}.json.
func (a *App) SaveFormatPreset(formatName, presetName string, config map[string]any) error {
	a.actionUsed("save_format_preset")
	if formatName == "" || presetName == "" {
		return errors.New("format name and preset name are required")
	}
	dir := a.userPresetDir(formatName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create preset directory: %w", err)
	}
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal preset config: %w", err)
	}
	path := filepath.Join(dir, presetName+".json")
	return os.WriteFile(path, data, 0o644)
}

// DeleteFormatPreset deletes a user format preset.
func (a *App) DeleteFormatPreset(formatName, presetName string) error {
	a.actionUsed("delete_format_preset")
	if formatName == "" || presetName == "" {
		return errors.New("format name and preset name are required")
	}
	path := filepath.Join(a.userPresetDir(formatName), presetName+".json")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("delete preset: %w", err)
	}
	return nil
}

// ListAllFormatPresets returns both built-in, plugin, and user presets for a format.
func (a *App) ListAllFormatPresets(formatName string) []FormatPresetInfo {
	return a.ListFormatPresets(formatName)
}

// userPresetDir returns the directory for user format presets.
func (a *App) userPresetDir(formatName string) string {
	return filepath.Join(kapiConfigDir(), "format-presets", formatName)
}

// loadUserPresets reads user presets from disk for a given format.
func (a *App) loadUserPresets(formatName string) ([]FormatPresetInfo, error) {
	dir := a.userPresetDir(formatName)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var presets []FormatPresetInfo
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var config map[string]any
		if err := json.Unmarshal(data, &config); err != nil {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		presets = append(presets, FormatPresetInfo{
			Name:   name,
			Format: formatName,
			Config: config,
			Source: "user",
		})
	}
	slices.SortFunc(presets, func(a, b FormatPresetInfo) int { return cmp.Compare(a.Name, b.Name) })
	return presets, nil
}

// --- Phase 3: Config rendering ---

// RenderFormatConfig converts form values to YAML or JSON format.
func (a *App) RenderFormatConfig(formatName string, config map[string]any, outputFormat string) (string, error) {
	if outputFormat == "" {
		outputFormat = "yaml"
	}

	// For bridge formats with a section map, reconstruct hierarchical config.
	rendered := config
	s, hasSchema := a.schemaReg.GetSchema(formatName)
	if hasSchema && len(s.SectionMap) > 0 {
		hierarchical := make(map[string]any)
		for key, val := range config {
			section, ok := s.SectionMap[key]
			if ok {
				sec, exists := hierarchical[section]
				if !exists {
					sec = make(map[string]any)
					hierarchical[section] = sec
				}
				sec.(map[string]any)[key] = val
			} else {
				hierarchical[key] = val
			}
		}
		rendered = hierarchical
	}

	switch strings.ToLower(outputFormat) {
	case "json":
		data, err := json.MarshalIndent(rendered, "", "  ")
		if err != nil {
			return "", fmt.Errorf("marshal JSON: %w", err)
		}
		return string(data), nil
	case "yaml", "yml":
		data, err := yaml.Marshal(rendered)
		if err != nil {
			return "", fmt.Errorf("marshal YAML: %w", err)
		}
		return string(data), nil
	default:
		return "", fmt.Errorf("unsupported output format: %s", outputFormat)
	}
}

// --- Phase 4: Ad-hoc format runner ---

// FormatPartInfo describes a single part from a format reader.
type FormatPartInfo struct {
	Type       string            `json:"type"`
	ID         string            `json:"id"`
	Summary    string            `json:"summary"`
	SourceText string            `json:"source_text,omitempty"`
	Properties map[string]string `json:"properties,omitempty"`
}

// RunFormatReader runs a format reader on a file and returns the parts.
func (a *App) RunFormatReader(formatName string, filePath string, config map[string]any) ([]FormatPartInfo, error) {
	a.actionUsed("try_format")
	if formatName == "" {
		return nil, errors.New("format name is required")
	}
	if filePath == "" {
		return nil, errors.New("file path is required")
	}

	// On-demand: if this format is read out-of-core by a plugin we don't have
	// yet (e.g. PDF via kapi-pdfium on a Linux/Windows desktop), fetch it from
	// the registry now so the reader below resolves. No-op once installed.
	a.ensureFormatPlugin(formatName)
	// For media formats the in-core reader exists, but OCR/ASR/demux need the
	// engine plugin (kapi-vision/asr/av); install it on first open. No-op once
	// the engine is available or for non-media formats.
	a.ensureMediaEngine(formatName, config)

	reader, err := a.formatReg.NewReader(registry.FormatID(formatName))
	if err != nil {
		return nil, fmt.Errorf("create reader: %w", err)
	}
	defer reader.Close()

	// Apply configuration if provided.
	if len(config) > 0 {
		if cfg := reader.Config(); cfg != nil {
			if err := cfg.ApplyMap(config); err != nil {
				a.logger.Printf("warn: apply config to reader: %v", err)
			}
		}
	}
	project.WireReadSkeleton(a.formatReg, formatName, reader)

	// Open the file.
	f, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("open file: %w", err)
	}
	defer f.Close()

	doc := &model.RawDocument{
		URI:      filePath,
		FormatID: formatName,
		Reader:   f,
		ReaderAt: f,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := format.OpenDocument(ctx, reader, doc); err != nil {
		return nil, fmt.Errorf("open document: %w", err)
	}

	var parts []FormatPartInfo
	for pr := range reader.Read(ctx) {
		if pr.Error != nil {
			return parts, fmt.Errorf("read error: %w", pr.Error)
		}
		parts = append(parts, partToInfo(pr.Part))
	}

	return parts, nil
}

// RunFormatReaderDialog shows a file dialog then runs the reader.
func (a *App) RunFormatReaderDialog(formatName string, config map[string]any) ([]FormatPartInfo, error) {
	if a.app == nil {
		return nil, errors.New("no application context")
	}

	path, err := a.app.Dialog.OpenFile().
		AddFilter("All Files", "*").
		PromptForSingleSelection()
	if err != nil {
		return nil, err
	}
	if path == "" {
		return nil, nil // user canceled
	}

	return a.RunFormatReader(formatName, path, config)
}

// partToInfo converts a model.Part to a FormatPartInfo for the frontend.
func partToInfo(p *model.Part) FormatPartInfo {
	info := FormatPartInfo{
		Type: p.Type.String(),
	}

	if p.Resource != nil {
		info.ID = p.Resource.ResourceID()
	}

	switch p.Type {
	case model.PartBlock:
		if b, ok := p.Resource.(*model.Block); ok {
			info.Summary = blockSummary(b)
			info.SourceText = blockSourceText(b)
			info.Properties = blockProperties(b)
		}
	case model.PartLayerStart:
		if l, ok := p.Resource.(*model.Layer); ok {
			info.Summary = "Layer: " + l.ResourceID()
			info.Properties = map[string]string{
				"name": l.Name,
			}
		}
	case model.PartData:
		info.Summary = "Structural data"
	}

	return info
}

// blockSummary returns a short summary of a Block's source content.
func blockSummary(b *model.Block) string {
	text := b.SourceText()
	if text == "" {
		return "(empty)"
	}
	if len(text) > 80 {
		return text[:80] + "..."
	}
	return text
}

// blockSourceText returns the full source text of a Block.
func blockSourceText(b *model.Block) string {
	return b.SourceText()
}

// blockProperties returns notable properties of a Block.
func blockProperties(b *model.Block) map[string]string {
	props := make(map[string]string)
	if n := countInlineCodeRuns(b.SourceRuns()); n > 0 {
		props["inline_codes"] = strconv.Itoa(n)
	}
	for _, loc := range b.TargetLocales() {
		props["target_"+string(loc)] = "present"
	}
	return props
}

// countInlineCodeRuns counts non-text runs (Ph / PcOpen / PcClose / Sub /
// Plural / Select) in a Run sequence.
func countInlineCodeRuns(runs []model.Run) int {
	n := 0
	for _, r := range runs {
		if r.Text == nil {
			n++
		}
	}
	return n
}

// --- Plugin operations ---

// PluginCapability describes a format or tool provided by a plugin.
type PluginCapability struct {
	Type        string   `json:"type"` // "format" or "tool"
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name,omitempty"`
	Extensions  []string `json:"extensions,omitempty"`
}

// PluginInfo is the frontend-facing plugin summary.
type PluginInfo struct {
	Name             string             `json:"name"`
	ID               string             `json:"id"` // unique identifier for this specific plugin installation
	Version          string             `json:"version"`
	FrameworkVersion string             `json:"framework_version,omitempty"`
	Type             string             `json:"type"`
	Description      string             `json:"description,omitempty"`
	Formats          []string           `json:"formats,omitempty"`
	Capabilities     []PluginCapability `json:"capabilities,omitempty"`
}

// ListPlugins returns installed manifest-driven plugins with metadata.
// Plugins are sourced from the pluginhost (populated by LoadPlugins).
func (a *App) ListPlugins() []PluginInfo {
	if a.host() == nil {
		return nil
	}

	t := a.T()
	var infos []PluginInfo
	for _, p := range a.host().Plugins() {
		m := p.Manifest
		// Derive a unique installation ID from the install dir; this
		// matches the on-disk layout {name}/{version} so the frontend
		// can distinguish multiple versions of the same plugin.
		pluginID := p.Name()
		if p.Dir != "" {
			pluginID = filepath.Base(filepath.Dir(p.Dir)) + "/" + filepath.Base(p.Dir)
		}

		var formats []string
		var caps []PluginCapability
		for _, f := range m.Capabilities.Formats {
			formats = append(formats, f.Name)
			caps = append(caps, PluginCapability{
				Type:        "format",
				Name:        f.Name,
				DisplayName: t.T(i18n.Scope("formats."+f.Name+".displayName"), f.DisplayName),
				Extensions:  f.Extensions,
			})
		}
		for _, c := range m.Capabilities.Commands {
			caps = append(caps, PluginCapability{
				Type: "command",
				Name: c.Name,
			})
		}
		for _, mt := range m.Capabilities.MCPTools {
			caps = append(caps, PluginCapability{
				Type: "mcp_tool",
				Name: mt.Name,
			})
		}

		infos = append(infos, PluginInfo{
			Name:         m.Plugin,
			ID:           pluginID,
			Version:      m.Version,
			Type:         pluginTypeFromManifest(m),
			Description:  t.T(i18n.Scope("plugins."+m.Plugin+".description"), m.Description),
			Formats:      formats,
			Capabilities: caps,
		})
	}
	return infos
}

// pluginTypeFromManifest classifies a manifest plugin by its dominant
// capability so the desktop UI can group entries (matches the legacy
// "format" / "tool" / "bundle" labels for visual continuity).
func pluginTypeFromManifest(m *pluginmanifest.Manifest) string {
	if m == nil {
		return ""
	}
	hasFmt := len(m.Capabilities.Formats) > 0
	hasCmd := len(m.Capabilities.Commands) > 0 || len(m.Capabilities.MCPTools) > 0
	switch {
	case hasFmt && hasCmd:
		return "bundle"
	case hasFmt:
		return "format"
	case hasCmd:
		return "tool"
	}
	return ""
}

// --- Utility ---

// VersionInfo describes the application version, mirroring the CLI's
// `kapi version` output (semantic version + git commit + build date).
type VersionInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildDate string `json:"build_date"`
}

// GetVersion returns the application version information.
func (a *App) GetVersion() VersionInfo {
	return VersionInfo{
		Version:   version.Version,
		Commit:    version.Commit,
		BuildDate: version.BuildDate,
	}
}

// GetHomeDir returns the user's home directory path.
func (a *App) GetHomeDir() string {
	home, _ := userHomeDir()
	return home
}

func (a *App) emitEvent(name string, data any) {
	if a.app != nil {
		a.app.Event.Emit(name, data)
	}
	a.eventMu.RLock()
	sink := a.eventSink
	a.eventMu.RUnlock()
	if sink != nil {
		sink(name, data)
	}
}

// InjectEventSink registers a listener that receives every emitted event, in
// addition to the Wails app. Used by the recording wbridge to stream events
// (plugin install progress, flow:event, …) to the browser over SSE. Passing nil
// clears the sink. The sink is invoked from arbitrary goroutines, so it must be
// safe for concurrent use.
//
// A free function, not a method: Wails binds every exported App method as a
// JS-callable RPC endpoint, and a raw func-typed parameter has no JSON
// representation, so wails3 generate bindings warns about it. wbridge is the
// only caller and it's plain Go, so this never needed a JS binding.
func InjectEventSink(a *App, sink func(name string, data any)) {
	a.eventMu.Lock()
	a.eventSink = sink
	a.eventMu.Unlock()
}

// defaultPluginDir is where the desktop installs plugins: the directory the
// CLI installs into and every probe searches (pluginhost.InstallTarget),
// so a plugin either front end installs is found by both.
func defaultPluginDir() string {
	dir, err := pluginhost.InstallTarget()
	if err != nil {
		// KAPI_PLUGINS_DIR_ONLY with no KAPI_PLUGINS_DIR: there is nowhere to
		// install, and discovery finds nothing either.
		return ""
	}
	return dir
}

// sameRecipePath reports whether two recipe paths name one file, following
// symlinks on either side; a path that cannot be resolved compares as written.
func sameRecipePath(a, b string) bool {
	if a == b {
		return true
	}
	ra, erra := filepath.EvalSymlinks(a)
	rb, errb := filepath.EvalSymlinks(b)
	if erra != nil || errb != nil {
		return false
	}
	return ra == rb
}

// withWarn is opts with OnWarn set.
func withWarn(opts pluginhost.DiscoverOptions, warn func(string)) pluginhost.DiscoverOptions {
	opts.OnWarn = warn
	return opts
}

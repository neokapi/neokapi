package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/pluginhost"
)

// `kapi share`: how far a project's rules reach, and a sync through the place
// they are shared.
//
// A project's context reaches as far as one of two rungs: this machine's
// workspace, or a Bowrain server (the plugin's `bowrain:` block, which keeps
// the context with `context: {backend: bowrain}`). Share names the rung in a
// person's words, connects the project to a Bowrain server, and syncs through
// it with the same sync `kapi context sync` runs.

// The rungs of the sharing ladder.
const (
	ShareRungMachine = "machine"
	ShareRungBowrain = "bowrain"
)

// ShareLabelBowrain names the ladder's top rung, and a bowrain context
// backend, on every surface a person reads.
const ShareLabelBowrain = "Managed on Bowrain"

// ShareViaBowrain is the place `kapi share --via` takes: a Bowrain server.
const ShareViaBowrain = "bowrain"

// bowrainPlugin is the registry name of the plugin that connects a project to
// a Bowrain server, and bowrainConnect the handler of its `kapi init`
// contribution, which does the connecting.
const (
	bowrainPlugin  = "bowrain"
	bowrainConnect = "init-connect"
)

// ShareRequest asks for one `kapi share`.
type ShareRequest struct {
	// Project is the recipe path. The file may not exist yet: a share that
	// names a place writes it.
	Project string
	// Via names the place to share through: bowrain. Empty syncs through the
	// place the recipe already names.
	Via string
	// Location is the Bowrain server's URL. A project already connected
	// needs none.
	Location string
	// Status reports the rung and the last sync without syncing.
	Status bool
	// Merged, PR, Merger, NoPush and FilesOnly pass to the sync with the
	// meaning ContextSyncRequest gives them.
	Merged    string
	PR        int
	Merger    string
	NoPush    bool
	FilesOnly bool
}

// ShareFile is one file a share wrote or found as it should be.
type ShareFile struct {
	// Path is project-relative and slash-separated.
	Path string `json:"path"`
	// Action is created, updated or kept, or what a sync did to a rules file.
	Action string `json:"action"`
}

// The actions a share reports for kapi.yaml.
const (
	ShareFileCreated = "created"
	ShareFileUpdated = "updated"
	ShareFileKept    = "kept"
)

// ShareRung is one rung of the ladder as `kapi share` prints it.
type ShareRung struct {
	Rung    string `json:"rung"`
	Label   string `json:"label"`
	Reach   string `json:"reach"`
	Current bool   `json:"current"`
	// Next is the command that moves the project to this rung.
	Next string `json:"next,omitempty"`
}

// ShareResult reports one `kapi share`.
type ShareResult struct {
	// Rung is where the project's rules reach: machine or bowrain.
	Rung string `json:"rung"`
	// Backend is the place the recipe shares the context through, nil when
	// it names none.
	Backend *ContextBackendInfo `json:"backend,omitempty"`
	// Server is the Bowrain server the recipe connects to, empty when none.
	Server string `json:"server,omitempty"`
	// Files are the files the share wrote or kept, kapi.yaml first.
	Files []ShareFile `json:"files,omitempty"`
	// Problem says what keeps the share from working as the recipe stands,
	// such as a recipe connected to Bowrain that keeps its context elsewhere,
	// and the command that fixes it. Empty when nothing does.
	Problem string `json:"problem,omitempty"`
	// Moved is the context a connect to Bowrain carried there, nil when the
	// share moved none.
	Moved *ContextMove `json:"moved,omitempty"`
	// Sync is what the sync did, nil when none ran.
	Sync *ContextSyncResult `json:"sync,omitempty"`
	// Status is how far apart this machine and the shared copy were at the
	// last sync, for a share that reports and does not sync.
	Status *workspace.SyncStatus `json:"status,omitempty"`
	// Ladder is every rung, printed when the rules stay on this machine.
	Ladder []ShareRung `json:"ladder,omitempty"`
	// BowrainPlugin reports whether the bowrain plugin is installed.
	BowrainPlugin bool `json:"bowrain_plugin"`

	now time.Time
}

// machineLabel names the first rung for the machine kapi runs on.
func machineLabel() string {
	if runtime.GOOS == "darwin" {
		return "On this Mac"
	}
	return "On this machine"
}

// shareLadder is the two rungs, with the current one marked.
func shareLadder(current string, plugin bool) []ShareRung {
	bowrainNext := "kapi share --via bowrain <server-url>"
	if !plugin {
		bowrainNext += "  (needs the kapi-bowrain plugin)"
	}
	return []ShareRung{
		{Rung: ShareRungMachine, Label: machineLabel(), Reach: "your rules, your assistants", Current: current == ShareRungMachine},
		{Rung: ShareRungBowrain, Label: ShareLabelBowrain, Reach: "a team queue, who kept what, the same screens in a browser",
			Current: current == ShareRungBowrain, Next: bowrainNext},
	}
}

// FormatText renders the share for a person.
func (r *ShareResult) FormatText(w io.Writer) error {
	width := 9
	for _, f := range r.Files {
		width = max(width, len(f.Path))
	}
	for _, f := range r.Files {
		fmt.Fprintf(w, "%-*s  %s\n", width, f.Path, f.Action)
	}
	if r.Ladder != nil {
		fmt.Fprintln(w, "How far your rules reach")
		for _, rung := range r.Ladder {
			mark := " "
			if rung.Current {
				mark = "*"
			}
			what := rung.Next
			if rung.Current || what == "" {
				what = rung.Reach
			}
			fmt.Fprintf(w, "  %s %-20s %s\n", mark, rung.Label, what)
		}
		return nil
	}
	fmt.Fprintln(w, r.rungLine())
	if r.Problem != "" {
		fmt.Fprintf(w, "  %s\n", r.Problem)
		return nil
	}
	if line := r.movedLine(); line != "" {
		fmt.Fprintf(w, "  %s\n", line)
	}
	if r.Sync != nil {
		if err := r.formatSync(w); err != nil {
			return err
		}
	} else if r.Backend != nil && r.Backend.Kind != project.ContextBackendLocal {
		fmt.Fprintf(w, "  %s\n", r.statusLine())
	}
	if r.Rung == ShareRungBowrain {
		fmt.Fprintln(w, "  send with kapi push · bring back with kapi pull")
	}
	return nil
}

// movedLine says where the context came from when the share moved it to
// Bowrain.
func (r *ShareResult) movedLine() string {
	if r.Moved == nil {
		return ""
	}
	return "context moved from this machine"
}

// rungLine names the rung and the place, such as
// "Managed on Bowrain · https://app.bowrain.cloud/acme/fernwell".
func (r *ShareResult) rungLine() string {
	if r.Rung == ShareRungBowrain {
		line := ShareLabelBowrain
		if r.Server != "" {
			line += " · " + r.Server
		}
		return line
	}
	return machineLabel() + " · your rules, your assistants"
}

// formatSync renders what the sync did under the rung line.
func (r *ShareResult) formatSync(w io.Writer) error {
	s := r.Sync
	if s.filesOnly {
		if s.RulesFiles == nil || len(s.RulesFiles.Files) == 0 {
			fmt.Fprintln(w, "  no rules files: the project's context holds no rules yet")
		}
		return s.RulesFiles.FormatNotice(w)
	}
	var parts []string
	var contacted time.Time
	if s.Push != nil {
		parts = append(parts, "pushed "+changeCount(s.Push.Pushed))
		contacted = s.Push.Contacted
	} else if s.Pull != nil {
		parts = append(parts, "pushed nothing")
	}
	if s.Pull != nil {
		parts = append(parts, "pulled "+changeCount(s.Pull.Merged))
		if contacted.IsZero() {
			contacted = s.Pull.Contacted
		}
	}
	if len(parts) > 0 {
		parts = append(parts, "last sync "+r.when(contacted))
		fmt.Fprintf(w, "  %s\n", strings.Join(parts, " · "))
	}
	if s.Pull != nil && s.Pull.Error != "" {
		fmt.Fprintf(w, "  note: %s\n", s.Pull.Error)
	}
	if s.Settle != nil {
		if err := s.Settle.FormatText(w); err != nil {
			return err
		}
	}
	if s.RulesFilesError != "" {
		fmt.Fprintf(w, "  the rules files could not be refreshed: %s\n", s.RulesFilesError)
	}
	return s.RulesFiles.FormatNotice(w)
}

// statusLine is how far apart this machine and the shared copy were at the
// last sync, without syncing.
func (r *ShareResult) statusLine() string {
	st := r.Status
	if st == nil {
		return "not synced from this machine yet"
	}
	push := waiting(st.ToPush, "push")
	if st.Contacted.IsZero() {
		return push + " · never synced"
	}
	line := push + " · " + waiting(st.ToPull, "pull") + " · last sync " + r.when(st.Contacted)
	if st.Error != "" {
		line += " (the place could not be reached)"
	}
	return line
}

// changeCount counts operations the way the share lines read them.
func changeCount(n int) string {
	if n == 0 {
		return "none"
	}
	return pluralUnit(n, "change", "changes")
}

// waiting counts the changes waiting for a push or a pull.
func waiting(n int, verb string) string {
	if n == 0 {
		return "nothing to " + verb
	}
	return pluralUnit(n, "change", "changes") + " to " + verb
}

// when says how long ago t was, in a person's words.
func (r *ShareResult) when(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	now := r.now
	if now.IsZero() {
		now = time.Now()
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return pluralUnit(int(d/time.Minute), "minute", "minutes") + " ago"
	case d < 24*time.Hour:
		return pluralUnit(int(d/time.Hour), "hour", "hours") + " ago"
	}
	return "on " + t.Local().Format("2006-01-02 15:04")
}

// Share reports how far the project's rules reach and syncs them through the
// place the recipe names. With Via set it first writes that place into the
// recipe, the way the desktop's Share section does, writing the recipe itself
// when the folder has none. With Status set it reports and does not sync.
func (a *App) Share(ctx context.Context, req ShareRequest) (*ShareResult, error) {
	if req.Project == "" {
		return nil, errors.New("share: no project path")
	}
	res := &ShareResult{BowrainPlugin: a.bowrainPlugin() != nil}
	if req.Via != "" {
		if req.Status {
			return nil, WithExitCode(ExitUsage, errors.New("--status reports where the rules reach and takes no --via"))
		}
		if err := a.shareVia(ctx, req, res); err != nil {
			return nil, err
		}
	} else if req.Location != "" {
		return nil, WithExitCode(ExitUsage, fmt.Errorf("%q names a place: give it with --via, such as kapi share --via bowrain %s", req.Location, req.Location))
	}
	if err := a.readRung(ctx, req.Project, res); err != nil {
		return nil, err
	}

	shared := res.Backend != nil && res.Backend.Kind != project.ContextBackendLocal
	switch {
	case req.Status:
		if !shared && res.Rung == ShareRungMachine {
			res.Ladder = shareLadder(res.Rung, res.BowrainPlugin)
		}
		return res, nil
	case req.FilesOnly || req.Merged != "":
	case !shared:
		if res.Rung == ShareRungMachine {
			res.Ladder = shareLadder(res.Rung, res.BowrainPlugin)
		}
		return res, nil
	}
	sync, err := a.SyncProjectContext(ctx, ContextSyncRequest{
		Project: req.Project, Merged: req.Merged, PR: req.PR, Merger: req.Merger,
		NoPush: req.NoPush, FilesOnly: req.FilesOnly,
	})
	if err != nil {
		return nil, err
	}
	res.Sync = &sync
	files := sync.RulesFiles.Changed()
	if req.FilesOnly && sync.RulesFiles != nil {
		files = sync.RulesFiles.Files
	}
	for _, f := range files {
		action := string(f.Action)
		if f.Action == RulesFileUnchanged {
			action = ShareFileKept
		}
		res.Files = append(res.Files, ShareFile{Path: f.Path, Action: action})
	}
	return res, nil
}

// readRung reads the recipe's place and server, and the last sync through the
// place without reaching it.
func (a *App) readRung(ctx context.Context, recipe string, res *ShareResult) error {
	res.Rung = ShareRungMachine
	if _, err := os.Stat(recipe); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	info, err := ResolveContextBackend(recipe)
	if split, ok := errors.AsType[*ContextSplitError](err); ok {
		// The recipe connects to Bowrain and keeps its context elsewhere: the
		// rung is Bowrain, and the problem says how to move the context.
		res.Rung, res.Server, res.Problem = ShareRungBowrain, split.Venue, split.Error()
		return nil
	}
	if err != nil {
		return err
	}
	res.Backend = &info
	if info.Kind != project.ContextBackendLocal {
		res.Status = a.ContextSyncStatus(ctx, filepath.Dir(recipe))
	}
	if server := recipeServer(recipe); server != "" {
		res.Rung, res.Server = ShareRungBowrain, server
	} else if info.Kind == project.ContextBackendBowrain {
		res.Rung, res.Server = ShareRungBowrain, info.Location
	}
	return nil
}

// RecipeRung is the rung a recipe's rules reach, read from the recipe alone
// as readRung reads it, without reaching the place: ShareRungMachine for a
// recipe that is absent or keeps them on this machine.
func RecipeRung(recipe string) (string, error) {
	if _, err := os.Stat(recipe); err != nil {
		if os.IsNotExist(err) {
			return ShareRungMachine, nil
		}
		return "", err
	}
	info, err := ResolveContextBackend(recipe)
	if _, ok := errors.AsType[*ContextSplitError](err); ok {
		return ShareRungBowrain, nil
	}
	if err != nil {
		return "", err
	}
	if recipeServer(recipe) != "" || info.Kind == project.ContextBackendBowrain {
		return ShareRungBowrain, nil
	}
	return ShareRungMachine, nil
}

// recipeServer is the URL of the Bowrain server the recipe connects to. The
// block belongs to the plugin, so a binary without it reads the plugin's
// recipe key directly.
func recipeServer(recipe string) string {
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return ""
	}
	if venue, ok := proj.Venue(); ok {
		return venue.URL
	}
	hint, ok := PluginHintFor(bowrainPlugin)
	if !ok {
		return ""
	}
	node, ok := proj.Extras[hint.RecipeKey]
	if !ok {
		return ""
	}
	var block struct {
		URL string `yaml:"url"`
	}
	if err := node.Decode(&block); err != nil || block.URL == "" {
		return "a Bowrain server"
	}
	return block.URL
}

// bowrainPlugin is the installed bowrain plugin, nil when it is not.
func (a *App) bowrainPlugin() *pluginhost.Plugin {
	if a.PluginHost == nil {
		return nil
	}
	return a.PluginHost.Plugin(bowrainPlugin)
}

// shareVia connects the project to the place req names. Bowrain is the one
// place a project's context is shared through.
func (a *App) shareVia(ctx context.Context, req ShareRequest, res *ShareResult) error {
	if req.Via != ShareViaBowrain {
		return WithExitCode(ExitUsage, fmt.Errorf("--via %q is not a place to share through; use %s <server-url>", req.Via, ShareViaBowrain))
	}
	return a.shareViaBowrain(ctx, req, res)
}

// ensureRecipe writes the draft `kapi init` writes when the folder has no
// recipe, and reports kapi.yaml as created or kept.
func (a *App) ensureRecipe(ctx context.Context, recipe string) (ShareFile, error) {
	file := ShareFile{Path: project.RecipeFileName, Action: ShareFileKept}
	if _, err := os.Stat(recipe); err == nil {
		return file, nil
	} else if !os.IsNotExist(err) {
		return file, err
	}
	a.InitRegistries()
	if _, err := InitProjectContext(ctx, filepath.Dir(recipe), InitOptions{Formats: a.FormatReg}); err != nil {
		return file, err
	}
	file.Action = ShareFileCreated
	return file, nil
}

// shareViaBowrain connects the project to a Bowrain server through the
// plugin's `kapi init --server` handler. Without the plugin nothing is
// written and the error says how to install it.
func (a *App) shareViaBowrain(ctx context.Context, req ShareRequest, res *ShareResult) error {
	plugin := a.bowrainPlugin()
	if plugin == nil {
		hint, _ := PluginHintFor(bowrainPlugin)
		return WithExitCode(ExitError, fmt.Errorf(
			"sharing on Bowrain needs the kapi-bowrain plugin, which is not installed: install it with `kapi plugin install %s` or `brew install %s`, then run kapi share --via bowrain <server-url>",
			hint.Plugin, hint.Formula))
	}
	// A project already connected moves its context and needs no server.
	connected := false
	if _, err := os.Stat(req.Project); err == nil {
		if _, ok, err := project.RecipeVenue(req.Project); err != nil {
			return err
		} else if ok {
			connected = true
		}
	}
	if req.Location == "" && !connected {
		return WithExitCode(ExitUsage, errors.New("--via bowrain needs the server: kapi share --via bowrain <server-url>"))
	}
	// The context moves with the project: the sync that follows the share
	// pushes everything this machine holds to Bowrain.
	move, err := readContextToMove(req.Project)
	if err != nil {
		return err
	}
	if !connected {
		if err := a.connectBowrain(ctx, plugin, req, res); err != nil {
			return err
		}
	}
	if err := setBowrainBackend(ctx, req.Project, res); err != nil {
		return err
	}
	res.Moved = move
	return nil
}

// ContextMove reports that a project carried its context to Bowrain when it
// was connected. The sync that follows the share pushes everything this
// machine holds to Bowrain.
type ContextMove struct {
	// From is the backend the context was kept on: local.
	From string `json:"from"`
}

// readContextToMove reports the context a connect to Bowrain carries there:
// the context this machine keeps. It answers nil when the context is already
// on Bowrain or there is no recipe yet.
func readContextToMove(recipe string) (*ContextMove, error) {
	if _, err := os.Stat(recipe); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	layout, err := project.LayoutFor(recipe)
	if err != nil {
		return nil, err
	}
	prev, err := declaredBackend(layout)
	if err != nil {
		return nil, err
	}
	if prev.Kind == project.ContextBackendBowrain {
		return nil, nil
	}
	return &ContextMove{From: prev.Kind}, nil
}

// setBowrainBackend writes `context: {backend: bowrain}` into the recipe.
func setBowrainBackend(ctx context.Context, recipe string, res *ShareResult) error {
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return fmt.Errorf("load project: %w", err)
	}
	want := project.ContextBackend{Backend: project.ContextBackendBowrain}
	if proj.Context != nil && *proj.Context == want {
		return nil
	}
	proj.Context = &want
	if err := project.SaveContext(ctx, recipe, proj); err != nil {
		return err
	}
	for i := range res.Files {
		if res.Files[i].Path == project.RecipeFileName {
			if res.Files[i].Action == ShareFileKept {
				res.Files[i].Action = ShareFileUpdated
			}
			return nil
		}
	}
	res.Files = append(res.Files, ShareFile{Path: project.RecipeFileName, Action: ShareFileUpdated})
	return nil
}

// holdsStateDir reports whether the project at root holds its state
// directory, asked through an os.Root on root so a .kapi that leads out of
// the project is not followed.
func holdsStateDir(root string) bool {
	r, err := os.OpenRoot(root)
	if err != nil {
		return false
	}
	defer r.Close()
	_, err = r.Lstat(project.StateDirName)
	return err == nil
}

// removeStateDir removes the project's state directory through an os.Root on
// root, which removes a link as the name it is and never what it points at.
func removeStateDir(root string) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return
	}
	defer r.Close()
	_ = r.RemoveAll(project.StateDirName)
}

// connectBowrain runs the plugin's connect handler on the project.
func (a *App) connectBowrain(ctx context.Context, plugin *pluginhost.Plugin, req ShareRequest, res *ShareResult) error {
	// The plugin's handler connects the project its recipe describes, so the
	// recipe is written first. A recipe this share wrote is taken away again
	// when the connect fails, and the folder is left as it was.
	root := filepath.Dir(req.Project)
	hadStateDir := holdsStateDir(root)
	file, err := a.ensureRecipe(ctx, req.Project)
	if err != nil {
		return err
	}
	before, err := os.ReadFile(req.Project)
	if err != nil {
		return err
	}
	args := []string{"command", bowrainConnect, "--server", req.Location}
	if err := pluginhost.RunContributionSubprocess(ctx, plugin, args, root); err != nil {
		if file.Action == ShareFileCreated {
			_ = rootpath.Remove(root, req.Project)
			if !hadStateDir {
				removeStateDir(root)
			}
		}
		return err
	}
	after, err := os.ReadFile(req.Project)
	if err != nil {
		return err
	}
	if file.Action == ShareFileKept && string(before) != string(after) {
		file.Action = ShareFileUpdated
	}
	res.Files = append(res.Files, file)
	return nil
}

package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/workspace"
)

// A project's context is shared through the backend its recipe declares under
// `context:` (core/project.ContextBackend). Sync is explicit: `kapi context
// sync` merges what other machines pushed and then writes what this one
// recorded, and every answer that reads the context says how far apart the two
// were at the last contact.

// RemoteOpener builds the remote for one backend kind. The S3 adapter
// registers itself this way, so this package does not link its client.
type RemoteOpener func(ctx context.Context, spec project.ContextBackend) (workspace.Remote, error)

var (
	remoteOpenersMu sync.RWMutex
	remoteOpeners   = map[string]RemoteOpener{}
)

// RegisterContextRemote makes a backend kind available to every project.
func RegisterContextRemote(kind string, open RemoteOpener) {
	remoteOpenersMu.Lock()
	defer remoteOpenersMu.Unlock()
	remoteOpeners[kind] = open
}

// HasContextRemote reports whether this build can open a backend of the kind:
// local, file and git always, any other kind once a package registered it.
func HasContextRemote(kind string) bool {
	switch kind {
	case project.ContextBackendLocal, project.ContextBackendFile, project.ContextBackendGit:
		return true
	}
	remoteOpenersMu.RLock()
	defer remoteOpenersMu.RUnlock()
	return remoteOpeners[kind] != nil
}

// ContextBackendInfo says which backend a project's context is shared
// through, and where that choice was made.
type ContextBackendInfo struct {
	// Kind is local, file, git, s3 or bowrain.
	Kind string `json:"kind"`
	// Location is where a shared backend keeps the context.
	Location string `json:"location,omitempty"`
	// From is "recipe" when kapi.yaml declares the backend, "venue" when it
	// declares none and connects the project to Bowrain, which then keeps the
	// context, and "default" when it declares neither and the context stays on
	// this machine.
	From string `json:"from"`
	// Status is how far apart this machine and the backend were at the last
	// contact. Empty for a local backend.
	Status *workspace.SyncStatus `json:"status,omitempty"`

	spec project.ContextBackend
	// folderInfo identifies an approved folder as it was resolved; the
	// remote refuses to open another directory at its path.
	folderInfo fs.FileInfo
}

// FormatText renders the backend for a reader.
func (b ContextBackendInfo) FormatText(w io.Writer) error {
	where := b.Kind
	if b.Location != "" {
		where += " (" + b.Location + ")"
	}
	switch {
	case b.Kind == project.ContextBackendBowrain && b.From == "venue":
		fmt.Fprintf(w, "Context: %s (%s), where the recipe connects the project.\n", ShareLabelBowrain, b.Location)
	case b.Kind == project.ContextBackendBowrain:
		fmt.Fprintf(w, "Context: %s (%s), declared in the recipe.\n", ShareLabelBowrain, b.Location)
	case b.From == "recipe":
		fmt.Fprintf(w, "Context backend: %s, declared in the recipe.\n", where)
	default:
		fmt.Fprintln(w, "Context backend: local. The context stays on this machine; declare context.backend in kapi.yaml to share it.")
	}
	if b.Status != nil {
		fmt.Fprintln(w, SyncLine(b.Status))
	}
	return nil
}

// SyncLine renders how far apart this machine and the backend are, the way
// every answer that reads the context reports it.
func SyncLine(st *workspace.SyncStatus) string {
	if st == nil {
		return ""
	}
	line := fmt.Sprintf("Context: %d to push%s", st.ToPush, pushedSplit(st.ToPush, st.ToPushLogged))
	if st.Contacted.IsZero() {
		// Nothing has been read from the backend, so what waits there is not
		// known: saying 0 would claim it is empty.
		return line + "; what waits to pull is not known until the first pull (run `kapi context sync`)."
	}
	line += fmt.Sprintf(", %d to pull", st.ToPull)
	switch {
	case st.Error != "":
		line += fmt.Sprintf(" (the backend could not be reached at %s)", st.Contacted.Local().Format("2006-01-02 15:04"))
	default:
		line += fmt.Sprintf(" (as of %s)", st.Contacted.Local().Format("2006-01-02 15:04"))
	}
	return line + "."
}

// pushedSplit says how many of the operations a push counts `kapi context log`
// lists, when not all of them. The rest are store writes made by keeping a rule
// or importing a voice or terms. They travel with the context and are not
// context operations of their own.
func pushedSplit(total, logged int) string {
	if total == 0 || logged == total {
		return ""
	}
	return fmt.Sprintf(" (%d in `kapi context log`, %s)", logged,
		pluralUnit(total-logged, "store write", "store writes"))
}

// recipeContextBackend reads the recipe's `context:` block and nothing else.
// The recipe is read through the folder that holds it, so a recipe that is a
// link out of its project is refused.
func recipeContextBackend(recipePath string) (*project.ContextBackend, error) {
	data, err := rootpath.ReadFile(filepath.Dir(recipePath), recipePath)
	if err != nil {
		return nil, err
	}
	var head struct {
		Context *project.ContextBackend `yaml:"context"`
	}
	if err := yaml.Unmarshal(data, &head); err != nil {
		return nil, fmt.Errorf("%s: %w", recipePath, err)
	}
	if err := head.Context.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", recipePath, err)
	}
	return head.Context, nil
}

// ContextBackend reports which backend the project's context is shared
// through, and how far apart this machine and it were at the last contact.
func (a *App) ContextBackend(ctx context.Context, projectPath string) (ContextBackendInfo, error) {
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return ContextBackendInfo{}, err
	}
	w, err := a.Projector(ctx, layout.Root)
	if err != nil {
		return ContextBackendInfo{}, err
	}
	info, err := resolveBackend(layout)
	if err != nil {
		return info, err
	}
	if s, err := a.contextSync(ctx, layout, info, w, false); err == nil && s != nil {
		st, err := s.Status(ctx)
		if err == nil {
			info.Status = &st
		}
	}
	return info, nil
}

// ResolveContextBackend reads which backend a recipe shares its project's
// context through, and where. It reads the recipe and nothing else: it opens
// no store and leaves Status empty, so a surface listing many projects can ask
// it of each one. ContextSyncStatus answers how far apart the two are.
func ResolveContextBackend(recipePath string) (ContextBackendInfo, error) {
	layout, err := project.LayoutFor(recipePath)
	if err != nil {
		return ContextBackendInfo{}, err
	}
	return resolveBackend(layout)
}

// resolveBackend reads the backend the recipe declares. A recipe connected
// to Bowrain keeps its context there: with no `context:` block the backend is
// bowrain, and a block naming any other backend is refused with the command
// that moves the context.
func resolveBackend(layout project.Layout) (ContextBackendInfo, error) {
	declared, err := recipeContextBackend(layout.RecipePath)
	if err != nil {
		return ContextBackendInfo{}, err
	}
	venue, onBowrain, err := project.RecipeVenue(layout.RecipePath)
	if err != nil {
		return ContextBackendInfo{}, err
	}
	from := "recipe"
	switch {
	case onBowrain && declared == nil:
		declared, from = &project.ContextBackend{Backend: project.ContextBackendBowrain}, "venue"
	case onBowrain && declared.Kind() != project.ContextBackendBowrain:
		info, err := describeBackend(layout, *declared, from)
		if err != nil {
			return ContextBackendInfo{}, err
		}
		return ContextBackendInfo{}, &ContextSplitError{Recipe: layout.RecipePath, Venue: venue.URL, Backend: info.Kind, Location: info.Location}
	case declared == nil:
		declared, from = &project.ContextBackend{}, "default"
	}
	return describeBackend(layout, *declared, from)
}

// declaredBackend reads the backend the recipe's `context:` block names,
// local when it names none, without the Bowrain rule resolveBackend applies.
// Moving the context to Bowrain reads the place it moves from through it.
func declaredBackend(layout project.Layout) (ContextBackendInfo, error) {
	declared, err := recipeContextBackend(layout.RecipePath)
	if err != nil {
		return ContextBackendInfo{}, err
	}
	if declared == nil {
		return describeBackend(layout, project.ContextBackend{}, "default")
	}
	return describeBackend(layout, *declared, "recipe")
}

// describeBackend fills in where a backend spec keeps the context.
func describeBackend(layout project.Layout, spec project.ContextBackend, from string) (ContextBackendInfo, error) {
	info := ContextBackendInfo{From: from, Kind: spec.Kind(), spec: spec}
	if spec.Kind() == project.ContextBackendFile {
		if err := checkContextPath(spec.Path); err != nil {
			return ContextBackendInfo{}, err
		}
	}
	if spec.Kind() == project.ContextBackendFile && !filepath.IsAbs(spec.Path) {
		info.spec.Path = filepath.Join(layout.Root, spec.Path)
	}
	switch spec.Kind() {
	case project.ContextBackendFile:
		info.Location = info.spec.Path
	case project.ContextBackendGit:
		info.Location = workspace.NewGitRemote("", spec.Remote, spec.Ref).Describe().Location
	case project.ContextBackendS3:
		info.Location = "s3://" + spec.Bucket + "/" + spec.Prefix
	case project.ContextBackendBowrain:
		venue, err := project.ReadContextVenue(layout.RecipePath)
		if err != nil {
			return ContextBackendInfo{}, err
		}
		info.spec.Venue = &venue
		info.Location = venue.URL
	}
	return info, nil
}

// RefuseSplitContext refuses writing a `context:` block that keeps the
// context away from the Bowrain project the recipe connects to. A recipe with
// no `bowrain:` block takes any backend.
func RefuseSplitContext(recipe string, spec project.ContextBackend) error {
	venue, onBowrain, err := project.RecipeVenue(recipe)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !onBowrain {
		return err
	}
	if !spec.Shared() || spec.Kind() == project.ContextBackendBowrain {
		// A local spec removes the block, and a recipe connected to Bowrain
		// with no block keeps its context there.
		return nil
	}
	return fmt.Errorf("%s connects the project to Bowrain (%s), which keeps its context; it cannot be shared through %s as well",
		filepath.Base(recipe), venue.URL, spec.Kind())
}

// ContextSplitError refuses a recipe that connects its project to Bowrain and
// keeps the context somewhere else. Bowrain reviews content against the
// project's context, so a project on Bowrain keeps its context there.
type ContextSplitError struct {
	Recipe   string
	Venue    string
	Backend  string
	Location string
}

func (e *ContextSplitError) Error() string {
	where := e.Backend
	if e.Location != "" {
		where += " (" + e.Location + ")"
	}
	if e.Backend == project.ContextBackendLocal {
		where = "this machine"
	}
	return fmt.Sprintf("%s connects the project to Bowrain (%s) and keeps its context on %s. "+
		"A project on Bowrain keeps its context there: run `kapi share --via bowrain` to move it.",
		filepath.Base(e.Recipe), e.Venue, where)
}

// openRemote builds the remote a backend names.
func openRemote(ctx context.Context, layout project.Layout, info ContextBackendInfo) (workspace.Remote, error) {
	spec := info.spec
	switch spec.Kind() {
	case project.ContextBackendLocal:
		return nil, nil
	case project.ContextBackendFile:
		remote := workspace.NewFileRemote(spec.Path)
		if info.folderInfo != nil {
			remote.Expect(info.folderInfo)
		}
		return remote, nil
	case project.ContextBackendGit:
		repo, ok := workspace.GitRepoRoot(ctx, layout.Root)
		if !ok {
			return nil, fmt.Errorf("the recipe keeps the context on a git ref, and %s is not in a git repository", layout.Root)
		}
		return workspace.NewGitRemote(repo, spec.Remote, spec.Ref), nil
	}
	remoteOpenersMu.RLock()
	open := remoteOpeners[spec.Kind()]
	remoteOpenersMu.RUnlock()
	if open == nil {
		return nil, fmt.Errorf("this build of kapi has no %s backend", spec.Kind())
	}
	return open(ctx, spec)
}

// contextSync links the project to its backend; nil for a local one. A
// folder backend is linked only once the person allowed it
// (requireContextStore): with ask set, a person at a terminal is asked, and
// otherwise the sync is refused with the command that approves.
func (a *App) contextSync(ctx context.Context, layout project.Layout, info ContextBackendInfo, w *projector.Projector, ask bool) (*workspace.Sync, error) {
	if !w.Logged() || info.Kind == project.ContextBackendLocal {
		return nil, nil
	}
	folder, err := a.requireContextStore(ctx, layout, info, ask)
	if err != nil {
		return nil, err
	}
	if folder.Resolved != "" {
		info.spec.Path, info.folderInfo = folder.Resolved, folder.Info
	}
	remote, err := openRemote(ctx, layout, info)
	if err != nil || remote == nil {
		return nil, err
	}
	ws, err := a.Workspace(ctx)
	if err != nil {
		return nil, err
	}
	return ws.NewSync(remote, w.Key(), w.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds, Judge: projector.JudgePulled}), nil
}

// projectSync resolves the project's backend and links it, refusing a local
// one with the way to declare another.
func (a *App) projectSync(ctx context.Context, projectPath string) (*workspace.Sync, error) {
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return nil, err
	}
	w, err := a.Projector(ctx, layout.Root)
	if err != nil {
		return nil, err
	}
	info, err := resolveBackend(layout)
	if err != nil {
		return nil, err
	}
	if info.Kind == project.ContextBackendLocal {
		return nil, errors.New("there is nowhere to sync with: the recipe declares no context backend. Declare one in kapi.yaml, for example `context: {backend: git}`")
	}
	s, err := a.contextSync(ctx, layout, info, w, true)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, errors.New("this project's store has no workspace log to sync")
	}
	return s, nil
}

// ContextPull reports what a pull merged.
type ContextPull struct {
	workspace.PullReport
	Seconds float64 `json:"seconds"`
}

// FormatText renders a pull.
func (r ContextPull) FormatText(w io.Writer) error {
	switch {
	case r.Empty:
		fmt.Fprintf(w, "Nothing has been shared through %s yet.\n", describeRemote(r.Remote))
	case r.Merged == 0:
		fmt.Fprintf(w, "Up to date with %s.\n", describeRemote(r.Remote))
	default:
		from := ""
		if r.Checkpoint != "" {
			from = ", starting from checkpoint " + workspace.ShortOpID(r.Checkpoint)
		}
		fmt.Fprintf(w, "Pulled %s from %s%s in %.1fs.\n",
			pluralUnit(r.Merged, "operation", "operations"), describeRemote(r.Remote), from, r.Seconds)
	}
	if r.Error != "" {
		fmt.Fprintf(w, "  note: %s\n", r.Error)
	}
	if r.PassedOverTotal > 0 {
		fmt.Fprintf(w, "  note: passed over %s in the folder that kapi does not read, such as a link: %s\n",
			pluralUnit(r.PassedOverTotal, "entry", "entries"), quotedList(r.PassedOver, r.PassedOverTotal))
	}
	fmt.Fprintln(w, SyncLine(&r.SyncStatus))
	return nil
}

// ContextPush reports what a push wrote.
type ContextPush struct {
	workspace.PushReport
	Seconds float64 `json:"seconds"`
}

// FormatText renders a push.
func (r ContextPush) FormatText(w io.Writer) error {
	if r.Pushed == 0 {
		fmt.Fprintf(w, "Nothing to push to %s.\n", describeRemote(r.Remote))
	} else {
		fmt.Fprintf(w, "Pushed %s%s to %s in %.1fs.\n",
			pluralUnit(r.Pushed, "operation", "operations"), pushedSplit(r.Pushed, r.PushedLogged),
			describeRemote(r.Remote), r.Seconds)
	}
	if r.Checkpoint != "" {
		fmt.Fprintf(w, "Wrote a checkpoint through %s for a fast first pull.\n", workspace.ShortOpID(r.Checkpoint))
	}
	fmt.Fprintln(w, SyncLine(&r.SyncStatus))
	return nil
}

// describeRemote names the place a pull or a push reached. A bowrain backend
// is named for the product and the project, never by its kind.
func describeRemote(d workspace.RemoteDescriptor) string {
	if d.Kind == project.ContextBackendBowrain {
		return "Bowrain (" + d.Location + ")"
	}
	return d.Kind + " " + d.Location
}

// PullProjectContext merges what other machines pushed to the project's
// backend and applies it to the stores.
func (a *App) PullProjectContext(ctx context.Context, projectPath string) (ContextPull, error) {
	s, err := a.projectSync(ctx, projectPath)
	if err != nil {
		return ContextPull{}, err
	}
	start := time.Now()
	report, err := s.Pull(ctx)
	res := ContextPull{PullReport: report, Seconds: time.Since(start).Seconds()}
	return res, syncError(err, "pull", res.ToPush)
}

// PushProjectContext writes the operations this machine recorded to the
// project's backend.
func (a *App) PushProjectContext(ctx context.Context, projectPath string) (ContextPush, error) {
	s, err := a.projectSync(ctx, projectPath)
	if err != nil {
		return ContextPush{}, err
	}
	start := time.Now()
	report, err := s.Push(ctx)
	res := ContextPush{PushReport: report, Seconds: time.Since(start).Seconds()}
	return res, syncError(err, "push", res.ToPush)
}

// StageVenueContextPush computes the context ledger objects the project's
// Bowrain backend does not hold, for `kapi push` to carry in the transaction
// that stores the project's content. The caller confirms the staged push once
// the venue reports the push applied; until then the operations count as
// unpushed, and the next push stages them again.
//
// It returns nil when the recipe keeps its context anywhere but on the venue
// (`context: {backend: bowrain}`), when the project's store keeps no log, and
// when every operation is already on the venue.
func (a *App) StageVenueContextPush(ctx context.Context, projectPath string) (*workspace.StagedPush, error) {
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return nil, err
	}
	info, err := resolveBackend(layout)
	if err != nil {
		return nil, err
	}
	if info.Kind != project.ContextBackendBowrain {
		return nil, nil
	}
	w, err := a.Projector(ctx, layout.Root)
	if err != nil {
		return nil, err
	}
	s, err := a.contextSync(ctx, layout, info, w, false)
	if err != nil || s == nil {
		return nil, err
	}
	staged, err := s.StagePush(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the context ledger the venue lacks: %w", err)
	}
	return staged, nil
}

// ContextSync reports a pull and a push through one remote; each is nil when
// it was not asked for.
type ContextSync struct {
	Pull *ContextPull `json:"pull,omitempty"`
	Push *ContextPush `json:"push,omitempty"`
}

// SyncProjectContextWith pulls the project's context from a remote the
// caller holds, then pushes what this machine recorded to it, whatever
// backend the recipe declares. It is how the browser engine shares a
// project's context through a folder the page was given access to, which no
// recipe can name. What the workspace knows about the remote is kept, keyed
// by the remote's descriptor, so the next sync with it moves only what is
// new.
func (a *App) SyncProjectContextWith(ctx context.Context, projectPath string, remote workspace.Remote, pull, push bool) (ContextSync, error) {
	var res ContextSync
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return res, err
	}
	w, ws, err := a.projectLog(ctx, layout)
	if err != nil {
		return res, err
	}
	s := ws.NewSync(remote, w.Key(), w.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds, Judge: projector.JudgePulled})
	if pull {
		start := time.Now()
		report, err := s.Pull(ctx)
		res.Pull = &ContextPull{PullReport: report, Seconds: time.Since(start).Seconds()}
		if err != nil {
			return res, syncError(err, "pull", res.Pull.ToPush)
		}
	}
	if push {
		start := time.Now()
		report, err := s.Push(ctx)
		res.Push = &ContextPush{PushReport: report, Seconds: time.Since(start).Seconds()}
		if err != nil {
			return res, syncError(err, "push", res.Push.ToPush)
		}
	}
	return res, nil
}

// syncError explains a failed pull or push and gives it its exit code.
func syncError(err error, verb string, queued int) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, workspace.ErrRemoteUnreachable):
		return WithExitCode(ExitUnreachable, fmt.Errorf(
			"%w\nNothing changed here at the %s. %s to be shared; run `kapi context sync` again when the backend is reachable",
			err, verb, pluralUnit(queued, "operation waits", "operations wait")))
	case errors.Is(err, workspace.ErrObjectExists):
		return fmt.Errorf("%w\nThe backend holds a file this machine was about to write with other bytes. "+
			"That happens when two machines share one kapi data directory; give each machine its own", err)
	}
	return err
}

// ContextSyncStatus reports how far apart this machine and the project's
// backend were at the last contact, without reaching the backend. It is nil
// for a project whose context stays on this machine, and for one whose
// backend cannot be resolved.
func (a *App) ContextSyncStatus(ctx context.Context, root string) *workspace.SyncStatus {
	layout, err := project.LayoutFor(root)
	if err != nil {
		return nil
	}
	w, err := a.Projector(ctx, layout.Root)
	if err != nil {
		return nil
	}
	info, err := resolveBackend(layout)
	if err != nil || info.Kind == project.ContextBackendLocal {
		return nil
	}
	s, err := a.contextSync(ctx, layout, info, w, false)
	if err != nil || s == nil {
		return nil
	}
	st, err := s.Status(ctx)
	if err != nil {
		return nil
	}
	return &st
}

// ContextSyncRequest asks for one sync of a project's context with the backend
// its recipe declares.
type ContextSyncRequest struct {
	// Project is the recipe path.
	Project string
	// Merged, PR and Merger name a change that reached the default branch, as
	// ContextSettleRequest takes them. With Merged set, the sync also records
	// the evidence the change carries and establishes what it backs, between
	// the pull and the push.
	Merged string
	PR     int
	Merger string
	// NoPush reads what others shared and shares nothing back: a gate or a
	// fresh runner that only needs the context to answer from.
	NoPush bool
	// FilesOnly writes the project's rules files from the context this
	// machine holds and does nothing else: no pull, no settling, no push. It
	// writes them in a project that has none yet (host/rulesfiles.go).
	FilesOnly bool
}

// ContextSyncResult reports what one sync did: the pull, the settling a merge
// asked for, and the push. Pull and Push are nil when the recipe declares no
// backend and the sync only settled a merge here.
type ContextSyncResult struct {
	Pull   *ContextPull         `json:"pull,omitempty"`
	Settle *ContextSettleResult `json:"settle,omitempty"`
	Push   *ContextPush         `json:"push,omitempty"`
	// RulesFiles is what refreshing the rules files did once the context was
	// merged and settled: nil for a project that has none.
	RulesFiles *RulesFilesResult `json:"rules_files,omitempty"`
	// RulesFilesError says why the rules files could not be refreshed. The
	// sync itself succeeded.
	RulesFilesError string `json:"rules_files_error,omitempty"`
	// filesOnly says the sync wrote the rules files and nothing else.
	filesOnly bool
}

// FormatText renders a sync in the order it ran.
func (r ContextSyncResult) FormatText(w io.Writer) error {
	if r.filesOnly {
		return r.RulesFiles.FormatText(w)
	}
	if err := r.formatSync(w); err != nil {
		return err
	}
	return r.formatRulesFiles(w)
}

// formatSync renders the pull, the settling and the push.
func (r ContextSyncResult) formatSync(w io.Writer) error {
	if r.Pull != nil {
		if err := r.Pull.FormatText(w); err != nil {
			return err
		}
	}
	if r.Settle != nil {
		if err := r.Settle.FormatText(w); err != nil {
			return err
		}
	}
	if r.Push != nil {
		return r.Push.FormatText(w)
	}
	if r.Pull == nil && r.Settle != nil {
		_, err := fmt.Fprintln(w, "The recipe declares no context backend, so the context stays on this machine.")
		return err
	}
	return nil
}

// SyncProjectContext pulls what other machines shared through the project's
// backend, settles the merge the request names, and then pushes what this
// machine recorded. A pull that fails stops the sync before anything is
// pushed. A project whose recipe declares no backend has nothing to sync with:
// that is an error, unless the request names a merge, which is settled here.
// NoPush stops after the pull and the settling.
func (a *App) SyncProjectContext(ctx context.Context, req ContextSyncRequest) (ContextSyncResult, error) {
	var res ContextSyncResult
	if (req.PR != 0 || req.Merger != "") && req.Merged == "" {
		return res, errors.New("a pull request number and a merger describe a merge: name it with --merged")
	}
	if req.FilesOnly {
		if req.Merged != "" || req.NoPush {
			return res, errors.New("--files-only writes the rules files and nothing else: it takes no --merged or --no-push")
		}
		files, err := a.WriteRulesFiles(ctx, req.Project)
		if err != nil {
			return res, err
		}
		res.RulesFiles, res.filesOnly = files, true
		return res, nil
	}
	s, err := a.projectSync(ctx, req.Project)
	if err != nil && req.Merged == "" {
		return res, err
	}
	if s != nil {
		start := time.Now()
		report, perr := s.Pull(ctx)
		res.Pull = &ContextPull{PullReport: report, Seconds: time.Since(start).Seconds()}
		if perr != nil {
			return res, syncError(perr, "pull", res.Pull.ToPush)
		}
	}
	if req.Merged != "" {
		settled, serr := a.SettleContext(ctx, ContextSettleRequest{
			Project: req.Project, Merged: req.Merged, PR: req.PR, Merger: req.Merger,
		})
		if serr != nil {
			return res, serr
		}
		res.Settle = &settled
	}
	if s != nil && !req.NoPush {
		start := time.Now()
		report, perr := s.Push(ctx)
		res.Push = &ContextPush{PushReport: report, Seconds: time.Since(start).Seconds()}
		if perr != nil {
			return res, syncError(perr, "push", res.Push.ToPush)
		}
	}
	// What was merged and settled is what the rules files state.
	files, ferr := a.RefreshRulesFiles(ctx, req.Project)
	if ferr != nil {
		res.RulesFilesError = ferr.Error()
	}
	res.RulesFiles = files
	return res, nil
}

// formatRulesFiles reports the rules files a sync changed, after what it
// merged, or why they could not be refreshed.
func (r ContextSyncResult) formatRulesFiles(w io.Writer) (err error) {
	defer func() {
		if err == nil && r.RulesFilesError != "" {
			_, err = fmt.Fprintf(w, "The rules files could not be refreshed: %s\n", r.RulesFilesError)
		}
	}()
	changed := r.RulesFiles.Changed()
	if len(changed) > 0 {
		if err := (&RulesFilesResult{Files: changed}).FormatText(w); err != nil {
			return err
		}
	}
	return r.RulesFiles.FormatNotice(w)
}

// quotedList prints names a shared folder supplies, each quoted so a control
// character in one reaches the terminal as an escape rather than as itself,
// and says how many of total it leaves out.
func quotedList(names []string, total int) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = strconv.Quote(name)
	}
	out := strings.Join(quoted, ", ")
	if more := total - len(names); more > 0 {
		out += fmt.Sprintf(", and %d more", more)
	}
	return out
}

package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/core/workspace"
)

// A project's context is shared through the server project its recipe's
// `server:` block connects to, and stays on this machine when the recipe has
// none (core/project.ContextBackend). `kapi context sync` merges what other
// machines pushed and then writes what this one recorded. Every answer that
// reads the context says how far apart the two were at the last contact.

// RemoteOpener builds the remote for one backend kind. The server backend
// registers itself this way (host/venue/contextbackend), so this package does
// not link its client.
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
// local always, bowrain once a package registered it.
func HasContextRemote(kind string) bool {
	if kind == project.ContextBackendLocal {
		return true
	}
	remoteOpenersMu.RLock()
	defer remoteOpenersMu.RUnlock()
	return remoteOpeners[kind] != nil
}

// ContextBackendInfo says which backend a project's context is shared
// through, and where that choice was made.
type ContextBackendInfo struct {
	// Kind is local or server.
	Kind string `json:"kind"`
	// Location is where a shared backend keeps the context.
	Location string `json:"location,omitempty"`
	// From is "venue" when the recipe connects the project to a server,
	// which then keeps the context, and "default" when it does not and the
	// context stays on this machine.
	From string `json:"from"`
	// Status is how far apart this machine and the backend were at the last
	// contact. Empty for a local backend.
	Status *workspace.SyncStatus `json:"status,omitempty"`

	spec project.ContextBackend
}

// travelsWithContent reports whether a push of the project's content carries
// its context: the context lives on a server, and the project is in a
// workspace there. A server keeps no context for a project in no workspace,
// so an unclaimed project pushes its content alone.
func (b ContextBackendInfo) travelsWithContent() bool {
	return b.Kind == project.ContextBackendVenue && project.ParseVenueURL(b.Location).Workspace != ""
}

// FormatText renders the backend for a reader.
func (b ContextBackendInfo) FormatText(w io.Writer) error {
	if b.Kind == project.ContextBackendVenue {
		fmt.Fprintf(w, "Context: connected to %s, where kapi.yaml connects the project.\n", b.Location)
	} else {
		fmt.Fprintln(w, "Context: on this machine only. Connect the project to a server with `kapi init --server` to share it.")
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
	case strings.Contains(st.Error, workspace.ErrRemoteUnreachable.Error()):
		line += fmt.Sprintf(" (the backend could not be reached at %s)", st.Contacted.Local().Format("2006-01-02 15:04"))
	case st.Error != "":
		line += fmt.Sprintf(" (the last contact failed at %s)", st.Contacted.Local().Format("2006-01-02 15:04"))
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

// refuseRetiredKeys refuses a recipe that carries a key recipes no longer have,
// as loading it does: a `context:` block, or a server block under its earlier
// key, which read by its present key alone is a project with no server. The
// recipe is read through the folder that holds it, so a recipe that is a link
// out of its project is refused.
func refuseRetiredKeys(recipePath string) error {
	data, err := rootpath.ReadFile(filepath.Dir(recipePath), recipePath)
	if err != nil {
		return err
	}
	return project.CheckRetiredKeys(recipePath, data)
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
	if s, err := a.contextSync(ctx, info, w); err == nil && s != nil {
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

// resolveBackend reads where the recipe shares the project's context: through
// the server its `server:` block connects to, or on this machine when it has
// none.
func resolveBackend(layout project.Layout) (ContextBackendInfo, error) {
	if err := refuseRetiredKeys(layout.RecipePath); err != nil {
		return ContextBackendInfo{}, err
	}
	_, onVenue, err := project.RecipeVenue(layout.RecipePath)
	if err != nil {
		return ContextBackendInfo{}, err
	}
	if onVenue {
		return describeBackend(layout, project.ContextBackend{Backend: project.ContextBackendVenue}, "venue")
	}
	return describeBackend(layout, project.ContextBackend{}, "default")
}

// describeBackend fills in where a backend spec keeps the context.
func describeBackend(layout project.Layout, spec project.ContextBackend, from string) (ContextBackendInfo, error) {
	info := ContextBackendInfo{From: from, Kind: spec.Kind(), spec: spec}
	if spec.Kind() == project.ContextBackendVenue {
		venue, err := project.ReadContextVenue(layout.RecipePath)
		if err != nil {
			return ContextBackendInfo{}, err
		}
		info.spec.Venue = &venue
		info.Location = venue.URL
	}
	return info, nil
}

// openRemote builds the remote a backend names.
func openRemote(ctx context.Context, info ContextBackendInfo) (workspace.Remote, error) {
	spec := info.spec
	if spec.Kind() == project.ContextBackendLocal {
		return nil, nil
	}
	remoteOpenersMu.RLock()
	open := remoteOpeners[spec.Kind()]
	remoteOpenersMu.RUnlock()
	if open == nil {
		return nil, fmt.Errorf("this build of kapi has no %s backend", spec.Kind())
	}
	return open(ctx, spec)
}

// contextSync links the project to its backend; nil for a local one.
func (a *App) contextSync(ctx context.Context, info ContextBackendInfo, w *projector.Projector) (*workspace.Sync, error) {
	if !w.Logged() || info.Kind == project.ContextBackendLocal {
		return nil, nil
	}
	remote, err := openRemote(ctx, info)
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
		return nil, errors.New("there is nowhere to sync with: the context stays on this machine. Connect the project to a server to share it: `kapi init --server`")
	}
	s, err := a.contextSync(ctx, info, w)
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
	// Waiting is connector.ContextExchange's, for this pull.
	Waiting []connector.WaitingChange `json:"waiting,omitempty"`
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
	connector.WriteWaiting(w, r.Waiting)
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
	// Review names what the push left waiting for review on a remote that
	// reviews governed terms, nil when nothing waits.
	Review *ContextReview `json:"review,omitempty"`
	// LeftToReview, OutsideRegion and InEffect are connector.ContextExchange's,
	// for this push.
	LeftToReview  []string `json:"left_to_review,omitempty"`
	OutsideRegion []string `json:"outside_region,omitempty"`
	InEffect      []string `json:"in_effect,omitempty"`
}

// ContextReview names the governed terms a push left waiting for review,
// the change-set they wait in, and the page that reviews it. They take
// effect when a reviewer merges the change-set.
type ContextReview struct {
	Waiting     []string `json:"waiting"`
	ChangesetID string   `json:"changeset_id"`
	URL         string   `json:"url,omitempty"`
}

// reviewWaiter is a remote that reports what a push left waiting for review.
type reviewWaiter interface {
	WaitingForReview() (terms []string, changesetID, link string)
	// LeftToReview names the rules answered since the last call whose answer
	// stands as a suggestion, because somebody else's change to them waits.
	LeftToReview() []string
	// OutsideRegion names the terms sent since the last call for a point
	// outside the region their sender manages terms in, whose changes stand as
	// suggestions.
	OutsideRegion() []string
	// InEffect names the terms and rules changed since the last call that took
	// effect without a reviewer, because nobody but their sender could approve
	// them.
	InEffect() []string
}

// pushed is the report of a push through s that took seconds.
func pushed(s *workspace.Sync, report workspace.PushReport, seconds float64) *ContextPush {
	out := &ContextPush{PushReport: report, Seconds: seconds}
	if rw, ok := s.Remote().(reviewWaiter); ok {
		if terms, id, link := rw.WaitingForReview(); id != "" {
			out.Review = &ContextReview{Waiting: terms, ChangesetID: id, URL: link}
		}
		out.LeftToReview, out.OutsideRegion, out.InEffect = rw.LeftToReview(), rw.OutsideRegion(), rw.InEffect()
	}
	return out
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
	if r.Review != nil {
		if len(r.Review.Waiting) == 1 {
			fmt.Fprintf(w, "1 term waits for review in change-set %s: %s. It takes effect when it merges.\n",
				r.Review.ChangesetID, r.Review.Waiting[0])
		} else {
			fmt.Fprintf(w, "%d terms wait for review in change-set %s: %s. They take effect when it merges.\n",
				len(r.Review.Waiting), r.Review.ChangesetID, strings.Join(r.Review.Waiting, ", "))
		}
		if r.Review.URL != "" {
			fmt.Fprintf(w, "Review it at %s\n", r.Review.URL)
		}
	}
	connector.WriteInEffect(w, r.InEffect)
	connector.WriteLeftToReview(w, r.LeftToReview)
	connector.WriteOutsideRegion(w, r.OutsideRegion)
	fmt.Fprintln(w, SyncLine(&r.SyncStatus))
	return nil
}

// describeRemote names the place a pull or a push reached. A server backend,
// the one remote that judges what it is sent, is named for the product and
// the project, never by its kind.
func describeRemote(d workspace.RemoteDescriptor) string {
	if d.Governed {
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
	return a.pullContext(ctx, projectPath, s)
}

// refuseRedactedSend refuses to share the context of the project at
// projectPath while kapi.yaml turns a redaction policy on
// (project.KapiProject.RefuseRedactedPush). The log holds the content memory's
// entries, notes and terms as they were recorded.
func refuseRedactedSend(projectPath string) error {
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return err
	}
	p, err := project.LoadWithOptions(layout.RecipePath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return err
	}
	return p.RefuseRedactedPush()
}

// PushProjectContext writes the operations this machine recorded to the
// project's backend.
func (a *App) PushProjectContext(ctx context.Context, projectPath string) (ContextPush, error) {
	if err := refuseRedactedSend(projectPath); err != nil {
		return ContextPush{}, err
	}
	s, err := a.projectSync(ctx, projectPath)
	if err != nil {
		return ContextPush{}, err
	}
	if err := a.RefuseOpenChoices(ctx, projectPath); err != nil {
		return ContextPush{}, err
	}
	start := time.Now()
	report, err := s.Push(ctx)
	res := *pushed(s, report, time.Since(start).Seconds())
	if err != nil {
		return res, syncError(a.AskAgain(ctx, projectPath, err), "push", res.ToPush)
	}
	return res, nil
}

// StageVenueContextPush computes the context ledger objects the project's
// Bowrain backend does not hold, for `kapi push` to carry in the transaction
// that stores the project's content. The caller confirms the staged push once
// the venue reports the push applied; until then the operations count as
// unpushed, and the next push stages them again.
//
// It returns nil when the recipe connects the project to no server, when the
// project is in no workspace there, when the project's store keeps no log, and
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
	if !info.travelsWithContent() {
		return nil, nil
	}
	if err := refuseRedactedSend(projectPath); err != nil {
		return nil, err
	}
	if err := a.RefuseOpenChoices(ctx, layout.Root); err != nil {
		return nil, err
	}
	w, err := a.Projector(ctx, layout.Root)
	if err != nil {
		return nil, err
	}
	s, err := a.contextSync(ctx, info, w)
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
	if push {
		if err := refuseRedactedSend(projectPath); err != nil {
			return res, err
		}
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
		open, err := conflictsOf(ctx, w)
		if err != nil {
			return res, err
		}
		if len(open) > 0 {
			nameAuthors(ctx, remote, open)
			return res, &connector.BothChangedError{Conflicts: open}
		}
		start := time.Now()
		report, err := s.Push(ctx)
		res.Push = pushed(s, report, time.Since(start).Seconds())
		if err != nil {
			return res, syncError(err, "push", res.Push.ToPush)
		}
	}
	return res, nil
}

// syncError explains a failed pull or push and gives it its exit code.
func syncError(err error, verb string, queued int) error {
	var foreign *workspace.ForeignProjectError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &foreign):
		return fmt.Errorf("%w\n%s", err, foreignProjectHint(foreign))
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

// foreignProjectHint says how a checkout comes to answer to the project its
// backend holds, when the backend records the project's context under another
// key than the checkout: the recipe's id:, or with none its name.
func foreignProjectHint(e *workspace.ForeignProjectError) string {
	if strings.HasPrefix(string(e.Segment), project.IDPrefix) {
		return fmt.Sprintf("The server project records its context under %s, and this checkout under %s, which is "+
			"the id: in kapi.yaml or, when kapi.yaml has none, its name. Set `id: %s` in kapi.yaml and run the command again",
			e.Segment, e.Project, e.Segment)
	}
	return fmt.Sprintf("The server project records its context under the name %q, and this checkout under %s. "+
		"Set `name: %s` in kapi.yaml, remove any id: there, and run the command again", e.Segment, e.Project, e.Segment)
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
	s, err := a.contextSync(ctx, info, w)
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
	// NoFiles merges the context and leaves the rules files as they are: a
	// gate that reads the context from a store of its own, in a checkout
	// whose committed rules files it must not rewrite.
	NoFiles bool
}

// ContextSyncResult reports what one sync did: the pull, the settling a merge
// asked for, and the push. Pull and Push are nil when the recipe declares no
// backend and the sync only settled a merge here.
type ContextSyncResult struct {
	Pull   *ContextPull         `json:"pull,omitempty"`
	Settle *ContextSettleResult `json:"settle,omitempty"`
	Push   *ContextPush         `json:"push,omitempty"`
	// Conflicts lists what this checkout and another member both changed. The
	// sync sends nothing before somebody chooses.
	Conflicts []connector.ContextConflict `json:"conflicts,omitempty"`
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
	connector.WriteOpenConflicts(w, r.Conflicts)
	if r.Push != nil {
		return r.Push.FormatText(w)
	}
	if r.Pull == nil && r.Settle != nil {
		_, err := fmt.Fprintln(w, "kapi.yaml declares no context backend, so the context stays on this machine.")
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
		if req.Merged != "" || req.NoPush || req.NoFiles {
			return res, errors.New("--files-only writes the rules files and nothing else: it takes no --merged, --no-push or --no-files")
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
	if s != nil && !req.NoPush {
		if err := refuseRedactedSend(req.Project); err != nil {
			return res, fmt.Errorf("%w. `kapi context sync --no-push` reads what others shared and sends nothing", err)
		}
	}
	if s != nil {
		pulled, perr := a.pullContext(ctx, req.Project, s)
		res.Pull = &pulled
		if perr != nil {
			return res, perr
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
	if s != nil {
		if res.Conflicts, err = a.NamedContextConflicts(ctx, req.Project); err != nil {
			return res, err
		}
	}
	if s != nil && !req.NoPush {
		if len(res.Conflicts) > 0 {
			return res, &connector.BothChangedError{Conflicts: res.Conflicts}
		}
		start := time.Now()
		report, perr := s.Push(ctx)
		res.Push = pushed(s, report, time.Since(start).Seconds())
		if perr != nil {
			perr = a.AskAgain(ctx, req.Project, perr)
			if both, ok := errors.AsType[*connector.BothChangedError](perr); ok {
				res.Conflicts = both.Conflicts
			}
			return res, syncError(perr, "push", res.Push.ToPush)
		}
	}
	if req.NoFiles {
		return res, nil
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

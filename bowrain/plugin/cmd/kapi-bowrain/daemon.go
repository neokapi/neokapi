// Mode-C daemon entry point for the bowrain plugin (#438 phase 7).
//
// kapi spawns this binary as `kapi-bowrain daemon` and communicates with
// it over a Unix socket using gRPC. The daemon implements:
//
//   - SourceConnectorService, push/pull/status/list operations on a
//     bowrain-tracked .kapi project.
//   - DaemonControlService, Health and Shutdown lifecycle RPCs.
//
// Daemon lifecycle:
//
//  1. Bind a Unix socket at $TMPDIR/kapi-bowrain-<PID>.sock with mode 0600.
//  2. Print one JSON line on stdout: {"socket":"…","version":"…","pid":N}.
//  3. Serve gRPC on the socket; remain alive across multiple RPCs.
//  4. Exit on Shutdown RPC, SIGTERM/SIGINT, or idle timeout.

// The daemon caches *Project instances by absolute root path so repeated
// RPCs against the same project reuse the loaded recipe and sync cache.
//
// One App serves the whole process. Its ProjectDB accessor memoizes one store
// handle per project root, so a daemon serving five projects holds five
// handles and never two on one file. The store's in-process write gate needs
// that to order a push's decision staging against other writes in this
// process. app.Shutdown (deferred in runDaemon) closes them.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/neokapi/neokapi/host/venue/transfer"

	"github.com/neokapi/neokapi/bowrain/plugin/commands"
	"github.com/neokapi/neokapi/bowrain/plugin/commands/output"
	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/plugin/proto/v1"
	coreproject "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host"
	cliconfig "github.com/neokapi/neokapi/host/config"
	"github.com/neokapi/neokapi/host/pluginhost"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/host/venue/schema"
	"github.com/neokapi/neokapi/host/venue/source"
	"github.com/spf13/cobra"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// daemonIdleTimeout is the wall-clock idle window before the daemon
// terminates itself. Mirrors what the kapi-side pool reads from the
// manifest's daemon.idle_timeout_seconds. Kept slightly higher than the
// pool's idle so the pool is the canonical lifecycle owner.
const daemonIdleTimeout = 10 * time.Minute

func buildDaemonCmd() *cobra.Command {
	return &cobra.Command{
		Use:           "daemon",
		Short:         "Run as a Mode-C daemon (long-lived, gRPC over local socket)",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          runDaemon,
	}
}

func runDaemon(cmd *cobra.Command, args []string) error {
	// Initialize the App exactly as the `command` subtree's PersistentPreRunE
	// does. The daemon hangs off rootCmd, not off that subtree, so it never ran
	// this, leaving commands.app nil for the whole daemon lifetime. Anything
	// reached over RPC that needs the host's resolution ladder (voice
	// profiles, starter packs) silently degraded to "nothing to resolve".
	app.Config = newBowrainAppConfig()
	app.RegistryResolver = func() []cliconfig.RegistryEntry { return nil }
	if err := app.Init(); err != nil {
		return fmt.Errorf("daemon: init app: %w", err)
	}
	cli.ApplyAppInitializers(app)
	defer app.Shutdown()

	socketPath := defaultSocketPath()
	// Best-effort cleanup of any stale socket file.
	_ = os.Remove(socketPath)

	var lc net.ListenConfig
	lis, err := lc.Listen(cmd.Context(), "unix", socketPath)
	if err != nil {
		return fmt.Errorf("daemon: bind %s: %w", socketPath, err)
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		// Non-fatal; the socket is already bound. Log via stderr.
		fmt.Fprintf(os.Stderr, "daemon: chmod %s: %v\n", socketPath, err)
	}

	server := grpc.NewServer(grpc.UnaryInterceptor(answerAlone))
	d := newDaemonService(server)
	pb.RegisterSourceConnectorServiceServer(server, d)
	pb.RegisterDaemonControlServiceServer(server, d)

	// Print handshake (FIRST stdout line). The kapi-side pool reads
	// exactly one line and parses it as JSON.
	hs := map[string]any{
		"socket":  socketPath,
		"version": pluginVersion,
		"pid":     os.Getpid(),
	}
	enc, _ := json.Marshal(hs)
	fmt.Println(string(enc))

	// Any later stdout line reaches the user's terminal: kapi forwards it to
	// stderr. The daemon's start and stop are routine, so it prints neither.

	// Shutdown coordination: SIGTERM/SIGINT, RPC, or idle timeout.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)

	serveDone := make(chan error, 1)
	go func() {
		serveDone <- server.Serve(lis)
	}()

	idleTicker := time.NewTicker(daemonIdleTimeout / 2)
	defer idleTicker.Stop()

	for {
		select {
		case <-sigCh:
			d.gracefulStop(server)
			_ = os.Remove(socketPath)
			return nil
		case err := <-serveDone:
			_ = os.Remove(socketPath)
			if err != nil && !errors.Is(err, grpc.ErrServerStopped) {
				return fmt.Errorf("daemon: serve: %w", err)
			}
			return nil
		case <-d.shutdownCh:
			d.gracefulStop(server)
			_ = os.Remove(socketPath)
			return nil
		case now := <-idleTicker.C:
			if d.idleSince(now) >= daemonIdleTimeout {
				d.gracefulStop(server)
				_ = os.Remove(socketPath)
				return nil
			}
		}
	}
}

// defaultSocketPath returns "$TMPDIR/kapi-bowrain-<pid>.sock".
func defaultSocketPath() string {
	dir := os.TempDir()
	return filepath.Join(dir, fmt.Sprintf("kapi-bowrain-%d.sock", os.Getpid()))
}

// daemonService implements SourceConnectorService and DaemonControlService.
//
// One process serves many projects; we cache *Project instances by their
// absolute root so push/pull on the same project re-uses the loaded
// recipe and sync cache.
type daemonService struct {
	pb.UnimplementedSourceConnectorServiceServer
	pb.UnimplementedDaemonControlServiceServer

	startedAt time.Time

	// shutdownCh is closed when a Shutdown RPC arrives.
	shutdownCh chan struct{}
	shutdownMu sync.Once

	pushMu sync.Mutex

	mu       sync.Mutex
	projects map[string]*projectEntry
	lastUsed time.Time
	// active counts the calls being answered.
	active    int
	formatReg *registry.FormatRegistry // shared across projects, lazily built
}

type projectEntry struct {
	project   *bproject.Project
	connector *source.Connector
	formatReg *registry.FormatRegistry
	// connErr is why the server connector could not be built: no server in
	// the recipe, no stream to take, auth for another server. connector is
	// then local-only, which serves ListFiles and Status; a route that needs
	// the server returns connErr (serverConnector) and Status lists it.
	connErr error

	// closed is set, under mu, when the entry is dropped for a reload
	// (adoptIdentity). A request that finds it set loads the project again.
	closed bool

	// mu gives the connector to one request at a time. Each request sets the
	// stream it acts on before it reads or writes anything kept per stream.
	mu sync.Mutex
}

// projectRequest is one request's hold on a project: the entry, with its
// connector on the stream this request resolved, or the reason no stream
// resolved.
type projectRequest struct {
	*projectEntry
	streamErr error
}

func newDaemonService(_ *grpc.Server) *daemonService {
	return &daemonService{
		startedAt:  time.Now(),
		shutdownCh: make(chan struct{}),
		projects:   map[string]*projectEntry{},
		lastUsed:   time.Now(),
		// The process App's registry. runDaemon has already run Init, so this
		// is the set of readers and writers the host kapi process sees. Taking
		// it from the App keeps one object answering "what can this daemon
		// read", as the App answers "which store is this project's".
		formatReg: app.FormatReg,
	}
}

// idleSince is how long the daemon has answered no call. A push can wait for
// the server longer than daemonIdleTimeout, and the daemon is not idle then.
func (d *daemonService) idleSince(now time.Time) time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.active > 0 {
		return 0
	}
	return now.Sub(d.lastUsed)
}

// begin marks the start of a call and returns the function that marks its end.
func (d *daemonService) begin() (end func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.active++
	d.lastUsed = time.Now()
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.active--
		d.lastUsed = time.Now()
	}
}

func (d *daemonService) gracefulStop(server *grpc.Server) {
	// Close all loaded projects (saves sync caches).
	d.mu.Lock()
	for _, p := range d.projects {
		if p.connector != nil {
			_ = p.connector.Close()
		}
	}
	d.projects = nil
	d.mu.Unlock()

	// GracefulStop waits for in-flight RPCs.
	done := make(chan struct{})
	go func() {
		server.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		server.Stop()
	}
}

// projectFor loads the project at root, the directory holding kapi.yaml or a
// recipe under another name, exactly as kapi resolved it (it never walks up),
// caching the result.
// Returns the cached entry on subsequent calls. The entry holds a live
// SourceConnector with sync-cache state.
func (d *daemonService) projectFor(ctx context.Context, root string) (*projectEntry, error) {
	if root == "" {
		return nil, errors.New("project root is empty")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("absolute path: %w", err)
	}

	d.mu.Lock()
	if entry, ok := d.projects[abs]; ok {
		d.lastUsed = time.Now()
		d.mu.Unlock()
		return entry, nil
	}
	d.mu.Unlock()

	// Load outside the mutex.
	proj, err := bproject.Load(abs)
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}

	// The connector is built on the default stream. acquire sets each
	// request's own stream before the request uses it.
	formatReg := d.formatReg
	conn, connErr := source.NewSourceConnectorOnStream(ctx, app, proj, formatReg, schema.StreamMain)
	if connErr != nil {
		// ListFiles and Status don't need the server, so they read through
		// a local-only connector. The reason is kept for the routes that do.
		if conn, err = source.NewLocalConnector(ctx, app, proj, formatReg); err != nil {
			return nil, err
		}
	}

	entry := &projectEntry{
		project:   proj,
		connector: conn,
		formatReg: formatReg,
		connErr:   connErr,
	}

	d.mu.Lock()
	if existing, ok := d.projects[abs]; ok {
		// Race: another caller loaded the same project. Drop ours.
		d.lastUsed = time.Now()
		d.mu.Unlock()
		_ = conn.Close()
		return existing, nil
	}
	d.projects[abs] = entry
	d.lastUsed = time.Now()
	d.mu.Unlock()
	return entry, nil
}

// acquire loads the project at root and holds its connector for one request,
// on the stream that request acts on: the one it names (--stream), or else the
// one the project's checkout resolves to now. The daemon outlives a branch
// switch in the checkout, so the stream is resolved on every request rather
// than once when the project loads. release returns the connector.
func (d *daemonService) acquire(ctx context.Context, root, stream string) (req *projectRequest, release func(), err error) {
	var entry *projectEntry
	for {
		if entry, err = d.projectFor(ctx, root); err != nil {
			return nil, nil, err
		}
		entry.mu.Lock()
		if !entry.closed {
			break
		}
		entry.mu.Unlock()
	}
	req = &projectRequest{projectEntry: entry}
	resolved, err := source.ResolveStream(entry.project.Root, stream, source.StreamOf(entry.project.Recipe))
	if err != nil {
		req.streamErr = err
	} else {
		entry.connector.SetStream(resolved)
	}
	return req, entry.mu.Unlock, nil
}

// adoptIdentity gives a recipe with no id: the identity of the server project
// it names (commands.AdoptServerIdentity), for a push or pull that exchanges
// context with the server, and returns what it reported. The checkout is bound
// to its key when it opens, so a project loaded before the recipe took the id
// is dropped and loads again on its next request. Routes that only read
// (Status, ListFiles, a pull from a bundle, a dry run) never call it.
func (d *daemonService) adoptIdentity(ctx context.Context, root string) (string, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("absolute path: %w", err)
	}
	var out bytes.Buffer
	wrote, err := commands.AdoptServerIdentity(ctx, &out, abs)
	if err != nil || !wrote {
		return out.String(), err
	}
	d.mu.Lock()
	entry, ok := d.projects[abs]
	delete(d.projects, abs)
	d.mu.Unlock()
	if ok {
		entry.mu.Lock()
		entry.closed = true
		if entry.connector != nil {
			_ = entry.connector.Close()
		}
		entry.mu.Unlock()
		if err := app.CloseProjectDB(abs); err != nil {
			return out.String(), err
		}
	}
	return out.String(), nil
}

// serverConnector is the request's connector for a route that needs the
// server, or why it has none: no connection, or no stream to act on.
func (r *projectRequest) serverConnector() (*source.Connector, error) {
	conn, err := r.projectEntry.serverConnector()
	if err != nil {
		return nil, err
	}
	if r.streamErr != nil {
		return nil, r.streamErr
	}
	return conn, nil
}

// serverConnector is the entry's connector for a route that needs the server:
// the reason it could not be built, rather than a local-only connector that
// fails later with a message about a connection the recipe does name.
func (e *projectEntry) serverConnector() (*source.Connector, error) {
	if e.connErr != nil {
		return nil, fmt.Errorf("connect to the server: %w", e.connErr)
	}
	return e.connector, nil
}

// ─────────────────────────────────────────────────────────────────────
// SourceConnectorService implementation
// ─────────────────────────────────────────────────────────────────────

// answerAlone gives an error that is an instruction to the person the status
// FailedPrecondition and its own words, without the steps that led to it. kapi
// prints the message of that status alone.
func answerAlone(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	resp, err := handler(ctx, req)
	if moved, ok := errors.AsType[*apiclient.WorkspaceMovedError](err); ok {
		return nil, status.Error(codes.FailedPrecondition, moved.Error())
	}
	if readOnly, ok := errors.AsType[*apiclient.WorkspaceReadOnlyError](err); ok {
		return nil, status.Error(codes.FailedPrecondition, readOnly.Error())
	}
	if _, ok := errors.AsType[*host.GovernanceConflictError](err); ok {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	if refused, ok := errors.AsType[*coreproject.RedactedPushError](err); ok {
		return nil, status.Error(codes.FailedPrecondition, refused.Error())
	}
	return resp, err
}

// refusedPush is the answer to a push the server took and did not apply: err
// alone, with its report as a detail for `kapi push --json`.
func refusedPush(err error, rep *commands.PushReport) error {
	st := status.New(codes.FailedPrecondition, err.Error())
	report, jsonErr := json.Marshal(rep.PushOutput)
	if jsonErr != nil {
		return st.Err()
	}
	detailed, detailErr := st.WithDetails(&pb.PushResponse{
		ReportJson: string(report), PushId: rep.PushID, Ingest: rep.Ingest, Stream: rep.Stream,
	})
	if detailErr != nil {
		return st.Err()
	}
	return detailed.Err()
}

func (d *daemonService) Status(ctx context.Context, req *pb.StatusRequest) (*pb.StatusResponse, error) {
	defer d.begin()()
	if req.GetProject() == nil {
		return nil, errors.New("project ref required")
	}
	entry, release, err := d.acquire(ctx, req.GetProject().GetRoot(), "")
	if err != nil {
		return nil, err
	}
	defer release()
	st, err := entry.connector.Status(ctx)
	if err != nil {
		return nil, err
	}
	resp := &pb.StatusResponse{
		ConnectorId: st.ConnectorID,
		ItemCount:   int32(st.ItemCount),
		FileCount:   int32(st.FileCount),
		WordCount:   int32(st.WordCount),
		PendingPull: int32(st.PendingPull),
		PendingPush: int32(st.PendingPush),
		Errors:      st.Errors,
	}
	if entry.connErr != nil {
		resp.Errors = append(resp.Errors, "not connected to the server: "+entry.connErr.Error())
	}
	if entry.streamErr != nil {
		resp.Errors = append(resp.Errors, entry.streamErr.Error())
	}
	if !st.LastSync.IsZero() {
		resp.LastSync = st.LastSync.Format(time.RFC3339)
	}
	return resp, nil
}

func (d *daemonService) ListFiles(ctx context.Context, req *pb.ListFilesRequest) (*pb.ListFilesResponse, error) {
	defer d.begin()()
	if req.GetProject() == nil {
		return nil, errors.New("project ref required")
	}
	entry, release, err := d.acquire(ctx, req.GetProject().GetRoot(), "")
	if err != nil {
		return nil, err
	}
	defer release()
	files, err := entry.connector.ListFiles(ctx, req.GetPaths())
	if err != nil {
		return nil, err
	}
	out := make([]*pb.FileEntry, 0, len(files))
	for _, f := range files {
		out = append(out, &pb.FileEntry{
			Path:       f.Path,
			Format:     f.Format,
			BlockCount: int32(f.BlockCount),
			WordCount:  int32(f.WordCount),
			DirtyCount: int32(f.DirtyCount),
		})
	}
	return &pb.ListFilesResponse{Files: out}, nil
}

func (d *daemonService) Push(ctx context.Context, req *pb.PushRequest) (*pb.PushResponse, error) {
	defer d.begin()()
	if req.GetProject() == nil {
		return nil, errors.New("project ref required")
	}
	if err := commands.RefuseRedactedPush(req.GetProject().GetRoot()); err != nil {
		return nil, err
	}
	ctx = commands.RepeatRequests(ctx, os.Stderr)
	var adopted string
	if !req.GetDryRun() && !req.GetPreview() {
		var err error
		if adopted, err = d.adoptIdentity(ctx, req.GetProject().GetRoot()); err != nil {
			return nil, err
		}
	}
	entry, release, err := d.acquire(ctx, req.GetProject().GetRoot(), req.GetStream())
	if err != nil {
		return nil, err
	}
	defer release()
	conn, err := entry.serverConnector()
	if err != nil {
		return nil, err
	}

	// One push at a time: a push runs the recipe's automations, which set the
	// shared App's language and format fields for the flows they run, and
	// writes the connector's sync cache.
	d.pushMu.Lock()
	defer d.pushMu.Unlock()

	// The push is `kapi-bowrain push`'s own (commands.PushProject). The daemon
	// has no terminal, so what it prints, the automations and the flows they
	// run included, travels back as the report for `kapi push` to print.
	var printed bytes.Buffer
	printed.WriteString(adopted)
	cmd := &cobra.Command{Use: "push"}
	cmd.SetContext(ctx)
	cmd.SetOut(&printed)
	cmd.SetErr(&printed)
	opts := transfer.PushOptions{
		Paths:   req.GetPaths(),
		Force:   req.GetForce(),
		DryRun:  req.GetDryRun(),
		Preview: req.GetPreview(),

		ReplaceSettings: req.GetReplaceSettings(),
		// The report below reaches the terminal when the call returns. That a
		// push waits is said while it waits, on the stderr kapi shares.
		Waiting: func(pushID string) { fmt.Fprintln(os.Stderr, output.WaitingLine(pushID)) },
	}
	if opts.Preview {
		// A preview writes the overlay the request names, with its origin. A
		// kapi that sends no origin predates origins, and transfer refuses
		// its preview rather than read it as a named one.
		opts.Stream = req.GetStream()
		opts.Origin = venue.OverlayOrigin{Kind: req.GetOverlayOriginKind(), Ref: req.GetOverlayOriginRef()}
		opts.Head = req.GetOverlayHead()
	}
	rep, err := commands.PushProject(cmd, entry.project, conn, opts)

	// A failure after content landed rides on the response, so the content
	// result is not lost to an RPC error. Terminology travels in the push's
	// transaction, so it fails with the content or not at all.
	resp := &pb.PushResponse{Report: printed.String(), Stream: conn.Stream()}
	var autoErr *commands.PushAutomationError
	var both *venueconn.BothChangedError
	switch {
	case errors.As(err, &both):
		return nil, pluginhost.RefusedPush(both)
	case errors.As(err, &autoErr):
		resp.AutomationError = autoErr.Error()
	case err != nil && rep != nil:
		return nil, refusedPush(err, rep)
	case err != nil:
		return nil, err
	}
	if rep != nil {
		report, err := json.Marshal(rep.PushOutput)
		if err != nil {
			return nil, fmt.Errorf("render the push report: %w", err)
		}
		resp.ReportJson = string(report)
		resp.BlocksPushed = int32(rep.BlocksPushed)
		resp.BlocksUploaded = int32(rep.BlocksUploaded)
		resp.AssetsPushed = int32(rep.AssetsPushed)
		resp.AssetsFailed = int32(rep.AssetsFailed)
		resp.AssetErrors = rep.AssetErrors
		resp.FilesScanned = int32(rep.FilesScanned)
		resp.ChunkCount = int32(rep.ChunkCount)
		resp.WordCount = int32(rep.WordCount)
		resp.PushId = rep.PushID
		resp.Ingest = rep.Ingest
		resp.ConceptsApplied = int32(rep.ConceptsApplied)
		resp.ConceptRelationsApplied = int32(rep.RelationsApplied)
		resp.ConceptsProposed = int32(rep.ConceptsProposed)
		resp.ChangesetId = rep.ChangesetID
		resp.ChangesetUrl = rep.ChangesetURL
	}
	return resp, nil
}

func (d *daemonService) Pull(ctx context.Context, req *pb.PullRequest) (*pb.PullResponse, error) {
	defer d.begin()()
	if req.GetProject() == nil {
		return nil, errors.New("project ref required")
	}
	ctx = commands.RepeatRequests(ctx, os.Stderr)
	if req.GetBundle() == "" && !req.GetDryRun() {
		if _, err := d.adoptIdentity(ctx, req.GetProject().GetRoot()); err != nil {
			return nil, err
		}
	}
	entry, release, err := d.acquire(ctx, req.GetProject().GetRoot(), req.GetStream())
	if err != nil {
		return nil, err
	}
	defer release()
	conn, err := entry.serverConnector()
	if err != nil && req.GetBundle() != "" && entry.streamErr == nil {
		// A pull from a published bundle reads nothing from the server, so
		// it needs no credentials: a build of a public project has none.
		conn, err = source.NewBundleConnectorOnStream(ctx, app, entry.project, entry.formatReg, entry.connector.Stream())
		if err == nil {
			defer conn.Close()
		}
	}
	if err != nil {
		return nil, err
	}
	locales := make([]model.LocaleID, 0, len(req.GetLocales()))
	for _, l := range req.GetLocales() {
		locales = append(locales, model.LocaleID(l))
	}
	res, err := commands.PullProject(ctx, entry.project, conn, venueconn.PullOptions{
		Locales:     locales,
		Force:       req.GetForce(),
		DryRun:      req.GetDryRun(),
		LastKnown:   req.GetLastKnown(),
		At:          req.GetAt(),
		Bundle:      req.GetBundle(),
		Collections: req.GetCollections(),
	})
	if err != nil {
		return nil, err
	}
	resp := &pb.PullResponse{
		BlocksPulled:        int32(res.BlocksPulled),
		FilesWritten:        int32(res.FilesWritten),
		LocalesCount:        int32(res.LocalesCount),
		DecisionsStaged:     int32(res.DecisionsStaged),
		DecisionsSkipped:    int32(res.DecisionsSkipped),
		CollectionsObserved: int32(res.CollectionsObserved),
		GovernanceDiverged:  res.GovernanceDiverged,
		Stream:              conn.Stream(),
		Level:               res.Level,
		LevelReason:         res.LevelReason,
		Context:             contextMessage(res.Context),
	}
	for _, u := range res.Unwritten {
		resp.Unwritten = append(resp.Unwritten, &pb.UnwrittenEdition{File: u.File, Block: u.Block, Language: u.Language, Reason: u.Reason})
	}
	for _, u := range res.Held {
		resp.Held = append(resp.Held, &pb.UnwrittenEdition{File: u.File, Block: u.Block, Language: u.Language, Reason: u.Reason, Rule: u.Rule})
	}
	for _, f := range res.Filled {
		resp.Filled = append(resp.Filled, &pb.FilledEdition{File: f.File, Block: f.Block, Language: f.Language})
	}
	for _, s := range res.Skipped {
		resp.Skipped = append(resp.Skipped, &pb.SkippedItem{Item: s.Item, Language: s.Language, Collection: s.Collection, Reason: s.Reason})
	}
	if !req.GetListsUnwritten() {
		// A kapi older than the field prints nothing of it, so the list goes
		// to the daemon's standard error, which kapi shows.
		venueconn.WriteUnwritten(os.Stderr, res.Unwritten)
		venueconn.WriteHeld(os.Stderr, res.Held, true)
		venueconn.WriteLevel(os.Stderr, res.Level, res.LevelReason)
	}
	if !req.GetListsContext() {
		venueconn.WriteContext(os.Stderr, res.Context)
	}

	// Terminology travels with the pull, as the push folds it. The content has
	// landed, so a terminology that could not be read rides on the response.
	if res.ConceptsError != nil {
		resp.TerminologyError = res.ConceptsError.Error()
		return resp, nil
	}
	if res.Concepts != nil {
		resp.ConceptsPulled = int32(res.Concepts.Concepts)
		resp.ConceptRelationsPulled = int32(res.Concepts.Relations)
	}
	return resp, nil
}

// contextMessage is a pull's context report as the response carries it.
func contextMessage(c *venueconn.ContextExchange) *pb.ContextExchange {
	if c == nil {
		return nil
	}
	out := &pb.ContextExchange{
		Read: int32(c.Read), Sent: int32(c.Sent), Skipped: c.Skipped, NotRead: c.NotRead,
		SendError: c.SendError, RulesFilesError: c.RulesFilesError, LeftToReview: c.LeftToReview,
		OutsideRegion: c.OutsideRegion, InEffect: c.InEffect, Conflicts: pluginhost.ConflictMessages(c.Conflicts),
	}
	for _, w := range c.Waiting {
		out.Waiting = append(out.Waiting, &pb.WaitingChange{Kind: w.Kind, Name: w.Name, Change: w.Change})
	}
	for _, f := range c.RulesFiles {
		out.RulesFiles = append(out.RulesFiles, &pb.RulesFileChange{Path: f.Path, Action: f.Action})
	}
	return out
}

// ─────────────────────────────────────────────────────────────────────
// DaemonControlService implementation
// ─────────────────────────────────────────────────────────────────────

func (d *daemonService) Health(ctx context.Context, req *pb.HealthRequest) (*pb.HealthResponse, error) {
	return &pb.HealthResponse{
		Version:       pluginVersion,
		UptimeSeconds: int64(time.Since(d.startedAt).Seconds()),
		// This daemon acts on PushRequest.preview and its overlay origin
		// (host/pluginhost.FeaturePushPreview), on PushRequest.replace_settings
		// (FeaturePushReplaceSettings) and on PullRequest.collections
		// (FeaturePullCollections). "push.preview" stays for a kapi that
		// predates origins. The daemon then refuses its preview for naming no
		// origin, and kapi does not say that the plugin lacks the feature.
		Features: []string{"push.preview", "push.preview.origin", "push.replace_settings", "pull.collections"},
	}, nil
}

func (d *daemonService) Shutdown(ctx context.Context, req *pb.ShutdownRequest) (*pb.ShutdownResponse, error) {
	d.shutdownMu.Do(func() {
		close(d.shutdownCh)
	})
	return &pb.ShutdownResponse{}, nil
}

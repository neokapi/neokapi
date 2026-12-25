// Command fakedaemon is a minimal Mode-C plugin used by daemon_test.go
// and format_factory_test.go.
//
// It binds a Unix socket, prints a JSON handshake on stdout, and serves
// a gRPC server. By default no service methods are registered (the pool
// only needs a successful TCP-level dial + RPC connection to consider it
// ready). When FAKE_DAEMON_BRIDGE=1, the daemon registers a minimal
// BridgeService implementation that handles the Process RPC, used by
// format-factory tests to drive a Mode-C reader/writer end to end
// without a real Java daemon.
//
// Behavior is controlled via env vars:
//
//	FAKE_DAEMON_NAME       Plugin name embedded in handshake (default "fake")
//	FAKE_DAEMON_VERSION    Version embedded in handshake (default "0.0.1")
//	FAKE_DAEMON_NO_HANDSHAKE  If "1", do not print the handshake (forces a
//	                           startup-timeout error in the pool)
//	FAKE_DAEMON_CRASH_AFTER  Duration string (e.g. "200ms"); the daemon
//	                           exits with status 1 after this delay.
//	                           Mimics a crashed plugin.
//	FAKE_DAEMON_BRIDGE     If "1", register the BridgeService stub. The
//	                       stub emits one BlockMessage per Process call
//	                       and echoes back any client-sent parts.
//	FAKE_DAEMON_SPAWN_LOG  Path to a file. On startup the daemon appends
//	                       its PID + newline (O_APPEND, locked-by-OS).
//	                       Tests count spawns by line-counting the file.
//	FAKE_DAEMON_STARTUP_DELAY  Duration string (e.g. "200ms"); sleep
//	                       before printing the handshake. Used to widen
//	                       the race window for concurrent-spawn tests.
//	FAKE_DAEMON_CONNECTOR_LOG  Path to a file. The daemon registers a
//	                       SourceConnectorService that appends one JSON
//	                       line per call (the RPC, the project root and
//	                       the arguments) and answers with an empty
//	                       response, save the stream push and pull acted
//	                       on: the request's, or "main" when it names none.
//	FAKE_DAEMON_OLD_CONNECTOR  If "1", push and pull answer with no stream,
//	                       as a plugin older than the stream field does.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	connectorpb "github.com/neokapi/neokapi/core/plugin/proto/v1"
	pb "github.com/neokapi/neokapi/core/plugin/proto/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func main() {
	name := envOr("FAKE_DAEMON_NAME", "fake")
	version := envOr("FAKE_DAEMON_VERSION", "0.0.1")

	// Record this spawn so tests can count actual JVM-equivalent starts
	// (independent of how many clients the pool returns to callers).
	if path := os.Getenv("FAKE_DAEMON_SPAWN_LOG"); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			fmt.Fprintf(f, "%d\n", os.Getpid())
			_ = f.Close()
		}
	}
	// FAKE_DAEMON_ROOTS_LOG: append the roots the host declared, one line per
	// start, so a test reads what the spawned process received.
	if path := os.Getenv("FAKE_DAEMON_ROOTS_LOG"); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			fmt.Fprintf(f, "%s\n", os.Getenv("KAPI_PLUGIN_ROOTS"))
			_ = f.Close()
		}
	}

	// Optional startup delay: widens the race window for tests that
	// validate concurrent-spawn coordination.
	if d := os.Getenv("FAKE_DAEMON_STARTUP_DELAY"); d != "" {
		if dur, err := time.ParseDuration(d); err == nil {
			time.Sleep(dur)
		}
	}

	// Pick a unique socket path under TMPDIR.
	socket := filepath.Join(os.TempDir(), fmt.Sprintf("kapi-%s-%d.sock", name, os.Getpid()))
	_ = os.Remove(socket)

	lis, err := net.Listen("unix", socket)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fakedaemon: listen %s: %v\n", socket, err)
		os.Exit(1)
	}
	if err := os.Chmod(socket, 0600); err != nil {
		fmt.Fprintf(os.Stderr, "fakedaemon: chmod %s: %v\n", socket, err)
	}

	server := grpc.NewServer()
	if os.Getenv("FAKE_DAEMON_BRIDGE") == "1" {
		pb.RegisterBridgeServiceServer(server, &fakeBridge{})
	}
	if path := os.Getenv("FAKE_DAEMON_CONNECTOR_LOG"); path != "" {
		connectorpb.RegisterSourceConnectorServiceServer(server, &fakeConnector{log: path})
		connectorpb.RegisterDaemonControlServiceServer(server, fakeControl{})
	}
	go func() {
		if err := server.Serve(lis); err != nil {
			fmt.Fprintf(os.Stderr, "fakedaemon: serve: %v\n", err)
		}
	}()

	// Settle the signal disposition before the handshake: a test may send
	// SIGTERM as soon as it reads the line, and a signal that arrives before
	// Notify kills the process before it can remove its socket.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)

	// Print handshake unless explicitly suppressed. When suppressed, we
	// also do NOT emit any subsequent stdout lines: the daemon just
	// hangs, which is what the pool's startup-timeout test expects.
	if os.Getenv("FAKE_DAEMON_NO_HANDSHAKE") == "1" {
		// Block forever (until SIGTERM).
		<-sigCh
		_ = lis.Close()
		_ = os.Remove(socket)
		return
	}
	hs := map[string]any{
		"socket":  socket,
		"version": version,
		"pid":     os.Getpid(),
	}
	enc, _ := json.Marshal(hs)
	fmt.Println(string(enc))
	// Subsequent log lines on stdout are forwarded by the pool.
	fmt.Println("fakedaemon ready")

	// Crash after delay, if requested.
	if d := os.Getenv("FAKE_DAEMON_CRASH_AFTER"); d != "" {
		if dur, err := time.ParseDuration(d); err == nil {
			go func() {
				time.Sleep(dur)
				server.Stop()
				_ = lis.Close()
				_ = os.Remove(socket)
				os.Exit(1)
			}()
		}
	}

	<-sigCh

	server.GracefulStop()
	_ = lis.Close()
	_ = os.Remove(socket)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// fakeConnector is a SourceConnectorService that records each call it
// receives as one JSON line in log and answers with an empty response.
// Dispatch tests read the log to see whether a route reached the daemon, and
// with which project and arguments.
type fakeConnector struct {
	connectorpb.UnimplementedSourceConnectorServiceServer
	log string
	mu  sync.Mutex
}

// connectorCall is one line of the fake connector's log.
type connectorCall struct {
	RPC     string   `json:"rpc"`
	Root    string   `json:"root"`
	Paths   []string `json:"paths,omitempty"`
	Force   bool     `json:"force,omitempty"`
	DryRun  bool     `json:"dry_run,omitempty"`
	Locales []string `json:"locales,omitempty"`
	// ListsUnwritten is what a pull's caller said about printing the
	// translations the pull could not write.
	ListsUnwritten bool `json:"lists_unwritten,omitempty"`
	// Stream is the stream push or pull was asked to act on.
	Stream string `json:"stream,omitempty"`
	// Collections are the collections a pull was limited to.
	Collections []string `json:"collections,omitempty"`
	// ReplaceSettings is whether a push writes its settings over the
	// server's.
	ReplaceSettings bool `json:"replace_settings,omitempty"`
}

// fakeControl answers Health with the features FAKE_DAEMON_FEATURES lists,
// comma-separated, and with "pull.collections" and "push.replace_settings" when
// it is not set.
type fakeControl struct {
	connectorpb.UnimplementedDaemonControlServiceServer
}

func (fakeControl) Health(context.Context, *connectorpb.HealthRequest) (*connectorpb.HealthResponse, error) {
	features, set := os.LookupEnv("FAKE_DAEMON_FEATURES")
	if !set {
		features = "pull.collections,push.replace_settings"
	}
	var list []string
	for _, f := range strings.Split(features, ",") {
		if f != "" {
			list = append(list, f)
		}
	}
	return &connectorpb.HealthResponse{Features: list}, nil
}

// actedOn is the stream a push or pull answers that it acted on.
func actedOn(asked string) string {
	switch {
	case os.Getenv("FAKE_DAEMON_OLD_CONNECTOR") == "1":
		return ""
	case asked == "":
		return "main"
	default:
		return asked
	}
}

func (f *fakeConnector) record(c connectorCall) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	line, err := json.Marshal(c)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(f.log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = file.Write(append(line, '\n'))
	return err
}

func (f *fakeConnector) Status(_ context.Context, req *connectorpb.StatusRequest) (*connectorpb.StatusResponse, error) {
	return &connectorpb.StatusResponse{}, f.record(connectorCall{RPC: "Status", Root: req.GetProject().GetRoot()})
}

func (f *fakeConnector) ListFiles(_ context.Context, req *connectorpb.ListFilesRequest) (*connectorpb.ListFilesResponse, error) {
	return &connectorpb.ListFilesResponse{}, f.record(connectorCall{RPC: "ListFiles", Root: req.GetProject().GetRoot(), Paths: req.GetPaths()})
}

func (f *fakeConnector) Push(_ context.Context, req *connectorpb.PushRequest) (*connectorpb.PushResponse, error) {
	// FAKE_DAEMON_PUSH_JSON is the JSON report the push answers with. Set empty,
	// it stands for a daemon older than that report.
	report, set := os.LookupEnv("FAKE_DAEMON_PUSH_JSON")
	if !set {
		report = "{}"
	}
	// FAKE_DAEMON_PUSH_REFUSED is why the server did not apply the push. The
	// call fails with it, and carries the report.
	if why := os.Getenv("FAKE_DAEMON_PUSH_REFUSED"); why != "" {
		st, err := status.New(codes.FailedPrecondition, why).WithDetails(&connectorpb.PushResponse{ReportJson: report})
		if err != nil {
			return nil, err
		}
		return nil, st.Err()
	}
	return &connectorpb.PushResponse{
		Stream: actedOn(req.GetStream()), Report: "Pushed 1 blocks\n", ReportJson: report,
	}, f.record(connectorCall{
		RPC: "Push", Root: req.GetProject().GetRoot(), Paths: req.GetPaths(), Force: req.GetForce(), DryRun: req.GetDryRun(),
		Stream: req.GetStream(), ReplaceSettings: req.GetReplaceSettings(),
	})
}

// Pull answers with the unwritten translations FAKE_DAEMON_UNWRITTEN holds
// and the held ones FAKE_DAEMON_HELD holds, each as a JSON list, and with none
// when it is not set. FAKE_DAEMON_LEVEL sets the level it reports.
func (f *fakeConnector) Pull(_ context.Context, req *connectorpb.PullRequest) (*connectorpb.PullResponse, error) {
	resp := &connectorpb.PullResponse{Stream: actedOn(req.GetStream())}
	if raw := os.Getenv("FAKE_DAEMON_UNWRITTEN"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &resp.Unwritten); err != nil {
			return nil, err
		}
	}
	if raw := os.Getenv("FAKE_DAEMON_HELD"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &resp.Held); err != nil {
			return nil, err
		}
	}
	// FAKE_DAEMON_FILLED is the list of translations the pull filled in, as
	// JSON.
	if raw := os.Getenv("FAKE_DAEMON_FILLED"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &resp.Filled); err != nil {
			return nil, err
		}
	}
	// FAKE_DAEMON_SKIPPED is the list of skipped items the pull reports, as
	// JSON.
	if raw := os.Getenv("FAKE_DAEMON_SKIPPED"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &resp.Skipped); err != nil {
			return nil, err
		}
	}
	// FAKE_DAEMON_CONTEXT is the context report the pull carries, as JSON.
	if raw := os.Getenv("FAKE_DAEMON_CONTEXT"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &resp.Context); err != nil {
			return nil, err
		}
	}
	// FAKE_DAEMON_LEVEL is the level the pull reports, with a reason that
	// names the --last-known file it was asked for.
	if lvl := os.Getenv("FAKE_DAEMON_LEVEL"); lvl != "" {
		resp.Level = lvl
		resp.LevelReason = "the server could not be reached; last known at " + req.GetLastKnown()
	}
	// A pull at a release tag reports the pinned level, unless
	// FAKE_DAEMON_IGNORES_AT makes the daemon one older than the field, which
	// pulls the live translations.
	if at := req.GetAt(); at != "" && resp.Level == "" {
		resp.Level, resp.LevelReason = "pinned", "the translations release tag "+at+" holds"
		if os.Getenv("FAKE_DAEMON_IGNORES_AT") != "" {
			resp.Level, resp.LevelReason = "live", ""
		}
	}
	return resp, f.record(connectorCall{
		RPC: "Pull", Root: req.GetProject().GetRoot(), Locales: req.GetLocales(), Force: req.GetForce(), DryRun: req.GetDryRun(),
		ListsUnwritten: req.GetListsUnwritten(), Stream: req.GetStream(), Collections: req.GetCollections(),
	})
}

// fakeBridge is a minimal BridgeService implementation used by the
// format-factory tests. The Process RPC accepts a header, emits one
// BlockMessage with the filter_class as its source text, then signals
// ReadDone. If the header sets an OutputRef, fakeBridge waits for the
// client to stream parts back and replies with ProcessComplete carrying
// any inline output bytes set via FAKE_DAEMON_OUTPUT.
type fakeBridge struct {
	pb.UnimplementedBridgeServiceServer
}

func (f *fakeBridge) Process(stream pb.BridgeService_ProcessServer) error {
	first, err := stream.Recv()
	if err != nil {
		return fmt.Errorf("recv header: %w", err)
	}
	header, ok := first.Request.(*pb.ProcessRequest_Header)
	if !ok {
		return errors.New("expected header as first request")
	}

	// Emit a single BlockMessage so the Reader observes a non-empty
	// stream. The content carries the filter_class so tests can assert
	// on it.
	block := &pb.BlockMessage{
		Id:           "block-1",
		Type:         "p",
		MimeType:     "text/plain",
		Translatable: true,
		Source: []*pb.SegmentMessage{{
			Id: "s1",
			Runs: []*pb.RunMessage{{
				Kind: &pb.RunMessage_Text{Text: &pb.TextRunMessage{Text: header.Header.GetFilterClass()}},
			}},
		}},
	}
	if err := stream.Send(&pb.ProcessResponse{
		Response: &pb.ProcessResponse_Part{Part: &pb.PartMessage{
			PartType: 5, // PartBlock
			Block:    block,
		}},
	}); err != nil {
		return fmt.Errorf("send part: %w", err)
	}

	if err := stream.Send(&pb.ProcessResponse{
		Response: &pb.ProcessResponse_ReadDone{ReadDone: &pb.ProcessReadDone{}},
	}); err != nil {
		return fmt.Errorf("send read done: %w", err)
	}

	// Read-only mode: complete immediately when the client closes its
	// send side. Read-write mode: drain client parts first so we exercise
	// the bidirectional path.
	//
	// Mirror the Java BridgeServiceImpl write-enabled check:
	//   writeEnabled = header.hasOutput() || !header.getOutputLocale().isEmpty()
	// OutputRef presence alone is not enough: the Go client omits OutputRef in
	// inline-write mode (issue #636: sending OutputRef{path:""} caused
	// FileNotFoundException on the real Java daemon), so output_locale also
	// enables write mode.
	hasOutput := header.Header.Output != nil || header.Header.OutputLocale != ""
	for {
		req, err := stream.Recv()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return fmt.Errorf("recv part: %w", err)
		}
		_ = req // discarded; we only need to drain
	}

	output := []byte(os.Getenv("FAKE_DAEMON_OUTPUT"))
	complete := &pb.ProcessComplete{}
	if hasOutput {
		complete.Output = output
		// If the OutputRef pointed at a path, leave OutputPath empty so
		// the client treats it as inline output. Production daemons
		// would write the file; the fake doesn't, because tests don't
		// assert on file contents.
	}
	return stream.Send(&pb.ProcessResponse{
		Response: &pb.ProcessResponse_Complete{Complete: complete},
	})
}

// Segment is a deterministic test segmenter: it returns an interior boundary
// (rune offset) just after each '.' in the text, so the host's daemonSegmenter
// projection can be asserted. When params carry "fail"="1" it returns an
// in-band error, exercising the error path.
func (f *fakeBridge) Segment(_ context.Context, req *pb.SegmentRequest) (*pb.SegmentResponse, error) {
	if req.GetParams()["fail"] == "1" {
		return &pb.SegmentResponse{Error: "forced failure for engine " + req.GetEngine()}, nil
	}
	var bounds []int32
	for i, r := range []rune(req.GetText()) {
		if r == '.' {
			if next := i + 1; next > 0 {
				bounds = append(bounds, int32(next))
			}
		}
	}
	return &pb.SegmentResponse{Boundaries: bounds}, nil
}

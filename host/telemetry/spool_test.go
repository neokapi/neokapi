//go:build !notelemetry

package telemetry

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// batchServer records the events of every batch it accepts and answers with
// the status status() returns.
type batchServer struct {
	*httptest.Server
	mu     sync.Mutex
	events []spooledEvent
	keys   []string
	calls  atomic.Int64
	status atomic.Int64
}

func newBatchServer(t *testing.T) *batchServer {
	t.Helper()
	s := &batchServer{}
	s.status.Store(http.StatusOK)
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		code := int(s.status.Load())
		if code == http.StatusOK {
			var payload struct {
				APIKey string         `json:"api_key"`
				Batch  []spooledEvent `json:"batch"`
			}
			if json.Unmarshal(body, &payload) == nil {
				s.mu.Lock()
				s.events = append(s.events, payload.Batch...)
				s.keys = append(s.keys, payload.APIKey)
				s.mu.Unlock()
			}
		}
		w.WriteHeader(code)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *batchServer) received() []spooledEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]spooledEvent(nil), s.events...)
}

// spooledIn lists the events directly in the spool at dir.
func spooledIn(t *testing.T, dir string) []string {
	t.Helper()
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer r.Close()
	return spooledEvents(r)
}

// readIn reads the event file name in the spool at dir.
func readIn(t *testing.T, dir, name string, now time.Time) (spooledEvent, bool) {
	t.Helper()
	r, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer r.Close()
	return readSpooled(r, name, now)
}

func spooledCount(t *testing.T) int {
	t.Helper()
	return len(spooledIn(t, SpoolDir()))
}

func TestCaptureSpoolsAndAFlushSendsIt(t *testing.T) {
	cfg := clearLatticeEnv(t)
	srv := newBatchServer(t)
	setBuildInfo(t, "phc_test", srv.URL)

	c := New(cfg, Options{Surface: "cli", Version: "1.2.0-test"})
	require.NotNil(t, c)
	c.Capture("cli_command_run", map[string]any{
		"command":         "stats",
		"duration_bucket": "<1s",
		"exit_class":      "ok",
	})
	c.Close()
	assert.Zero(t, srv.calls.Load(), "recording an event sends nothing")
	assert.Equal(t, 1, spooledCount(t))

	<-StartFlush(cfg)
	got := srv.received()
	require.Len(t, got, 1)
	ev := got[0]
	assert.Equal(t, "phc_test", srv.keys[0])
	assert.Equal(t, "cli_command_run", ev.Event)
	_, err := uuid.Parse(ev.DistinctID)
	require.NoError(t, err, "distinct_id must be the anonymous machine UUID")
	_, err = uuid.Parse(ev.UUID)
	require.NoError(t, err)
	assert.Equal(t, "stats", ev.Properties["command"])
	assert.Equal(t, "<1s", ev.Properties["duration_bucket"])
	assert.Equal(t, "ok", ev.Properties["exit_class"])
	assert.Equal(t, "cli", ev.Properties["surface"])
	assert.Equal(t, "1.2.0-test", ev.Properties["app_version"])
	assert.NotEmpty(t, ev.Properties["os"])
	assert.NotEmpty(t, ev.Properties["arch"])
	assert.Zero(t, spooledCount(t), "what was delivered is deleted")

	<-StartFlush(cfg)
	assert.Len(t, srv.received(), 1, "a delivered event is sent once")
}

func TestOptedOutWritesNothingAndSendsNothing(t *testing.T) {
	cfg := clearLatticeEnv(t)
	srv := newBatchServer(t)
	setBuildInfo(t, "phc_test", srv.URL)
	t.Setenv(EnvOptOut, "0")

	c := New(cfg, Options{Surface: "cli", Version: "test"})
	assert.Nil(t, c, "KAPI_TELEMETRY=0 must yield a nil (inert) client")
	c.Capture("cli_command_run", map[string]any{"command": "stats"})
	c.Close()
	<-StartFlush(cfg)

	_, err := os.Stat(SpoolDir())
	assert.True(t, os.IsNotExist(err), "nothing is written when telemetry is off")
	assert.Zero(t, srv.calls.Load(), "no HTTP request may be attempted when opted out")
}

func TestOptingOutDiscardsWhatWasRecorded(t *testing.T) {
	cfg := clearLatticeEnv(t)
	srv := newBatchServer(t)
	setBuildInfo(t, "phc_test", srv.URL)

	c := New(cfg, Options{Surface: "cli", Version: "test"})
	c.Capture("cli_command_run", nil)
	require.Equal(t, 1, spooledCount(t))

	t.Setenv(EnvDoNotTrack, "1")
	<-StartFlush(cfg)
	_, err := os.Stat(SpoolDir())
	assert.True(t, os.IsNotExist(err), "a disabled command deletes the spool")
	assert.Zero(t, srv.calls.Load())
}

func TestRecordingNeverWaitsOnTheNetwork(t *testing.T) {
	cfg := clearLatticeEnv(t)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release // the endpoint never answers while the test measures
	}))
	defer srv.Close()
	defer unblock()
	setBuildInfo(t, "phc_test", srv.URL)

	// A flush is in flight against the hung endpoint, as at the start of a
	// command; recording and closing still return at once.
	c := New(cfg, Options{Surface: "cli", Version: "test"})
	c.Capture("cli_first_run", nil)
	done := StartFlush(cfg)

	start := time.Now()
	c.Capture("cli_command_run", nil)
	c.Close()
	assert.Less(t, time.Since(start), 100*time.Millisecond, "the exit path must not wait for the network")
	select {
	case <-done:
		t.Fatal("the flush cannot have finished against a hung endpoint")
	default:
	}
	c.Capture("ignored after close", nil)

	// Let the flush finish before the temporary directories go.
	unblock()
	<-done
}

func TestFailedSendKeepsTheEvents(t *testing.T) {
	cfg := clearLatticeEnv(t)
	srv := newBatchServer(t)
	setBuildInfo(t, "phc_test", srv.URL)
	c := New(cfg, Options{Surface: "cli", Version: "test"})
	for range 3 {
		c.Capture("cli_command_run", nil)
	}

	srv.status.Store(http.StatusServiceUnavailable)
	<-StartFlush(cfg)
	assert.Equal(t, 3, spooledCount(t), "a server error keeps every event")

	// No endpoint at all keeps them too.
	setBuildInfo(t, "phc_test", "http://127.0.0.1:1")
	<-StartFlush(cfg)
	assert.Equal(t, 3, spooledCount(t), "a refused connection keeps every event")

	setBuildInfo(t, "phc_test", srv.URL)
	srv.status.Store(http.StatusOK)
	<-StartFlush(cfg)
	assert.Len(t, srv.received(), 3)
	assert.Zero(t, spooledCount(t))
}

func TestSpoolCapDropsTheOldest(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "spool")
	now := time.Now()
	for i := range maxSpooled + 25 {
		ev := spooledEvent{UUID: uuid.NewString(), Event: "e", Properties: map[string]any{"i": i}}
		require.NoError(t, writeSpooled(dir, ev, now.Add(time.Duration(i)*time.Millisecond)))
	}
	names := spooledIn(t, dir)
	require.Len(t, names, maxSpooled)
	first, ok := readIn(t, dir, names[0], now.Add(time.Hour))
	require.True(t, ok)
	assert.InDelta(t, 25, first.Properties["i"], 0, "the 25 oldest went")

	// An event past maxAge goes on the next write.
	old := spooledEvent{UUID: uuid.NewString(), Event: "old"}
	require.NoError(t, writeSpooled(dir, old, now.Add(-maxAge-time.Hour)))
	require.NoError(t, writeSpooled(dir, spooledEvent{UUID: uuid.NewString(), Event: "new"}, now.Add(time.Hour)))
	for _, name := range spooledIn(t, dir) {
		ev, ok := readIn(t, dir, name, now.Add(time.Hour))
		require.True(t, ok)
		assert.NotEqual(t, "old", ev.Event)
	}
	assert.LessOrEqual(t, len(spooledIn(t, dir)), maxSpooled)
}

func TestConcurrentFlushesSendEachEventOnce(t *testing.T) {
	cfg := clearLatticeEnv(t)
	srv := newBatchServer(t)
	setBuildInfo(t, "phc_test", srv.URL)
	c := New(cfg, Options{Surface: "cli", Version: "test"})
	const n = 250
	for range n {
		c.Capture("cli_command_run", nil)
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { <-StartFlush(cfg) })
	}
	wg.Wait()

	seen := map[string]int{}
	for _, ev := range srv.received() {
		seen[ev.UUID]++
	}
	assert.Len(t, seen, n, "every event arrives")
	for id, count := range seen {
		assert.Equal(t, 1, count, "event %s sent more than once", id)
	}
	assert.Zero(t, spooledCount(t))
}

func TestAbandonedClaimIsSentLater(t *testing.T) {
	cfg := clearLatticeEnv(t)
	srv := newBatchServer(t)
	setBuildInfo(t, "phc_test", srv.URL)
	c := New(cfg, Options{Surface: "cli", Version: "test"})
	c.Capture("cli_command_run", nil)

	// A sender that claimed the event and exited before its send finished.
	dir := SpoolDir()
	names := spooledIn(t, dir)
	require.Len(t, names, 1)
	claim := filepath.Join(dir, claimPrefix+"00000000000000000001-deadbeef")
	require.NoError(t, os.Mkdir(claim, 0o700))
	require.NoError(t, os.Rename(filepath.Join(dir, names[0]), filepath.Join(claim, names[0])))

	<-StartFlush(cfg)
	assert.Len(t, srv.received(), 1, "a stale claim's events are sent by a later command")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "the spool is empty once everything is delivered")
}

func TestFreshClaimOfAnExitedSenderIsSentAtOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("kapi cannot ask whether another process exited on Windows; such a claim waits for claimStale")
	}
	cfg := clearLatticeEnv(t)
	srv := newBatchServer(t)
	setBuildInfo(t, "phc_test", srv.URL)
	c := New(cfg, Options{Surface: "cli", Version: "test"})
	c.Capture("cli_command_run", nil)

	// A process that has exited, as a short command that claimed the event
	// and ended while its request was in flight.
	exited := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^$")
	require.NoError(t, exited.Run())
	pid := exited.ProcessState.Pid()

	dir := SpoolDir()
	names := spooledIn(t, dir)
	require.Len(t, names, 1)
	claim := filepath.Join(dir, fmt.Sprintf("%s%020d-%d-cafef00d", claimPrefix, time.Now().UnixNano(), pid))
	require.NoError(t, os.Mkdir(claim, 0o700))
	require.NoError(t, os.Rename(filepath.Join(dir, names[0]), filepath.Join(claim, names[0])))

	<-StartFlush(cfg)
	assert.Len(t, srv.received(), 1, "the claim of an exited sender is taken back before claimStale")
}

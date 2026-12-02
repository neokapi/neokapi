//go:build !notelemetry

package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/neokapi/neokapi/core/dataroot"
	"github.com/neokapi/neokapi/host/config"
)

// The spool holds the events recorded and not yet sent, one file per event,
// in the user cache directory. Capture writes a file; StartFlush, at the
// start of a later command, sends what the spool holds and deletes what was
// delivered. Every kapi process (the CLI, Kapi Desktop, the MCP server) may
// write and send at once, so nothing is edited in place. An event is written
// to a temporary name and renamed into the spool. A sender claims events by
// renaming them into a claim directory of its own before sending them. A
// rename moves a file once, so no two senders hold the same event.
const (
	// maxSpooled caps the events the spool keeps; past it the oldest go.
	maxSpooled = 500
	// maxEventBytes refuses an event file larger than any event kapi
	// records, so a stray file cannot make a batch large.
	maxEventBytes = 16 << 10
	// maxAge drops an event recorded longer ago than this, sent or not.
	maxAge = 7 * 24 * time.Hour
	// batchSize is the most events one request carries.
	batchSize = 100
	// claimStale is the age after which a claim directory belongs to a
	// sender that exited before it finished, and another sender takes its
	// events back. A live sender's request times out well before it. A claim
	// whose sender is known to have exited is taken back at once.
	claimStale = 30 * time.Second
	// sendTimeout bounds one request.
	sendTimeout = 5 * time.Second
)

const (
	eventPrefix = "ev-"
	claimPrefix = "claim-"
	tmpPrefix   = ".tmp-"
)

// spooledEvent is one event as PostHog's batch endpoint takes it.
type spooledEvent struct {
	UUID       string         `json:"uuid"`
	Event      string         `json:"event"`
	DistinctID string         `json:"distinct_id"`
	Timestamp  string         `json:"timestamp"`
	Properties map[string]any `json:"properties"`
}

// SpoolDir is the directory that holds the events not yet sent:
// $XDG_CACHE_HOME/kapi/telemetry, or ~/.cache/kapi/telemetry. It is empty
// when neither can be found, and then nothing is recorded.
func SpoolDir() string {
	base := os.Getenv("XDG_CACHE_HOME")
	if base == "" {
		home, err := dataroot.UserHomeDir()
		if err != nil || home == "" {
			return ""
		}
		base = filepath.Join(home, ".cache")
	}
	return filepath.Join(base, "kapi", "telemetry")
}

// openSpool opens dir, the spool, as an os.Root: every read, write, rename
// and removal below goes through it, so nothing the spool holds can lead
// outside it. With create set, a missing spool is made beneath its nearest
// existing parent.
func openSpool(dir string, create bool) (*os.Root, error) {
	if dir == "" {
		return nil, errors.New("no cache directory")
	}
	r, err := os.OpenRoot(dir)
	if err == nil || !create {
		return r, err
	}
	for parent := filepath.Dir(dir); ; parent = filepath.Dir(parent) {
		if pr, perr := os.OpenRoot(parent); perr == nil {
			rel, rerr := filepath.Rel(parent, dir)
			if rerr == nil {
				rerr = pr.MkdirAll(rel, 0o700)
			}
			_ = pr.Close()
			if rerr != nil {
				return nil, rerr
			}
			return os.OpenRoot(dir)
		}
		if parent == filepath.Dir(parent) {
			return nil, err
		}
	}
}

// readDir lists name inside r.
func readDir(r *os.Root, name string) []os.DirEntry {
	f, err := r.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	entries, _ := f.ReadDir(-1)
	return entries
}

// writeSpooled records ev in the spool at dir, then trims the spool to its
// bounds.
func writeSpooled(dir string, ev spooledEvent, now time.Time) error {
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if len(data) > maxEventBytes {
		return fmt.Errorf("event of %d bytes exceeds %d", len(data), maxEventBytes)
	}
	r, err := openSpool(dir, true)
	if err != nil {
		return err
	}
	defer r.Close()
	id := uuid.NewString()
	tmp := tmpPrefix + id
	if err := r.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	name := fmt.Sprintf("%s%020d-%s.json", eventPrefix, now.UnixNano(), id[:8])
	if err := r.Rename(tmp, name); err != nil {
		_ = r.Remove(tmp)
		return err
	}
	pruneSpool(r, now)
	return nil
}

// spooledAt is the time an event or claim file name records, and whether the
// name carries one.
func spooledAt(name, prefix string) (time.Time, bool) {
	rest, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return time.Time{}, false
	}
	stamp, _, _ := strings.Cut(rest, "-")
	n, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(0, n), true
}

// spooledEvents lists the event files directly in the spool, oldest first.
func spooledEvents(r *os.Root) []string {
	var out []string
	for _, e := range readDir(r, ".") {
		if !e.IsDir() && strings.HasPrefix(e.Name(), eventPrefix) && strings.HasSuffix(e.Name(), ".json") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// pruneSpool deletes the events older than maxAge and, past maxSpooled, the
// oldest, along with temporary files a writer left behind.
func pruneSpool(r *os.Root, now time.Time) {
	names := spooledEvents(r)
	keep := names[:0]
	for _, name := range names {
		if at, ok := spooledAt(name, eventPrefix); !ok || now.Sub(at) > maxAge {
			_ = r.Remove(name)
			continue
		}
		keep = append(keep, name)
	}
	for len(keep) > maxSpooled {
		_ = r.Remove(keep[0])
		keep = keep[1:]
	}
	for _, e := range readDir(r, ".") {
		if !strings.HasPrefix(e.Name(), tmpPrefix) {
			continue
		}
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > claimStale {
			_ = r.RemoveAll(e.Name())
		}
	}
}

// StartFlush sends the spool in the background when telemetry is enabled,
// and returns a channel closed when the send has finished. Nothing waits on
// it at exit: whatever is not sent when the process ends stays in the spool
// for a later command. When telemetry is disabled it deletes the spool, so
// opting out also discards what was recorded before.
func StartFlush(cfg *config.AppConfig) <-chan struct{} {
	done := make(chan struct{})
	if !Resolve(cfg).Enabled {
		DiscardSpool()
		close(done)
		return done
	}
	r, err := openSpool(SpoolDir(), false)
	if err != nil {
		close(done)
		return done
	}
	if !spoolHasWork(r) {
		_ = r.Close()
		close(done)
		return done
	}
	endpoint, key := resolvedEndpoint(), apiKey
	go func() {
		defer close(done)
		defer r.Close()
		if err := flushSpool(context.Background(), r, endpoint, key, time.Now()); err != nil {
			debugf("flush: %v", err)
		}
	}()
	return done
}

// spoolHasWork reports whether the spool holds an event or a claim, so a
// command with nothing to send starts no goroutine.
func spoolHasWork(r *os.Root) bool {
	for _, e := range readDir(r, ".") {
		if strings.HasPrefix(e.Name(), eventPrefix) || strings.HasPrefix(e.Name(), claimPrefix) {
			return true
		}
	}
	return false
}

// DiscardSpool deletes every recorded event that has not been sent.
func DiscardSpool() {
	dir := SpoolDir()
	if dir == "" {
		return
	}
	parent, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return
	}
	defer parent.Close()
	if _, err := parent.Lstat(filepath.Base(dir)); err != nil {
		return
	}
	_ = parent.RemoveAll(filepath.Base(dir))
}

// flushSpool claims the spool's events, sends them in batches, deletes what
// was delivered and returns the rest to the spool.
func flushSpool(ctx context.Context, r *os.Root, endpoint, key string, now time.Time) error {
	reclaimAbandoned(r, now)
	claim := newClaimName(now)
	if err := r.Mkdir(claim, 0o700); err != nil {
		return err
	}
	defer func() { _ = r.Remove(claim) }() // only succeeds once empty
	var claimed []string
	for _, name := range spooledEvents(r) {
		if r.Rename(name, filepath.Join(claim, name)) == nil {
			claimed = append(claimed, name)
		}
	}
	httpc := &http.Client{Timeout: sendTimeout}
	for len(claimed) > 0 {
		n := min(batchSize, len(claimed))
		var events []spooledEvent
		var sent []string
		for _, name := range claimed[:n] {
			path := filepath.Join(claim, name)
			ev, ok := readSpooled(r, path, now)
			if !ok {
				_ = r.Remove(path)
				continue
			}
			events = append(events, ev)
			sent = append(sent, name)
		}
		if len(events) > 0 {
			if err := postBatch(ctx, httpc, endpoint, key, events); err != nil {
				for _, name := range claimed {
					_ = r.Rename(filepath.Join(claim, name), name)
				}
				return err
			}
		}
		for _, name := range sent {
			_ = r.Remove(filepath.Join(claim, name))
		}
		claimed = claimed[n:]
	}
	return nil
}

// newClaimName names a claim directory of this process: the time, the
// process id claimerExited reads, and a random suffix.
func newClaimName(now time.Time) string {
	return fmt.Sprintf("%s%020d-%d-%s", claimPrefix, now.UnixNano(), os.Getpid(), uuid.NewString()[:8])
}

// readSpooled reads the event file at name inside the spool; a file too
// large, unreadable or past maxAge reports false.
func readSpooled(r *os.Root, name string, now time.Time) (spooledEvent, bool) {
	if at, ok := spooledAt(filepath.Base(name), eventPrefix); !ok || now.Sub(at) > maxAge {
		return spooledEvent{}, false
	}
	info, err := r.Stat(name)
	if err != nil || info.Size() > maxEventBytes {
		return spooledEvent{}, false
	}
	data, err := r.ReadFile(name)
	if err != nil {
		return spooledEvent{}, false
	}
	var ev spooledEvent
	if json.Unmarshal(data, &ev) != nil || ev.Event == "" {
		return spooledEvent{}, false
	}
	return ev, true
}

// reclaimAbandoned returns to the spool the events of every claim whose
// sender has exited, or that is older than claimStale: a sender that exited
// before its send finished leaves them. The claim is first renamed to a name
// of this sender's own, so only one sender takes it back.
func reclaimAbandoned(r *os.Root, now time.Time) {
	for _, e := range readDir(r, ".") {
		if !e.IsDir() {
			continue
		}
		at, ok := spooledAt(e.Name(), claimPrefix)
		if !ok || (now.Sub(at) < claimStale && !claimerExited(e.Name())) {
			continue
		}
		// The new name is a claim of this process, so events it has not yet
		// moved back when it exits are taken back by the next sender in turn.
		taken := newClaimName(time.Now())
		if r.Rename(e.Name(), taken) != nil {
			continue
		}
		for _, f := range readDir(r, taken) {
			if strings.HasPrefix(f.Name(), eventPrefix) {
				_ = r.Rename(filepath.Join(taken, f.Name()), f.Name())
			}
		}
		_ = r.RemoveAll(taken)
	}
}

// claimerExited reports whether the process a claim directory's name records
// has exited. A name without a process id, or a process kapi cannot ask
// about, counts as still running, and the claim waits for claimStale.
func claimerExited(name string) bool {
	parts := strings.SplitN(strings.TrimPrefix(name, claimPrefix), "-", 3)
	if len(parts) != 3 {
		return false
	}
	pid, err := strconv.Atoi(parts[1])
	if err != nil || pid <= 0 || pid == os.Getpid() {
		return false
	}
	return processExited(pid)
}

// errRetry marks a response that leaves the events in the spool for a later
// send: a server error, a rate limit or no response at all.
var errRetry = errors.New("send again later")

// postBatch sends events to the batch endpoint. A 2xx response delivers
// them. A 4xx other than 429 rejects them for good, so they count as sent
// rather than filling the spool with events the endpoint will never take.
func postBatch(ctx context.Context, httpc *http.Client, endpoint, key string, events []spooledEvent) error {
	body, err := json.Marshal(map[string]any{"api_key": key, "batch": events})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/batch/", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpc.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", errRetry, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	debugf("posted %d event(s): %s", len(events), resp.Status)
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("%w: %s", errRetry, resp.Status)
	}
	return nil
}

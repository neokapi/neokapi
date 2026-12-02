//go:build !notelemetry

package telemetry

import (
	"maps"
	"runtime"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/neokapi/neokapi/host/config"
)

// compiledOut is false in normal builds; the notelemetry build tag swaps in
// stub.go, which stubs the whole client out at compile time.
const compiledOut = false

// Client records events for PostHog. Capture writes each event to the spool
// in the user cache directory and returns; nothing is sent from the process
// that records the event. A later command sends the spool (StartFlush), so
// no command waits for the network on its way out. All methods are
// nil-safe, and failures are silent (debug-log only): telemetry never blocks
// or fails the running command.
type Client struct {
	distinctID string
	base       map[string]any
	spool      string

	mu     sync.Mutex
	closed bool
}

// New returns a Client, or nil when the opt-out lattice disables telemetry
// (Resolve). The nil client is safe to use: Capture and Close are no-ops on
// it, so callers never branch, and it writes nothing.
func New(cfg *config.AppConfig, opts Options) *Client {
	st := Resolve(cfg)
	if !st.Enabled {
		debugf("disabled: %s", st.Reason)
		return nil
	}
	id := opts.DistinctID
	if id == "" {
		id = MachineID(cfg)
	}
	return &Client{
		distinctID: id,
		base: map[string]any{
			"surface":     opts.Surface,
			"app_version": opts.Version,
			"os":          runtime.GOOS,
			"arch":        runtime.GOARCH,
		},
		spool: SpoolDir(),
	}
}

// Capture records an event in the spool. It never waits on the network.
// Safe on a nil or closed client.
func (c *Client) Capture(name string, props map[string]any) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	merged := make(map[string]any, len(c.base)+len(props)+1)
	maps.Copy(merged, c.base)
	maps.Copy(merged, props)
	merged["$lib"] = "neokapi-host-telemetry"
	ev := spooledEvent{
		// The uuid lets the endpoint drop a copy of an event sent twice: a
		// command that exits while its send is in flight cannot tell whether
		// the batch arrived, so a later command sends it again.
		UUID:       uuid.NewString(),
		Event:      name,
		DistinctID: c.distinctID,
		Timestamp:  time.Now().UTC().Format(time.RFC3339),
		Properties: merged,
	}
	if err := writeSpooled(c.spool, ev, time.Now()); err != nil {
		debugf("spool %s: %v", name, err)
	}
}

// Close stops the client: later captures are dropped. It returns at once.
func (c *Client) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
}

package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	neturl "net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/neokapi/neokapi/core/convergence"
)

// This file is the client half of the server-side convergence-run protocol
// (strategy 2026-07-kapi-up doc 03): a connected project's `kapi up` pushes,
// starts a run here, streams its convergence.Event feed over SSE (the one
// protocol every venue speaks), and pulls the produced targets. The run
// entity + SSE endpoint live on the server (bowrain/server); this is the
// transport for them.

// ConvergenceRun is the server's view of one convergence run: the JSON the
// REST endpoints return. It mirrors the run entity persisted server-side; the
// per-locale standing rolls up the same convergence.Event stream the run
// emitted.
type ConvergenceRun struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	Stream    string `json:"stream,omitempty"` // the stream the run converges
	// Trigger says what started the run: cli or manual from a client; push,
	// preview, upload, fetch, recheck, try-again, review, drafting,
	// source-change, hold_released or reconcile from the server.
	Trigger       string                      `json:"trigger"`
	State         string                      `json:"state"` // running | converged | parked | canceled | failed
	Passes        int                         `json:"passes"`
	Locales       []ConvergenceLocaleStanding `json:"locales,omitempty"`
	FailingChecks int                         `json:"failing_checks,omitempty"`
	Error         string                      `json:"error,omitempty"` // set when State is failed/canceled
	// StallReason is the machine-readable cause a run did not converge
	// (needs_credits | source_not_ready | needs_ai_key | …), so the CLI/UI offers
	// the right next action (epic 019). Empty on a converged run.
	StallReason string `json:"stall_reason,omitempty"`
	// CurrentStage/CurrentLocale surface the run's live loop position
	// (settle-source | translate | …); BlockedOnSource is how many source blocks
	// the settle phase held below the gate ("settle your source first").
	CurrentStage    string     `json:"current_stage,omitempty"`
	CurrentLocale   string     `json:"current_locale,omitempty"`
	BlockedOnSource int        `json:"blocked_on_source,omitempty"`
	CreatedAt       time.Time  `json:"created_at,omitzero"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
	// OlderPrompt is what the start did with the project's AI translations
	// made with an older prompt. The server sets it only when the start named
	// a decision (StartConvergenceRunRequest.Redraft); a server too old to
	// act on one leaves it nil.
	OlderPrompt *ConvergenceRunOlderPrompt `json:"older_prompt,omitempty"`
}

// ConvergenceRunOlderPrompt is a run start's decision on the project's AI
// translations made with an older prompt: Decision is keep or redraft, and
// Count is how many it covered.
type ConvergenceRunOlderPrompt struct {
	Decision string `json:"decision"`
	Count    int    `json:"count"`
}

// ConvergenceLocaleStanding is one locale's standing within a run: the final
// (or latest) per-locale rollup. It is the framework's standing type: the
// server persists what core/convergence.Standing folds out of the event
// stream, and this is the same shape coming back over the wire.
type ConvergenceLocaleStanding = convergence.LocaleStanding

// StartConvergenceRunRequest is the POST body to start a run.
type StartConvergenceRunRequest struct {
	Trigger string   `json:"trigger"`           // kapi sends cli; empty means manual
	Locales []string `json:"locales,omitempty"` // limit to these locales; empty = all pending
	// Stream is the stream the run converges. Empty means the client's own
	// stream, the one its pushes land on.
	Stream string `json:"stream,omitempty"`
	// Scope is the epic-019 pre-flight consent scope: all | ready-only | none.
	// Empty defaults to "all". "none" is transport-only (no run started).
	Scope string `json:"scope,omitempty"`
	// Confirmed records explicit estimate confirmation (analytics/audit).
	Confirmed bool `json:"confirmed,omitempty"`
	// Redraft is `kapi up --redraft`: keep or redraft. The server keeps, or
	// translates again, the project's AI translations made with an older
	// prompt before the run starts. It is the project's decision and needs
	// the manage-project permission. Empty leaves them to the project's
	// redraft_on_contract_change.
	Redraft string `json:"redraft,omitempty"`
}

// ConvergenceEstimate is the provider-free pre-flight the server computes before
// a run (epic 019, theme B): source readiness first, then the per-locale content memory/AI
// split and credit cost for the ready source, then the workspace balance. It
// mirrors the server's convergenceEstimateView.
type ConvergenceEstimate struct {
	Source  ConvergenceSourceReadiness  `json:"source"`
	Locales []ConvergenceEstimateLocale `json:"locales,omitempty"`
	Totals  ConvergenceEstimateTotals   `json:"totals"`
	Credits *ConvergenceEstimateCredits `json:"credits,omitempty"`
	// OwnAI is true when the workspace drafts with an AI provider of its own. A
	// run then spends no credits.
	OwnAI bool   `json:"own_ai,omitempty"`
	Note  string `json:"note,omitempty"`
}

// ConvergenceSourceReadiness is the source-first split: ready vs. held on the
// gate.
type ConvergenceSourceReadiness struct {
	Gate  string `json:"gate"`
	Total int    `json:"total"`
	Ready int    `json:"ready"`
	Held  int    `json:"held"`
}

// ConvergenceEstimateLocale is one locale's estimated work over the ready
// source.
type ConvergenceEstimateLocale struct {
	Locale    string `json:"locale"`
	Pending   int    `json:"pending"`
	ViaMemory int    `json:"via_memory"`
	ViaAI     int    `json:"via_ai"`
	// TokenEstimate is about how many tokens the AI requests bill, input and
	// output.
	TokenEstimate int `json:"token_estimate"`
}

// ConvergenceEstimateTotals rolls the per-locale work up across locales.
type ConvergenceEstimateTotals struct {
	Pending       int `json:"pending"`
	ViaMemory     int `json:"via_memory"`
	ViaAI         int `json:"via_ai"`
	TokenEstimate int `json:"token_estimate"`
	// NeedsPerson is the texts without a translation that a run leaves to a
	// person, after repeated drafts failed. They are not in Pending.
	NeedsPerson int `json:"needs_person,omitempty"`
}

// ConvergenceEstimateCredits is the credit/$ side: the AI remainder's cost, the
// workspace balance, and how much of the AI work it covers.
type ConvergenceEstimateCredits struct {
	EstimatedCredits int64   `json:"estimated_credits"`
	EstimatedUSD     float64 `json:"estimated_usd"`
	Balance          int64   `json:"balance"`
	// Unlimited is true for a workspace without a credit limit. The balance is
	// then a number to leave out.
	Unlimited     bool `json:"unlimited,omitempty"`
	CoversAllAI   bool `json:"covers_all_ai"`
	CoversAIUnits int  `json:"covers_ai_units"`
	// Purchasable is true when the owner of the workspace can buy credits.
	Purchasable bool `json:"purchasable,omitempty"`
}

// EstimateConvergence fetches the provider-free pre-flight estimate for the
// next run of the client's stream, the stream StartConvergenceRun starts by
// default. It starts no run and calls no AI provider.
func (c *Client) EstimateConvergence(ctx context.Context) (*ConvergenceEstimate, error) {
	if c == nil {
		return nil, errors.New("bowrain: project is not connected to a server")
	}
	url := c.projectPrefix() + "/convergence/estimate"
	url += "?stream=" + neturl.QueryEscape(c.Stream())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("estimate convergence: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("estimate convergence", resp.StatusCode, respBody)
	}
	var est ConvergenceEstimate
	if err := json.NewDecoder(resp.Body).Decode(&est); err != nil {
		return nil, fmt.Errorf("decode estimate: %w", err)
	}
	return &est, nil
}

// convergencePrefix is the project-scoped base for run endpoints.
func (c *Client) convergencePrefix() string {
	return c.projectPrefix() + "/convergence/runs"
}

// StartConvergenceRun asks the server to start (or reuse) a convergence run for
// one stream of the project, the client's own unless the request names
// another. When a run of the stream is already in flight the server returns
// that run (HTTP 200) rather than starting a second; a fresh run returns 201.
func (c *Client) StartConvergenceRun(ctx context.Context, req StartConvergenceRunRequest) (*ConvergenceRun, error) {
	if c == nil {
		return nil, errors.New("bowrain: project is not connected to a server")
	}
	if req.Stream == "" {
		req.Stream = c.Stream()
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.convergencePrefix(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	// One run of a stream is open at a time. A second request returns it, or
	// opens one that finds nothing left to do.
	resp, err := c.Do(sameEffect(httpReq))
	if err != nil {
		return nil, fmt.Errorf("start convergence run: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("start convergence run", resp.StatusCode, respBody)
	}
	var run ConvergenceRun
	if err := json.NewDecoder(resp.Body).Decode(&run); err != nil {
		return nil, fmt.Errorf("decode convergence run: %w", err)
	}
	return &run, nil
}

// ListConvergenceRuns returns the project's recent runs, newest first. limit
// <= 0 uses the server default.
func (c *Client) ListConvergenceRuns(ctx context.Context, limit int) ([]ConvergenceRun, error) {
	u := c.convergencePrefix()
	if limit > 0 {
		u += "?limit=" + strconv.Itoa(limit)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list convergence runs: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("list convergence runs", resp.StatusCode, respBody)
	}
	var runs []ConvergenceRun
	if err := json.NewDecoder(resp.Body).Decode(&runs); err != nil {
		return nil, fmt.Errorf("decode convergence runs: %w", err)
	}
	return runs, nil
}

// GetConvergenceRun fetches one run by ID.
func (c *Client) GetConvergenceRun(ctx context.Context, runID string) (*ConvergenceRun, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.convergencePrefix()+"/"+runID, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("get convergence run: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("get convergence run", resp.StatusCode, respBody)
	}
	var run ConvergenceRun
	if err := json.NewDecoder(resp.Body).Decode(&run); err != nil {
		return nil, fmt.Errorf("decode convergence run: %w", err)
	}
	return &run, nil
}

// CancelConvergenceRun requests cancellation of an in-flight run.
func (c *Client) CancelConvergenceRun(ctx context.Context, runID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.convergencePrefix()+"/"+runID+"/cancel", nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	resp, err := c.Do(sameEffect(req))
	if err != nil {
		return fmt.Errorf("cancel convergence run: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		respBody, _ := io.ReadAll(resp.Body)
		return NewStatusError("cancel convergence run", resp.StatusCode, respBody)
	}
	return nil
}

// ConvergenceStream is the server's state of one stream of the project: the
// work its needs-work set owes, by state, each language's state when the
// stream last went quiet, and its newest view.
type ConvergenceStream struct {
	ProjectID string `json:"project_id"`
	Stream    string `json:"stream"`
	// State is working, held, needs_person, behind or converged.
	State string `json:"state"`
	// HoldReason is the reason a held stream holds work for longest.
	HoldReason string                `json:"hold_reason,omitempty"`
	Work       ConvergenceStreamWork `json:"work"`
	// Languages is each target language's state, passed or behind.
	Languages []ConvergenceStreamLanguage `json:"languages,omitempty"`
	LatestRun *ConvergenceRun             `json:"latest_run,omitempty"`
}

// ConvergenceStreamWork counts a stream's needs-work rows by state.
type ConvergenceStreamWork struct {
	NeedsWork   int            `json:"needs_work"`
	Unread      int            `json:"unread"`
	Held        int            `json:"held"`
	HeldReasons map[string]int `json:"held_reasons,omitempty"`
	NeedsPerson int            `json:"needs_person"`
}

// ConvergenceStreamLanguage is one language's state on a stream.
type ConvergenceStreamLanguage struct {
	Locale string `json:"locale"`
	State  string `json:"state"`
}

// Stream states the server reports.
const (
	StreamWorking   = "working"
	StreamConverged = "converged"
)

// Running reports that the server works the stream now.
func (s *ConvergenceStream) Running() bool {
	return s != nil && (s.State == StreamWorking || (s.LatestRun != nil && s.LatestRun.State == "running"))
}

// GetConvergenceStream reads the state of one stream of the project, the
// client's own when stream is empty. A server that predates stream state
// answers (nil, nil), and the caller reads its runs instead.
func (c *Client) GetConvergenceStream(ctx context.Context, stream string) (*ConvergenceStream, error) {
	if c == nil {
		return nil, errors.New("bowrain: project is not connected to a server")
	}
	if stream == "" {
		stream = c.Stream()
	}
	u := c.projectPrefix() + "/convergence/streams/" + neturl.PathEscape(stream) + "?limit=1"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("get convergence stream: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("get convergence stream", resp.StatusCode, respBody)
	}
	var st ConvergenceStream
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return nil, fmt.Errorf("decode convergence stream: %w", err)
	}
	if st.Stream == "" || st.State == "" {
		// Not a stream's state: a server that answers the path with
		// something else predates it.
		return nil, nil
	}
	return &st, nil
}

// StreamConvergenceRunEvents subscribes to a run's SSE event stream and calls
// onEvent for each convergence.Event until the terminal EventDone. A run is
// long-lived, so the underlying connection can drop mid-run (proxy idle
// timeout, LB reset, brief network blip) with a CLEAN EOF and no terminal
// frame. Treating that as success would make `kapi up` pull partial results
// and report a still-running run as finished.
//
// So this connects again after a premature close, after a connection silent
// for longer than runStreamIdleBound, and while the server is away, as a
// repeated request does (WithRepeats, whose limits apply here and whose
// defaults apply without it). Each connection resumes from the last seen SSE
// id (Last-Event-ID), so the server replays only the events after it and none
// is delivered twice. It returns on the terminal frame, a status about the run
// itself, the end of the limit, or ctx cancellation. The run goes on without
// a watch: the server keeps it and its events, and `kapi status` reads them.
func (c *Client) StreamConvergenceRunEvents(ctx context.Context, runID string, onEvent func(convergence.Event)) error {
	o := repeatsOf(ctx)
	if o == nil {
		o = newOutage(Repeats{Tell: func(line string) { slog.Warn(line, "run", runID) }})
	}
	tries := o.tries()
	lastID := ""
	refreshed := false
	for {
		began := time.Now()
		end := c.streamOnce(ctx, runID, lastID, onEvent)
		switch {
		case end.done:
			return nil // saw the terminal EventDone
		case ctx.Err() != nil:
			// ctx cancellation / deadline is the caller's signal, not a retry.
			return ctx.Err()
		case end.connected:
			// The connection ended before the terminal frame: the run is still
			// going.
			o.over()
			refreshed = false
			if end.lastID != lastID || time.Since(began) > o.Longest {
				tries.pause = o.First
			}
			lastID = end.lastID
			if err := tries.rest(ctx); err != nil {
				return err
			}
		case end.away:
			again, err := tries.wait(ctx, end.atLeast)
			if err != nil {
				return err
			}
			if !again {
				return fmt.Errorf("no response from the server for %s, and the run may still be going: %w", o.Limit, end.err)
			}
		case end.refused != "" && !refreshed:
			// A run can go on for longer than an access token is valid.
			refreshed = true
			if err := c.refreshAfter(ctx, end.refused); err != nil {
				return err
			}
		default:
			return end.err
		}
	}
}

// streamEnd is how one connection to a run's event stream ended.
type streamEnd struct {
	done      bool   // the terminal EventDone arrived
	connected bool   // the server accepted the connection
	lastID    string // the last SSE id seen, for the next connection

	// away reports that the server was away, and atLeast how long the
	// response says to wait. err is why the connection was not accepted.
	away    bool
	atLeast time.Duration
	err     error

	// refused is the access token of a 401, when the client can refresh it.
	refused string
}

// streamOnce reads one SSE connection to exhaustion. A clean EOF with no
// terminal frame, a read error, and a connection silent past the idle bound
// all end it before the run is done.
func (c *Client) streamOnce(ctx context.Context, runID, lastID string, onEvent func(convergence.Event)) streamEnd {
	url := c.convergencePrefix() + "/" + runID + "/events"
	if lastID != "" {
		url += "?after=" + lastID
	}
	// connCtx belongs to this one connection. The idle watchdog cancels it, and
	// the caller reads its own ctx, so a watchdog cancel reads as a dropped
	// connection and never as the caller giving up.
	connCtx, cancelConn := context.WithCancel(ctx)
	defer cancelConn()
	bound := c.runStreamIdle()
	var silent atomic.Bool
	idle := time.AfterFunc(bound, func() {
		silent.Store(true)
		cancelConn()
	})
	defer idle.Stop()

	req, err := http.NewRequestWithContext(connCtx, http.MethodGet, url, nil)
	if err != nil {
		return streamEnd{err: fmt.Errorf("create request: %w", err)}
	}
	req.Header.Set("Accept", "text/event-stream")
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	sent := c.applyAuth(req)

	streamClient := PinnedHTTPClient(0) // no timeout: SSE is long-lived, ctx cancels it
	resp, err := streamClient.Do(req)
	if err != nil {
		if silent.Load() {
			err = fmt.Errorf("no response within %s", bound)
		}
		return streamEnd{away: true, err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		away, atLeast := serverAway(resp, nil)
		respBody, _ := io.ReadAll(resp.Body)
		end := streamEnd{away: away, atLeast: atLeast,
			err: NewStatusError("subscribe convergence run events", resp.StatusCode, respBody)}
		if _, refresh := c.tokens(); resp.StatusCode == http.StatusUnauthorized && refresh != "" {
			end.refused = sent
		}
		return end
	}

	scanner := bufio.NewScanner(resp.Body)
	// Events carry a full run standing per line; give the scanner generous room
	// for a large pending-locale list.
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		// Any line counts as the connection being alive: an event, a heartbeat
		// comment, or the blank line that ends a frame.
		idle.Reset(bound)
		line := scanner.Text()
		if id, ok := strings.CutPrefix(line, "id:"); ok {
			lastID = strings.TrimSpace(id)
			continue
		}
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue // SSE comments, event: lines, and blank separators
		}
		data = strings.TrimSpace(data)
		if data == "" {
			continue
		}
		var ev convergence.Event
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			continue // tolerate a malformed frame rather than abort the stream
		}
		if onEvent != nil {
			onEvent(ev)
		}
		if ev.Type == convergence.EventDone {
			return streamEnd{done: true, connected: true, lastID: lastID}
		}
	}
	if silent.Load() {
		// A silent connection is written to the log, because a reconnect that
		// leaves no trace is hard to explain later.
		slog.Warn("the run's event stream was silent past its bound; reconnecting",
			"run", runID, "bound", bound, "resume_from", lastID)
	}
	return streamEnd{connected: true, lastID: lastID}
}

// runStreamIdleBound is how long a run's event stream may stay silent before
// this client treats its connection as dropped and resumes from the last event
// id.
//
// A connection can die without a FIN or a reset, and a read on it never
// returns. The server sends a comment frame every 15 seconds while
// a run is quiet (convergenceHeartbeatEvery in bowrain/server), so three missed
// heartbeats mean the connection has gone. The bound also stays under the
// 60 second idle timeout of the CloudFront origin and the load balancer.
//
// The bound applies from the moment the request is sent, not only after a
// first heartbeat, so a connection that dies in its first 15 seconds is bounded
// too. Against a server that sends no heartbeat, a stage quiet for longer than
// the bound costs a reconnect, and the resume replays nothing twice.
const runStreamIdleBound = 45 * time.Second

func (c *Client) runStreamIdle() time.Duration {
	if c.streamIdleBound > 0 {
		return c.streamIdleBound
	}
	return runStreamIdleBound
}

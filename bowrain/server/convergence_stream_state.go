package server

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/id"
)

// The state of a stream (#4398, stage 6). The needs-work set, the stream's
// lease and its views say where a stream stands; the apps, `kapi status` and
// a connected `kapi up` read it here instead of the run rows. A run is a view
// of a stream, and the view routes stay for the clients that read them.

// Stream states, from the most to the least pressing.
const (
	// StreamWorking: a server works the stream now.
	StreamWorking = "working"
	// StreamHeld: a gate holds some of the stream's work (credits, quota,
	// the AI service, unsettled source).
	StreamHeld = "held"
	// StreamNeedsPerson: drafts kept leaving work owed, and the rows wait
	// for a person.
	StreamNeedsPerson = "needs_person"
	// StreamBehind: work is owed and no server works it yet.
	StreamBehind = "behind"
	// StreamConverged: nothing is owed.
	StreamConverged = "converged"
)

// streamStateWord returns the stream's state.
func streamStateWord(st *bstore.StreamState) string {
	switch {
	case st.Running():
		return StreamWorking
	case st.HeldCount() > 0:
		return StreamHeld
	case st.NeedsPerson > 0:
		return StreamNeedsPerson
	case st.NeedsWork > 0:
		return StreamBehind
	default:
		return StreamConverged
	}
}

// streamOutcome words a stream's state as a run outcome, the vocabulary a
// feed entry and the activity summary carry: converged when nothing is
// owed, parked with a stall reason when work is held, left to a person or
// still owed, and running while a server works the stream. A period whose
// views all failed, with work still owed, failed.
func streamOutcome(state, holdReason string, sum bstore.StreamActivity) (outcome, stallReason string) {
	switch state {
	case StreamConverged:
		return bstore.ConvergenceRunConverged, ""
	case StreamWorking:
		return bstore.ConvergenceRunRunning, ""
	}
	if sum.Views > 0 && sum.Failed == sum.Views {
		return bstore.ConvergenceRunFailed, sum.StallReason
	}
	switch state {
	case StreamHeld:
		return bstore.ConvergenceRunParked, holdReason
	case StreamNeedsPerson:
		return bstore.ConvergenceRunParked, StallNeedsPerson
	}
	// Work owed and quiet: the last view's reason says why it stopped.
	if sum.State == bstore.ConvergenceRunParked && sum.StallReason != "" {
		return bstore.ConvergenceRunParked, sum.StallReason
	}
	return bstore.ConvergenceRunParked, convergence.StallNoProgress
}

// streamLanguageView is one target language's state on a stream.
type streamLanguageView struct {
	Locale string `json:"locale"`
	// State is passed (no work owed when the stream last went quiet) or
	// behind.
	State string `json:"state"`
}

// streamWorkView counts a stream's needs-work rows by state.
type streamWorkView struct {
	// NeedsWork counts the rows owed and not held; Unread those no server
	// has read yet.
	NeedsWork int `json:"needs_work"`
	Unread    int `json:"unread"`
	// Held counts the held rows, and HeldReasons them by reason.
	Held        int            `json:"held"`
	HeldReasons map[string]int `json:"held_reasons,omitempty"`
	NeedsPerson int            `json:"needs_person"`
}

// convergenceStreamView is the REST shape of a stream's state
// (host/venue/client.ConvergenceStream decodes it).
type convergenceStreamView struct {
	ProjectID string `json:"project_id"`
	Stream    string `json:"stream"`
	// State is working, held, needs_person, behind or converged.
	State string `json:"state"`
	// HoldReason is the reason held longest, on a held stream: one of
	// ai_unavailable, needs_credits, quota_exceeded, provider_quota,
	// needs_ai_key, read_only, source_not_ready, first_import.
	HoldReason string         `json:"hold_reason,omitempty"`
	Work       streamWorkView `json:"work"`
	// Languages is each target language's state when the stream last went
	// quiet, sorted by locale.
	Languages []streamLanguageView `json:"languages,omitempty"`
	// LastActiveAt is when a server last took or gave up the stream.
	LastActiveAt string `json:"last_active_at,omitempty"`
	// LatestRun is the stream's newest view.
	LatestRun *convergenceRunView `json:"latest_run,omitempty"`
	// Runs is the stream's recent views, newest first, on the one-stream
	// route.
	Runs []convergenceRunView `json:"runs,omitempty"`
}

// toConvergenceStreamView renders a stream's state.
func toConvergenceStreamView(st *bstore.StreamState, holdReason string) convergenceStreamView {
	v := convergenceStreamView{
		ProjectID:  st.ProjectID,
		Stream:     st.Stream,
		State:      streamStateWord(st),
		HoldReason: holdReason,
		Work: streamWorkView{
			NeedsWork:   st.NeedsWork,
			Unread:      st.Unread,
			Held:        st.HeldCount(),
			HeldReasons: st.Held,
			NeedsPerson: st.NeedsPerson,
		},
	}
	switch {
	case st.HeldCount() == 0:
		v.HoldReason = ""
	case v.HoldReason == "":
		v.HoldReason = st.HoldReasons()[0]
	}
	for _, l := range slices.Sorted(maps.Keys(st.Languages)) {
		v.Languages = append(v.Languages, streamLanguageView{Locale: l, State: st.Languages[l]})
	}
	if !st.LastActiveAt.IsZero() {
		v.LastActiveAt = st.LastActiveAt.UTC().Format(time.RFC3339)
	}
	if st.LatestRun != nil {
		run := toConvergenceRunView(st.LatestRun)
		v.LatestRun = &run
	}
	return v
}

// streamState reads one stream's state and the reason it holds work for
// longest.
func (s *Server) streamState(ctx context.Context, projectID, stream string) (*bstore.StreamState, string, error) {
	st, err := s.ConvergenceRunStore.StreamStateOf(ctx, projectID, stream, time.Now())
	if err != nil {
		return nil, "", err
	}
	reason := ""
	if st.HeldCount() > 0 {
		if reason, err = s.ConvergenceRunStore.StreamHoldReason(ctx, projectID, st.Stream); err != nil {
			return nil, "", err
		}
	}
	return st, reason, nil
}

// HandleListConvergenceStreams returns the state of each of the project's
// streams, main first.
// GET /…/projects/:id/convergence/streams
func (s *Server) HandleListConvergenceStreams(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ConvergenceRunStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "convergence runs not configured"})
	}
	ctx := c.Request().Context()
	states, err := s.ConvergenceRunStore.StreamStates(ctx, c.Param("id"), time.Now())
	if err != nil {
		return serverErr(c, err)
	}
	views := make([]convergenceStreamView, 0, len(states))
	for _, st := range states {
		reason := ""
		if st.HeldCount() > 0 {
			if reason, err = s.ConvergenceRunStore.StreamHoldReason(ctx, st.ProjectID, st.Stream); err != nil {
				return serverErr(c, err)
			}
		}
		views = append(views, toConvergenceStreamView(st, reason))
	}
	return c.JSON(http.StatusOK, map[string]any{"streams": views})
}

// HandleGetConvergenceStream returns one stream's state with its recent
// views. A stream the reconciler never touched is converged, with no view.
// GET /…/projects/:id/convergence/streams/:stream?limit=N
func (s *Server) HandleGetConvergenceStream(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ConvergenceRunStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "convergence runs not configured"})
	}
	ctx := c.Request().Context()
	st, reason, err := s.streamState(ctx, c.Param("id"), c.Param("stream"))
	if err != nil {
		return serverErr(c, err)
	}
	v := toConvergenceStreamView(st, reason)
	limit, _ := pageParams(c, 20, maxListPageSize)
	runs, err := s.ConvergenceRunStore.ListStreamRuns(ctx, st.ProjectID, st.Stream, limit)
	if err != nil {
		return serverErr(c, err)
	}
	v.Runs = make([]convergenceRunView, 0, len(runs))
	for _, r := range runs {
		v.Runs = append(v.Runs, toConvergenceRunView(r))
	}
	return c.JSON(http.StatusOK, v)
}

// startStreamRunResponse answers a converge-now on a stream: the view opened
// or joined, and the stream's state after it.
type startStreamRunResponse struct {
	Run    convergenceRunView    `json:"run"`
	Stream convergenceStreamView `json:"stream"`
}

// HandleStartConvergenceStreamRun opens a view of the stream, a
// converge-now, or joins the open one. The body is the run start's, less
// the stream, which the route names.
// POST /…/projects/:id/convergence/streams/:stream/runs
func (s *Server) HandleStartConvergenceStreamRun(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermTranslate); err != nil {
		return err
	}
	if s.convergence == nil || s.ConvergenceRunStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "convergence runs not configured"})
	}
	var req startConvergenceRunRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.Scope == ConvergenceScopeNone {
		return c.NoContent(http.StatusNoContent)
	}
	trigger := req.Trigger
	if trigger == "" {
		trigger = "manual"
	}
	ctx := c.Request().Context()
	older, err := s.applyRunRedraft(c, c.Param("id"), c.Param("stream"), req.Redraft)
	if err != nil {
		return runRedraftErr(c, err)
	}
	run, created, err := s.convergence.startByPerson(ctx, c.Param("id"), c.Param("stream"), trigger, req.Locales)
	if err != nil {
		return serverErr(c, err)
	}
	st, reason, err := s.streamState(ctx, run.ProjectID, run.Stream)
	if err != nil {
		return serverErr(c, err)
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	view := toConvergenceRunView(run)
	view.OlderPrompt = older
	return c.JSON(status, startStreamRunResponse{Run: view, Stream: toConvergenceStreamView(st, reason)})
}

// publishStreamChanged announces that a view of the stream opened or ended,
// so the apps read the stream's state again at once rather than at its next
// activity summary.
func (o *convergenceOrchestrator) publishStreamChanged(ctx context.Context, run *bstore.ConvergenceRun) {
	bus := o.server.EventBus
	if bus == nil || run == nil {
		return
	}
	wsID := o.projectWorkspaceID(ctx, run.ProjectID)
	bus.Publish(platev.Event{
		ID: id.New(), Type: platev.EventConvergenceStreamChanged, Source: "convergence",
		ProjectID: run.ProjectID, Timestamp: time.Now().UTC(),
		Data: map[string]string{
			"workspace_id":   wsID,
			"workspace_slug": o.workspaceSlugFor(ctx, wsID),
			"stream":         runStream(run.Stream),
			"run_id":         run.ID,
			"run_state":      run.State,
		},
	})
}

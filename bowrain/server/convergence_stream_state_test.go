package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStreamOutcome(t *testing.T) {
	parked := bstore.StreamActivity{Views: 1, State: bstore.ConvergenceRunParked, StallReason: "checks_failing"}
	for _, tc := range []struct {
		name, state, holdReason string
		sum                     bstore.StreamActivity
		outcome, stall          string
	}{
		{"nothing owed", StreamConverged, "", parked, bstore.ConvergenceRunConverged, ""},
		{"busy at the cap", StreamWorking, "", parked, bstore.ConvergenceRunRunning, ""},
		{"held", StreamHeld, "needs_credits", parked, bstore.ConvergenceRunParked, "needs_credits"},
		{"left to a person", StreamNeedsPerson, "", parked, bstore.ConvergenceRunParked, StallNeedsPerson},
		{"owed, the view's reason", StreamBehind, "", parked, bstore.ConvergenceRunParked, "checks_failing"},
		{"owed, no reason", StreamBehind, "", bstore.StreamActivity{Views: 1, State: bstore.ConvergenceRunConverged},
			bstore.ConvergenceRunParked, convergence.StallNoProgress},
		{"every view failed", StreamHeld, "needs_credits", bstore.StreamActivity{Views: 2, Failed: 2, StallReason: "x"},
			bstore.ConvergenceRunFailed, "x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outcome, stall := streamOutcome(tc.state, tc.holdReason, tc.sum)
			assert.Equal(t, tc.outcome, outcome)
			assert.Equal(t, tc.stall, stall)
		})
	}
}

// streamEvents keeps the convergence.stream.changed events the bus delivers.
type streamEvents struct {
	mu  sync.Mutex
	evs []platev.Event
}

func (f *streamEvents) observe(ev platev.Event) error {
	if ev.Type != platev.EventConvergenceStreamChanged {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.evs = append(f.evs, ev)
	return nil
}

func (f *streamEvents) snapshot() []platev.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]platev.Event(nil), f.evs...)
}

// streamRequest serves one stream-state route.
func streamRequest(t *testing.T, s *Server, method, path string, params echo.PathValues, body string, h func(*echo.Context) error) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	c.SetPathValues(params)
	setCallerPermissions(c, platauth.PermAll)
	require.NoError(t, h(c))
	return rec
}

// The stream routes answer each stream's work, lease, languages and views,
// and a converge-now on a stream opens its view and announces the change.
func TestConvergenceStreamRoutes(t *testing.T) {
	s, runStore, _ := runFrameHarness(t)
	changes := &streamEvents{}
	s.EventBus.SubscribeGroup("stream-changed-test", changes.observe)
	ctx := t.Context()

	require.NoError(t, runStore.MarkWork(ctx, "proj-1", "main", []bstore.WorkMark{
		{Item: "a.json", Locale: "nb", Kind: bstore.WorkDraft},
		{Item: "b.json", Locale: "nb", Kind: bstore.WorkDraft},
	}))
	require.NoError(t, runStore.HoldWork(ctx, "proj-1", "main", "nb", []string{"a.json"}, "quota_exceeded"))
	require.NoError(t, runStore.SetStreamLanguages(ctx, "proj-1", "main", map[string]string{"nb": bstore.LanguageBehind, "de": bstore.LanguagePassed}))
	parked := &bstore.ConvergenceRun{ProjectID: "proj-1", Stream: "main", Trigger: "push", State: bstore.ConvergenceRunParked, StallReason: "quota_exceeded"}
	require.NoError(t, runStore.CreateRun(ctx, parked))

	rec := streamRequest(t, s, http.MethodGet, "/", echo.PathValues{{Name: "id", Value: "proj-1"}, {Name: "stream", Value: "main"}}, "", s.HandleGetConvergenceStream)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var main convergenceStreamView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &main))
	assert.Equal(t, StreamHeld, main.State)
	assert.Equal(t, "quota_exceeded", main.HoldReason)
	assert.Equal(t, streamWorkView{NeedsWork: 1, Unread: 1, Held: 1, HeldReasons: map[string]int{"quota_exceeded": 1}}, main.Work)
	assert.Equal(t, []streamLanguageView{{Locale: "de", State: "passed"}, {Locale: "nb", State: "behind"}}, main.Languages)
	require.NotNil(t, main.LatestRun)
	assert.Equal(t, parked.ID, main.LatestRun.ID)
	require.Len(t, main.Runs, 1)

	// A stream nothing touched is converged.
	rec = streamRequest(t, s, http.MethodGet, "/", echo.PathValues{{Name: "id", Value: "proj-1"}, {Name: "stream", Value: "feature"}}, "", s.HandleGetConvergenceStream)
	require.Equal(t, http.StatusOK, rec.Code)
	var feature convergenceStreamView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &feature))
	assert.Equal(t, StreamConverged, feature.State)
	assert.Empty(t, feature.Runs)

	// A converge-now on the branch opens its view.
	rec = streamRequest(t, s, http.MethodPost, "/", echo.PathValues{{Name: "id", Value: "proj-1"}, {Name: "stream", Value: "feature"}},
		`{"trigger":"cli"}`, s.HandleStartConvergenceStreamRun)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var started startStreamRunResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &started))
	assert.Equal(t, "feature", started.Run.Stream)
	assert.Equal(t, "running", started.Run.State)
	assert.Equal(t, StreamWorking, started.Stream.State)
	require.Eventually(t, func() bool { return len(changes.snapshot()) == 1 }, 2*time.Second, 10*time.Millisecond)
	ev := changes.snapshot()[0]
	assert.Equal(t, "feature", ev.Data["stream"])
	assert.Equal(t, started.Run.ID, ev.Data["run_id"])
	assert.Equal(t, srcWSSlug, ev.Data["workspace_slug"])

	// Joining the open view answers 200.
	rec = streamRequest(t, s, http.MethodPost, "/", echo.PathValues{{Name: "id", Value: "proj-1"}, {Name: "stream", Value: "feature"}},
		`{}`, s.HandleStartConvergenceStreamRun)
	require.Equal(t, http.StatusOK, rec.Code)

	rec = streamRequest(t, s, http.MethodGet, "/", echo.PathValues{{Name: "id", Value: "proj-1"}}, "", s.HandleListConvergenceStreams)
	require.Equal(t, http.StatusOK, rec.Code)
	var list struct {
		Streams []convergenceStreamView `json:"streams"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Streams, 2)
	assert.Equal(t, "main", list.Streams[0].Stream)
	assert.Equal(t, "feature", list.Streams[1].Stream)
	assert.Equal(t, StreamWorking, list.Streams[1].State)
}

// A quiet stream's summary carries the stream's state: work held for credits
// parks it with that reason, whatever its last view's outcome.
func TestActivitySummary_StateFromStream(t *testing.T) {
	s, runStore, frames := runFrameHarness(t)
	ctx := t.Context()
	require.NoError(t, runStore.MarkWork(ctx, "proj-1", "main", []bstore.WorkMark{
		{Item: "a.json", Locale: "fr-FR", Kind: bstore.WorkDraft},
	}))
	require.NoError(t, runStore.HoldWork(ctx, "proj-1", "main", "fr-FR", []string{"a.json"}, "needs_credits"))
	require.NoError(t, runStore.RecordActivity(ctx, "proj-1", "main", bstore.StreamActivity{
		Views: 1, RunID: "run-x", State: bstore.ConvergenceRunConverged,
	}))
	summarizeNow(s)

	ev := frames.await(t)
	assert.Equal(t, bstore.ConvergenceRunParked, ev.Data["state"])
	assert.Equal(t, "needs_credits", ev.Data["stall_reason"])
	assert.Equal(t, "run-x", ev.Data["run_id"], "the entry links to the last view")
}

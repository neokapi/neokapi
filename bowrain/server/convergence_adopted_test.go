package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// leftWhileDrafting starts a run on a first server and stops that server while
// the jobs of both items are at the AI service. The jobs end once the test
// calls answer.
func (h *outageHarness) leftWhileDrafting(projectID string) (run *bstore.ConvergenceRun, answer func()) {
	h.t.Helper()
	ctx := context.Background()
	h.s.convergence.Close(ctx) // the test brings its own servers

	var mu sync.Mutex
	at := map[string]bool{}
	drafting, reply := make(chan struct{}), make(chan struct{})
	answer = sync.OnceFunc(func() { close(reply) })
	h.t.Cleanup(answer)
	theOutageFake.onCall(func(text string) {
		mu.Lock()
		for _, word := range []string{"Alpha", "Bravo"} {
			if !at[word] && strings.Contains(text, word) {
				at[word] = true
				if len(at) == 2 {
					close(drafting)
				}
			}
		}
		mu.Unlock()
		<-reply
	})
	first := h.reconciling(nil)
	run, _, err := first.convergence.StartRun(ctx, projectID, "main", "cli", nil)
	require.NoError(h.t, err)
	select {
	case <-drafting:
	case <-time.After(30 * time.Second):
		h.t.Fatal("the jobs never reached the AI service")
	}
	first.convergence.Close(ctx)
	return run, answer
}

// awaitDrafts waits until both items of the project are translated.
func (h *outageHarness) awaitDrafts(projectID string) {
	h.t.Helper()
	require.Eventually(h.t, func() bool {
		alpha, err := h.countFrenchTargets(context.Background(), projectID, "Alpha")
		bravo, berr := h.countFrenchTargets(context.Background(), projectID, "Bravo")
		return err == nil && berr == nil && alpha+bravo == 6
	}, 30*time.Second, 25*time.Millisecond, "the jobs did not finish")
}

// events returns the events of a run in order, and the standing a client that
// followed them arrives at.
func (h *outageHarness) events(runID string) ([]convergence.Event, *convergence.Standing) {
	h.t.Helper()
	_, payloads, err := h.runs.ListEvents(h.t.Context(), runID, 0)
	require.NoError(h.t, err)
	followed := convergence.NewStanding()
	events := make([]convergence.Event, len(payloads))
	for i, payload := range payloads {
		require.NoError(h.t, json.Unmarshal(payload, &events[i]))
		followed.Observe(events[i])
	}
	return events, followed
}

// passEvents returns the starts and ends of the passes, such as "pass_start 1".
func passEvents(events []convergence.Event) (out []string) {
	for _, ev := range events {
		if ev.Type == convergence.EventPassStart || ev.Type == convergence.EventPassDone {
			out = append(out, fmt.Sprintf("%s %d", ev.Type, ev.Pass))
		}
	}
	return out
}

// activity returns what the project's one ended view recorded. A server records
// it after the end of the run and before it gives up the stream's lease.
func (h *outageHarness) activity(projectID string) bstore.StreamActivity {
	h.t.Helper()
	h.awaitSettled(projectID)
	records, err := h.runs.TakeActivity(h.t.Context(), projectID, "main", time.Now())
	require.NoError(h.t, err)
	require.Len(h.t, records, 1)
	return records[0]
}

// The jobs of a stopped server finish the work of its run. The next server
// finds nothing left to draft, and ends the run with the counts of that work,
// in the record and in the events a client follows. The drafts are the work of
// the run: they get their review tasks and are delivered.
func TestAdoptedRun_CountsTheWorkThatFinishedWithoutAServer(t *testing.T) {
	h := newOutageHarness(t)
	p := h.project("finished-alone")
	run, answer := h.leftWhileDrafting(p)
	answer()
	h.awaitDrafts(p)

	h.reconciling(nil)
	got := h.await(run.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, got.State)
	assert.Equal(t, 1, got.Passes)
	assert.Equal(t, []convergence.LocaleStanding{
		{Locale: "fr", State: convergence.LocaleShippable, Units: 6, Produced: 6, ViaAI: 6},
	}, got.Standing)

	events, followed := h.events(run.ID)
	assert.Equal(t, []string{"pass_start 1", "pass_done 1"}, passEvents(events))
	assert.Equal(t, got.Standing, followed.Locales(), "a client that followed the run has the same counts")
	assert.Equal(t, got.Passes, followed.Passes())

	did := h.activity(p)
	assert.Equal(t, map[string][]string{"fr": {"a.json", "b.json"}}, did.Drafted)
	assert.Equal(t, 6, did.ViaAI)
	assert.True(t, did.Deliver)
}

// The jobs of a stopped server still run when the next server adopts the run.
// That server waits for them and needs no pass of its own.
func TestAdoptedRun_WaitsForTheJobsThatStillRun(t *testing.T) {
	h := newOutageHarness(t)
	p := h.project("still-drafting")
	run, answer := h.leftWhileDrafting(p)

	h.reconciling(nil)
	counting := func(from int) int {
		_, payloads, err := h.runs.ListEvents(t.Context(), run.ID, from)
		require.NoError(t, err)
		return len(payloads)
	}
	left := counting(0)
	require.Eventually(t, func() bool { return counting(left) > 0 }, 30*time.Second, 25*time.Millisecond, "the next server never counted")
	answer()
	got := h.await(run.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, got.State)
	assert.Equal(t, []convergence.LocaleStanding{
		{Locale: "fr", State: convergence.LocaleShippable, Units: 6, Produced: 6, ViaAI: 6},
	}, got.Standing)

	events, _ := h.events(run.ID)
	assert.Equal(t, []string{"pass_start 1", "pass_done 1"}, passEvents(events))
	jobs, err := h.jobs.ListJobsByPushID(t.Context(), passJobs(run.ID, 1, "fr"))
	require.NoError(t, err)
	assert.Len(t, jobs, 2, "one job for each item")
	for _, word := range []string{"Alpha", "Bravo"} {
		assert.Equal(t, 1, theOutageFake.callsWith(word+" sentence number 0"), word)
	}
}

// The next server has work left to do. It ends the pass the first one left
// open and goes on with the next number, so the run has each pass once.
func TestAdoptedRun_GoesOnWithTheNextPass(t *testing.T) {
	h := newOutageHarness(t)
	p := h.project("work-left")
	run, answer := h.leftWhileDrafting(p)
	answer()
	h.awaitDrafts(p)
	require.NoError(t, h.cs.StoreItem(t.Context(), p, "main", &platstore.Item{Name: "c.json", Format: "json", ItemType: "file"}))
	require.NoError(t, h.cs.StoreBlocksForItem(t.Context(), p, "main", "c.json", []*model.Block{
		model.NewBlock("Charlie.0", "Charlie sentence number 0"),
		model.NewBlock("Charlie.1", "Charlie sentence number 1"),
	}))

	h.reconciling(nil)
	got := h.await(run.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, got.State)
	assert.Equal(t, 2, got.Passes)
	assert.Equal(t, []convergence.LocaleStanding{
		{Locale: "fr", State: convergence.LocaleShippable, Units: 8, Produced: 8, ViaAI: 8},
	}, got.Standing)

	events, followed := h.events(run.ID)
	assert.Equal(t, []string{"pass_start 1", "pass_done 1", "pass_start 2", "pass_done 2"}, passEvents(events))
	assert.Equal(t, got.Standing, followed.Locales(), "a client that followed the run has the same counts")
	assert.Equal(t, map[string][]string{"fr": {"a.json", "b.json", "c.json"}}, h.activity(p).Drafted)
}

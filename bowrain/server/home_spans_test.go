package server

import (
	"net/http"
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	coreobserve "github.com/neokapi/neokapi/core/observe"
)

// homeSteps are the steps of the two requests a visit of Home waits for. A
// trace leaves the workspace, so a step is one of these fixed names and what it
// carries is a count.
var homeSteps = map[string][]string{
	"review.queue": {
		"review queue: find projects", "review queue: list sections",
		"review queue: read changes", "review queue: read questions", "review queue: read proposed terms",
		"review queue: count change", "review queue: count suggestion", "review queue: count conflict",
		"review queue: count source", "review queue: count translation",
		"review queue: read change", "review queue: read suggestion", "review queue: read conflict",
		"review queue: read source", "review queue: read translation",
	},
	"ship.stats": {
		"ship stats: compare kept counts", "ship stats: count texts", "ship stats: read rules", "ship stats: derive states",
		"ship stats: grade decisions", "ship stats: tally verdicts", "ship stats: judge",
	},
}

// stepsOf are the names of the recorded steps of op, each once, after a check
// that they hold no more than a trace may.
func (r *spanRecorder) stepsOf(t *testing.T, op string) []string {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, sp := range r.spans {
		if sp.op != op {
			continue
		}
		assert.Contains(t, homeSteps[op], sp.name)
		assert.True(t, sp.ended, "%s is ended", sp.name)
		for k, v := range sp.attrs {
			assert.Regexp(t, `^[0-9]+$`, v, "%s of %s is a count", k, sp.name)
		}
		if !slices.Contains(out, sp.name) {
			out = append(out, sp.name)
		}
	}
	return out
}

func recordSpans(t *testing.T) *spanRecorder {
	t.Helper()
	rec := &spanRecorder{}
	coreobserve.Register(rec)
	t.Cleanup(func() { coreobserve.Register(nil) })
	return rec
}

func TestReviewQueue_IsTracedByStep(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	open, err := w.srv.KnowledgeStore.ListOpenChanges(t.Context(), w.wsID)
	require.NoError(t, err)
	require.NotEmpty(t, open)

	t.Run("the counts alone", func(t *testing.T) {
		rec := recordSpans(t)
		q := w.read(t, w.owner(), "?limit=0")
		reads := []string{"review queue: read change", "review queue: read suggestion", "review queue: read conflict", "review queue: read source", "review queue: read translation"}
		assert.ElementsMatch(t, slices.DeleteFunc(slices.Clone(homeSteps["review.queue"]), func(s string) bool { return slices.Contains(reads, s) }),
			rec.stepsOf(t, "review.queue"))
		assert.Equal(t, "2", rec.byName("review queue: find projects")[0].attrs["projects"])
		assert.Equal(t, strconv.Itoa(len(open)), rec.byName("review queue: read changes")[0].attrs["changes"])
		assert.Len(t, rec.byName("review queue: read changes"), 1, "the changes are read once for a request")
		assert.Len(t, rec.byName("review queue: read proposed terms"), 1, "the proposed terms are read once for a request")
		questions := rec.byName("review queue: read questions")
		require.Len(t, questions, 2, "one for each project")
		assert.Equal(t, "review queue: count suggestion", questions[0].parent)
		assert.Len(t, rec.byName("review queue: count translation"), 2, "one for each project")
		assert.Positive(t, waiting(q)[queueTranslation])
	})

	t.Run("a page", func(t *testing.T) {
		rec := recordSpans(t)
		q := w.read(t, w.owner(), "")
		assert.ElementsMatch(t, homeSteps["review.queue"], rec.stepsOf(t, "review.queue"))
		assert.NotEmpty(t, ofKind(q, queueConflict))
		assert.Equal(t, "1", rec.byName("review queue: read conflict")[0].attrs["entries"])
	})
}

func TestDashboard_IsTracedByStep(t *testing.T) {
	db := pgtest.NewTestDB(t)
	w := newReviewQueueWorkspaceOn(t, db)
	w.srv.wsStores.pgDB = db // the terms have a revision there, so the counts are kept
	read := func() {
		rec := w.do(t, http.MethodGet, "/api/v1/policy/"+w.alpha+"/dashboard/main?limit=1", w.owner(), "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	rec := recordSpans(t)
	read()
	assert.ElementsMatch(t, homeSteps["ship.stats"], rec.stepsOf(t, "ship.stats"))
	assert.Equal(t, "0", rec.byName("ship stats: compare kept counts")[0].attrs["kept"])
	assert.NotEqual(t, "0", rec.byName("ship stats: count texts")[0].attrs["texts"])
	assert.NotEqual(t, "0", rec.byName("ship stats: judge")[0].attrs["judged"])
	assert.Equal(t, "ship stats: derive states", rec.byName("ship stats: grade decisions")[0].parent)

	kept := recordSpans(t)
	read()
	assert.Equal(t, []string{"ship stats: compare kept counts"}, kept.stepsOf(t, "ship.stats"), "kept counts take none of the other steps")
	assert.Equal(t, "1", kept.byName("ship stats: compare kept counts")[0].attrs["kept"])
}

package event

import (
	"testing"

	"github.com/stretchr/testify/assert"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// A stream's convergence summary is the loop's own headline in the feed. It
// takes both a recorder case for convergence.activity.summarized and a
// workspace on the event: the reconciler's summary names only the project, so
// a mapped event with no workspace lands under none.

func TestMapEventToActivity_ConvergenceActivitySummarized(t *testing.T) {
	r := &ActivityRecorder{}
	a := r.mapEventToActivity(platev.Event{
		Type:      platev.EventConvergenceActivitySummarized,
		ProjectID: "proj-1",
		Data: map[string]string{
			"workspace_slug": "acme",
			"workspace_id":   "ws-1",
			"run_id":         "run-7",
			"views":          "1",
			"state":          "converged",
			"passes":         "2",
			"locales":        "fr,de,ja",
			"locales_count":  "3",
			"produced_count": "128",
		},
	})
	if assert.NotNil(t, a, "a completed run must reach the feed") {
		assert.Equal(t, "ws-1", a.WorkspaceID)
		assert.Equal(t, bstore.ActivityFlowCompleted, a.Type)
		assert.Equal(t, "run", a.EntityType)
		assert.Equal(t, "run-7", a.EntityID)
		assert.Equal(t, "drafted 128 translations in 3 languages", a.Summary)
		assert.Equal(t, "system", a.ActorID, "a run has no human actor")
		// The locale list rides the data for drill-down; the summary counts it.
		assert.Equal(t, "fr,de,ja", a.Data["locales"])
		assert.NotContains(t, a.Summary, "fr,de,ja")
	}
}

// The workspace id is the fallback the recorder already applies, so a run whose
// slug could not be resolved still lands somewhere rather than nowhere.
func TestMapEventToActivity_ConvergenceRunFallsBackToWorkspaceID(t *testing.T) {
	r := &ActivityRecorder{}
	a := r.mapEventToActivity(platev.Event{
		Type:      platev.EventConvergenceActivitySummarized,
		ProjectID: "proj-1",
		Data: map[string]string{
			"workspace_id": "ws-1",
			"views":        "1",
			"run_id":       "run-8",
			"state":        "converged",
		},
	})
	if assert.NotNil(t, a) {
		assert.Equal(t, "ws-1", a.WorkspaceID)
	}
}

// A failed run is the entry most worth scanning for, so it maps too — as a
// failure, not as a completion.
func TestMapEventToActivity_ConvergenceRunFailed(t *testing.T) {
	r := &ActivityRecorder{}
	a := r.mapEventToActivity(platev.Event{
		Type:      platev.EventConvergenceActivitySummarized,
		ProjectID: "proj-1",
		Data: map[string]string{
			"workspace_slug": "acme",
			"views":          "1",
			"run_id":         "run-9",
			"state":          "failed",
		},
	})
	if assert.NotNil(t, a) {
		assert.Equal(t, bstore.ActivityFlowFailed, a.Type)
		assert.Equal(t, "could not finish a run", a.Summary)
	}
}

// A summary of no run, which carries only a delivery owed, files nothing.
func TestMapEventToActivity_ConvergenceSummaryOfNoRun(t *testing.T) {
	r := &ActivityRecorder{}
	a := r.mapEventToActivity(platev.Event{
		Type:      platev.EventConvergenceActivitySummarized,
		ProjectID: "proj-1",
		Data:      map[string]string{"workspace_slug": "acme", "views": "0", "deliver": "true"},
	})
	assert.Nil(t, a)
}

func TestConvergenceRunSummary(t *testing.T) {
	cases := []struct {
		name string
		data map[string]string
		want string
	}{
		{
			name: "converged with work done",
			data: map[string]string{"state": "converged", "locales_count": "3", "produced_count": "128"},
			want: "drafted 128 translations in 3 languages",
		},
		{
			name: "singular language and translation",
			data: map[string]string{"state": "converged", "locales_count": "1", "produced_count": "1"},
			want: "drafted 1 translation in 1 language",
		},
		{
			name: "converged with nothing new to produce",
			data: map[string]string{"state": "converged", "locales_count": "2", "produced_count": "0"},
			want: "had nothing to draft",
		},
		{
			name: "parked names the reason it stopped",
			data: map[string]string{"state": "parked", "stall_reason": "needs_credits", "locales_count": "2", "produced_count": "4"},
			want: "stopped because the workspace is out of AI credits",
		},
		{
			name: "held on source before any locale was worked",
			data: map[string]string{"state": "parked", "stall_reason": "source_not_ready"},
			want: "is waiting for the source text to be reviewed",
		},
		{
			name: "parked for review says what waits",
			data: map[string]string{"state": "parked", "stall_reason": "no_progress", "locales_count": "2", "produced_count": "4"},
			want: "drafted 4 translations in 2 languages for review",
		},
		{
			name: "parked with nothing drafted still waits for review",
			data: map[string]string{"state": "parked"},
			want: "has translations waiting for review",
		},
		{
			name: "one draft that fails",
			data: map[string]string{"state": "parked", "stall_reason": "checks_failing", "locales_count": "1", "produced_count": "1"},
			want: "drafted 1 translation in 1 language, and it fails a check",
		},
		{
			name: "drafts of which some fail",
			data: map[string]string{"state": "parked", "stall_reason": "checks_failing", "locales_count": "1", "produced_count": "3"},
			want: "drafted 3 translations in 1 language, and some fail a check",
		},
		{
			name: "all drafted except the files of a first import",
			data: map[string]string{"state": "parked", "stall_reason": "first_import", "locales_count": "2", "produced_count": "4"},
			want: "drafted 4 translations in 2 languages",
		},
		{
			name: "nothing to draft but the files of a first import",
			data: map[string]string{"state": "parked", "stall_reason": "first_import"},
			want: "left out the files of the first import",
		},
		{
			name: "a reason the feed has no words for",
			data: map[string]string{"state": "parked", "stall_reason": "something_new"},
			want: "stopped before finishing",
		},
		{
			name: "canceled",
			data: map[string]string{"state": "canceled", "produced_count": "3"},
			want: "canceled a run",
		},
		{
			name: "large counts are grouped, never enumerated",
			data: map[string]string{"state": "converged", "locales_count": "12", "produced_count": "20345"},
			want: "drafted 20,345 translations in 12 languages",
		},
		{
			name: "a quiet period of several runs counts them",
			data: map[string]string{"state": "converged", "views": "3", "locales_count": "1", "produced_count": "9"},
			want: "drafted 9 translations in 1 language, over 3 runs",
		},
		{
			name: "an event with no state still reads as an outcome",
			data: map[string]string{},
			want: "had nothing to draft",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, convergenceRunSummary(tc.data))
		})
	}
}

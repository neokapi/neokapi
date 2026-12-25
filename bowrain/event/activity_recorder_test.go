package event

import (
	"testing"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestActivityStore(t *testing.T) *bstore.ActivityStore {
	t.Helper()
	db := pgtest.NewTestDB(t)
	_, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	return bstore.NewActivityStore(db.DB)
}

// These tests read the store after recorder.Close rather than polling it
// against a deadline. Close unsubscribes, and the channel bus returns from
// Unsubscribe only once the handler has finished every event already delivered,
// so the read sees each published event handled however slowly the handler
// ran.

func TestActivityRecorder_MapsEvents(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	store := newTestActivityStore(t)
	recorder := NewActivityRecorder(store, bus)

	bus.Publish(platev.Event{
		Type:      platev.EventProjectCreated,
		ProjectID: "proj-1",
		Actor:     "user-1",
		Data: map[string]string{
			"actor_name":   "Alice",
			"name":         "Test Project",
			"workspace_id": "ws-1",
		},
	})
	recorder.Close()

	result, err := store.List(t.Context(), bstore.ActivityQuery{WorkspaceID: "ws-1"})
	require.NoError(t, err)
	require.Len(t, result.Activities, 1)

	a := result.Activities[0]
	assert.Equal(t, bstore.ActivityProjectCreated, a.Type)
	assert.Equal(t, "user-1", a.ActorID)
	assert.Equal(t, "Alice", a.ActorName)
	assert.Contains(t, a.Summary, "Test Project")
}

func TestActivityRecorder_SkipsUnmappedEvents(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	store := newTestActivityStore(t)
	recorder := NewActivityRecorder(store, bus)

	// Publish an event type that is not mapped.
	bus.Publish(platev.Event{
		Type:      platev.EventBlockCreated,
		ProjectID: "proj-1",
		Data:      map[string]string{"workspace_id": "ws-1"},
	})
	recorder.Close()

	result, err := store.List(t.Context(), bstore.ActivityQuery{WorkspaceID: "ws-1"})
	require.NoError(t, err)
	assert.Empty(t, result.Activities)
}

func TestActivityRecorder_MultipleEventTypes(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	store := newTestActivityStore(t)
	recorder := NewActivityRecorder(store, bus)

	events := []platev.Event{
		{Type: platev.EventStreamCreated, ProjectID: "proj-1", Data: map[string]string{"workspace_id": "ws-1", "stream": "feature/x"}},
		{Type: platev.EventFlowCompleted, ProjectID: "proj-1", Data: map[string]string{"workspace_id": "ws-1"}},
		{Type: platev.EventQualityGateFail, ProjectID: "proj-1", Data: map[string]string{"workspace_id": "ws-1"}},
	}
	for _, ev := range events {
		bus.Publish(ev)
	}
	recorder.Close()

	result, err := store.List(t.Context(), bstore.ActivityQuery{WorkspaceID: "ws-1"})
	require.NoError(t, err)
	assert.Len(t, result.Activities, 3)
}

func TestActivityRecorder_Close(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	store := newTestActivityStore(t)
	recorder := NewActivityRecorder(store, bus)
	recorder.Close()

	// Publishing after close should not cause a panic or create activities.
	// Unsubscribe removed the subscriber before returning, so the bus has
	// nobody to deliver this event to.
	bus.Publish(platev.Event{
		Type: platev.EventProjectCreated,
		Data: map[string]string{"workspace_id": "ws-1"},
	})

	result, err := store.List(t.Context(), bstore.ActivityQuery{WorkspaceID: "ws-1"})
	require.NoError(t, err)
	assert.Empty(t, result.Activities)
}

// A quality gate event files a feed entry that says what was found in the
// language it moved for, so a reader sees what changed without opening the dashboard.
func TestActivityRecorder_QualityGateEventsSayWhatWasFound(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	store := newTestActivityStore(t)
	recorder := NewActivityRecorder(store, bus)

	data := func() map[string]string {
		return map[string]string{
			"workspace_id": "ws-1", "stream": "main", "locale": "nb",
			"gate_name": "translated", "actual": "1", "required": "2", "not_checked": "false",
		}
	}
	bus.Publish(platev.Event{ID: "gate-fail", Type: platev.EventQualityGateFail, ProjectID: "proj-1", Data: data()})
	bus.Publish(platev.Event{ID: "gate-pass", Type: platev.EventQualityGatePass, ProjectID: "proj-1", Data: data()})
	recorder.Close()

	result, err := store.List(t.Context(), bstore.ActivityQuery{WorkspaceID: "ws-1"})
	require.NoError(t, err)
	summaries := map[bstore.ActivityType]string{}
	for _, a := range result.Activities {
		summaries[a.Type] = a.Summary
	}
	assert.Equal(t, "found 1 of 2 blocks translated into Norwegian Bokmål", summaries[bstore.ActivityGateFailed])
	assert.Equal(t, "found all content translated into Norwegian Bokmål", summaries[bstore.ActivityGatePassed])
}

func TestQualityGateSummary(t *testing.T) {
	met := map[string]string{
		"translated": "found all content translated into French",
		"checks":     "found no French translation that fails a check",
		"terms":      "found every French translation checked for its terms",
		"stale":      "found no French decision on source text that has changed",
		"rejected":   "found no rejected French translation",
		"other":      "found the other gate met for French",
	}
	for gate, want := range met {
		assert.Equal(t, want, qualityGateSummary(map[string]string{"gate_name": gate, "locale": "fr"}, true))
	}

	for _, tc := range []struct{ gate, actual, required, notChecked, want string }{
		{"translated", "3", "1200", "false", "found 3 of 1,200 blocks translated into French"},
		{"translated", "0", "1", "false", "found 0 of 1 block translated into French"},
		{"translated", "0", "0", "true", "found nothing to translate into French"},
		{"checks", "1", "0", "false", "found 1 French translation that fails a check"},
		{"checks", "2", "0", "false", "found 2 French translations that fail a check"},
		{"terms", "4", "0", "true", "found 4 French translations whose terms are not checked"},
		{"stale", "1", "0", "false", "found 1 French decision on source text that has changed"},
		{"rejected", "2", "0", "false", "found 2 rejected French translations"},
		{"other", "2", "0", "false", "found the other gate not met for French"},
	} {
		assert.Equal(t, tc.want, qualityGateSummary(map[string]string{
			"gate_name": tc.gate, "locale": "fr", "actual": tc.actual, "required": tc.required, "not_checked": tc.notChecked,
		}, false))
	}

	assert.Equal(t, "found a quality gate met", qualityGateSummary(nil, true))
	assert.Equal(t, "found a quality gate not met", qualityGateSummary(map[string]string{"gate_name": "checks"}, false))
}

// A failed job names what it was for by its kind. The item of every kind but a
// translation is a marker, which the line never shows.
func TestFlowFailedSummary(t *testing.T) {
	for _, tc := range []struct {
		data map[string]string
		want string
	}{
		{map[string]string{"job_kind": "translation", "item": "docs/billing.md", "target_locale": "fr", "error": "timeout"}, "could not translate docs/billing.md into French: timeout"},
		{map[string]string{"job_kind": "sync", "item": "__sync_push__", "error": "disk full"}, "could not finish a push: disk full"},
		{map[string]string{"job_kind": "ingest", "item": "__forge_ingest__"}, "could not read a repository"},
		{map[string]string{"job_kind": "project-check"}, "could not finish the checks of a project"},
		{map[string]string{"job_kind": "model-sweep"}, "could not finish a model evaluation"},
		{map[string]string{}, "could not finish a background job"},
	} {
		assert.Equal(t, tc.want, flowFailedSummary(tc.data))
	}
}

// A line about one language names the language, and a count has its own form.
func TestActivityRecorder_LinesNameTheLanguage(t *testing.T) {
	for _, tc := range []struct {
		event platev.EventType
		data  map[string]string
		want  string
	}{
		{platev.EventWorkTriedAgain, map[string]string{"reopened_count": "1", "locale": "fr"}, "sent 1 file that needed a person back to drafting in French"},
		{platev.EventWorkTriedAgain, map[string]string{"reopened_count": "3"}, "sent 3 files that needed a person back to drafting"},
		{platev.EventWorkRechecked, map[string]string{"locale": "fr"}, "asked for the French translations to be checked again"},
		{platev.EventWorkOlderPromptDecided, map[string]string{"decision": "retranslate", "count": "1"}, "asked for 1 AI translation made with an older prompt to be translated again"},
		{platev.EventWorkOlderPromptDecided, map[string]string{"decision": "keep", "count": "4"}, "kept 4 AI translations made with an older prompt"},
		{platev.EventReviewDecided, map[string]string{"locale": "nb", "decision": "approved"}, "reviewed translations in Norwegian Bokmål"},
		{platev.EventReviewDecided, map[string]string{"locale": "qps", "decision": "approved"}, "reviewed translations in a test language"},
		{platev.EventWorkRechecked, map[string]string{"locale": "qps"}, "asked for the Test language translations to be checked again"},
	} {
		a := (&ActivityRecorder{}).mapEventToActivity(platev.Event{Type: tc.event, Data: tc.data})
		if assert.NotNil(t, a) {
			assert.Equal(t, tc.want, a.Summary)
		}
	}
}

// A push that changed no content and sent source approvals for review files a
// push entry that carries only the count it sent.
func TestActivityRecorder_APushSentForReviewIsAPushEntry(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	store := newTestActivityStore(t)
	recorder := NewActivityRecorder(store, bus)

	bus.Publish(platev.Event{
		Type:      platev.EventPushSentForReview,
		ProjectID: "proj-1",
		Actor:     "user-1",
		Data: map[string]string{
			"stream":          "main",
			"push_id":         "push-1",
			"workspace_id":    "ws-1",
			"source_proposed": "2",
		},
	})
	recorder.Close()

	result, err := store.List(t.Context(), bstore.ActivityQuery{
		WorkspaceID: "ws-1", Kinds: []bstore.FeedKind{bstore.FeedKindPush},
	})
	require.NoError(t, err)
	require.Len(t, result.Activities, 1)
	a := result.Activities[0]
	assert.Equal(t, bstore.ActivityItemPushed, a.Type)
	assert.Equal(t, "push-1", a.EntityID)
	assert.Equal(t, "main", a.Stream)
	assert.Equal(t, map[string]int{"source_proposed": 2}, a.Counts)
	assert.Equal(t, "sent 2 source approvals for review", a.Summary)
}

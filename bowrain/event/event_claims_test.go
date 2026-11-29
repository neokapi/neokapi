package event

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
)

// The tests below deliver one event twice to a consumer, as the Redis bus does
// when an acknowledgement is lost or a consumer exits mid-handler, and count
// what the consumer did.

func newClaimsDB(t *testing.T) (*bstore.EventClaimStore, *bstore.NotificationStore) {
	t.Helper()
	db := pgtest.NewTestDB(t)
	_, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	return bstore.NewEventClaimStore(db.DB), bstore.NewNotificationStore(db.DB)
}

// A redelivered push.completed runs an automation's actions once.
func TestAutomationEngine_RedeliveryRunsActionsOnce(t *testing.T) {
	claims, _ := newClaimsDB(t)
	bus := NewChannelEventBus()
	t.Cleanup(bus.Close)

	var runs atomic.Int32
	engine := NewAutomationEngine(bus, func(AutomationAction, platev.Event) error {
		runs.Add(1)
		return nil
	})
	t.Cleanup(engine.Close)
	engine.SetEventClaims(claims)
	engine.AddRule(AutomationRule{
		ID: "rule-1", Name: "hook", EventType: platev.EventPushCompleted,
		Actions: []AutomationAction{{Type: "notify"}, {Type: "run_flow"}},
	})

	ev := platev.Event{ID: "evt-push-1", Type: platev.EventPushCompleted, ProjectID: "proj-1"}
	require.NoError(t, engine.handleEvent(ev))
	require.NoError(t, engine.handleEvent(ev))
	assert.Equal(t, int32(2), runs.Load(), "each of the rule's two actions runs once")

	_, prior, err := claims.Claim(t.Context(), AutomationConsumer, ev.ID)
	require.NoError(t, err)
	require.NotNil(t, prior)
	assert.True(t, prior.Settled, "the claim records that the actions ran")

	// An event no rule matches is not claimed: most events match nothing.
	other := platev.Event{ID: "evt-other", Type: platev.EventBlockUpdated, ProjectID: "proj-1"}
	require.NoError(t, engine.handleEvent(other))
	taken, _, err := claims.Claim(t.Context(), AutomationConsumer, other.ID)
	require.NoError(t, err)
	assert.True(t, taken, "no claim row was written for an event that matched no rule")
}

// A redelivered event is exported to the SIEM once.
func TestSIEMExporter_RedeliveryExportsOnce(t *testing.T) {
	claims, _ := newClaimsDB(t)
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		posts.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)

	bus := NewChannelEventBus()
	t.Cleanup(bus.Close)
	exp := NewSIEMExporter(bus, &HTTPSink{URL: srv.URL}, claims)
	t.Cleanup(exp.Close)

	ev := platev.Event{ID: "evt-audit-1", Type: platev.EventPushCompleted, ProjectID: "proj-1"}
	require.NoError(t, exp.enqueue(ev))
	require.Eventually(t, func() bool {
		_, prior, err := claims.Claim(context.Background(), SIEMConsumer, ev.ID)
		return err == nil && prior != nil && prior.Settled
	}, 5*time.Second, 10*time.Millisecond, "the export settles its claim")

	require.NoError(t, exp.enqueue(ev), "a redelivery is acknowledged")
	assert.Equal(t, int32(1), posts.Load(), "the sink received the event once")
}

// A push.completed redelivered after its summary went out publishes no second
// push.automations.completed.
func TestPushCompletionTracker_RedeliveryPublishesOnce(t *testing.T) {
	claims, _ := newClaimsDB(t)
	bus := NewChannelEventBus()
	t.Cleanup(bus.Close)

	jstore := &stubJobStore{jobs: map[string][]*jobs.TranslationJob{
		"push-1": {{ID: "j1", Status: jobs.StatusCompleted}},
	}}
	estore := &stubExtractionStore{jobs: map[string][]*jobs.ExtractionJob{}}
	tracker := NewPushCompletionTracker(bus, jstore, estore, nil,
		WithPollInterval(20*time.Millisecond), WithEventClaims(claims))
	t.Cleanup(tracker.Close)

	collector := &eventCollector{}
	bus.Subscribe(platev.EventPushAutomationsCompleted, collector.handler)

	ev := platev.Event{
		ID: "evt-push-1", Type: platev.EventPushCompleted, ProjectID: "proj-1",
		Data: map[string]string{"push_id": "push-1"},
	}
	idle := func() bool {
		tracker.mu.Lock()
		defer tracker.mu.Unlock()
		return len(tracker.pending) == 0
	}

	require.NoError(t, tracker.handlePush(ev))
	require.Eventually(t, func() bool { return collector.len() == 1 && idle() }, 5*time.Second, 10*time.Millisecond)

	require.NoError(t, tracker.handlePush(ev), "the redelivery registers the push again")
	require.Eventually(t, idle, 5*time.Second, 10*time.Millisecond, "and the tracker lets it go")
	assert.Equal(t, 1, collector.len(), "the summary went out once")
}

// A milestone reaches each member once: across a redelivery, and across a
// restart, which empties the tracker's in-memory set.
func TestProgressTracker_MilestoneOncePerMember(t *testing.T) {
	_, notifStore := newClaimsDB(t)
	bus := NewChannelEventBus()
	t.Cleanup(bus.Close)

	cs := &mockContentStore{
		project: &store.Project{
			ID: "proj-1", Name: "Proj", TargetLanguages: []model.LocaleID{"fr-FR"}, DefaultStream: "main",
		},
		blockStats: []store.BlockStatRow{
			{ItemName: "f", Translatable: true, TargetLocales: []string{"fr-FR"}},
		},
	}
	sender := &mockSender{}
	targets := func(context.Context, string, string) ([]string, error) { return []string{"user-1"}, nil }
	dispatcher := NewNotificationDispatcher(bus, notifStore, nil, sender, targets)
	t.Cleanup(dispatcher.Close)

	ev := platev.Event{ID: "evt-push-1", Type: platev.EventPushCompleted, ProjectID: "proj-1"}
	first := NewProgressTracker(cs, dispatcher, bus)
	require.NoError(t, first.handleEvent(ev))
	require.NoError(t, first.handleEvent(ev))
	first.Close()

	restarted := NewProgressTracker(cs, dispatcher, bus)
	t.Cleanup(restarted.Close)
	require.NoError(t, restarted.handleEvent(ev))

	rows, err := notifStore.List(t.Context(), "user-1", 50, false)
	require.NoError(t, err)
	assert.Len(t, rows, len(milestones), "one row per milestone")
	assert.Equal(t, len(milestones), sender.count(), "one push per milestone")
}

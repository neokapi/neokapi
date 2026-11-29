package event

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/observe"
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

// The sweeper reports a stopped act and a failed one once each, as a warning
// and in bowrain_event_claims_reported_total.
func TestEventClaimSweeper_ReportsStoppedAndFailedOnce(t *testing.T) {
	claims, _ := newClaimsDB(t)
	ctx := t.Context()
	stopped := platev.Event{ID: "evt-sweep-stopped"}
	failed := platev.Event{ID: "evt-sweep-failed"}
	ok, err := ClaimEvent(ctx, claims, "sweep-test", stopped)
	require.NoError(t, err)
	require.True(t, ok)
	_, err = ActOnce(ctx, claims, "sweep-test", failed, func() error { return errors.New("run start failed") })
	require.NoError(t, err)

	stoppedCount := func() float64 {
		return testutil.ToFloat64(observe.EventClaimsReportedTotal.WithLabelValues("sweep-test", "stopped"))
	}
	failedCount := func() float64 {
		return testutil.ToFloat64(observe.EventClaimsReportedTotal.WithLabelValues("sweep-test", "failed"))
	}
	beforeStopped, beforeFailed := stoppedCount(), failedCount()

	// stale of zero: the unsettled claim is already past its window.
	w := &EventClaimSweeper{store: claims, maxAge: 24 * time.Hour, stale: 0}
	w.Sweep(ctx)
	assert.Equal(t, beforeStopped+1, stoppedCount())
	assert.Equal(t, beforeFailed+1, failedCount())

	w.Sweep(ctx)
	assert.Equal(t, beforeStopped+1, stoppedCount(), "a claim is reported once")
	assert.Equal(t, beforeFailed+1, failedCount(), "a claim is reported once")
}

// The sweeper's warning carries a failed act's error class and no part of its
// text, which can hold a credential; the claim's row keeps the full text.
func TestEventClaimSweeper_LogsNoErrorText(t *testing.T) {
	claims, _ := newClaimsDB(t)
	ctx := t.Context()
	actErr := errors.New("connector conn1: git push: unable to access " +
		"'https://x-access-token:ghs_s3cretInstallationToken@github.com/acme/site.git/' sk-live-12345 eyJhbGciOi.payload.sig")
	ev := platev.Event{ID: "evt-sweep-redact"}
	_, err := ActOnce(ctx, claims, "redact-test", ev, func() error { return ClassError("forge_delivery", actErr) })
	require.NoError(t, err)

	var buf syncBuffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	w := &EventClaimSweeper{store: claims, maxAge: 24 * time.Hour, stale: time.Hour}
	w.Sweep(ctx)

	var line string
	for l := range strings.SplitSeq(buf.String(), "\n") {
		if strings.Contains(l, "evt-sweep-redact") {
			line = l
		}
	}
	require.NotEmpty(t, line, "the failed act is reported")
	assert.Contains(t, line, "error_class=forge_delivery")
	assert.Contains(t, line, "full error in event_claims")
	for word := range strings.FieldsSeq(actErr.Error()) {
		assert.NotContains(t, line, word, "no part of the error text reaches the log")
	}

	_, prior, err := claims.Claim(ctx, "redact-test", ev.ID)
	require.NoError(t, err)
	require.NotNil(t, prior)
	assert.Equal(t, actErr.Error(), prior.Error, "the row keeps the full text")
	assert.Equal(t, "forge_delivery", prior.ErrorClass)
}

func TestErrorClass(t *testing.T) {
	assert.Empty(t, ErrorClass(nil))
	require.NoError(t, ClassError("start_run", nil))
	assert.Equal(t, "unclassified", ErrorClass(errors.New("boom")))
	wrapped := fmt.Errorf("outer: %w", ClassError("start_run", errors.New("boom")))
	assert.Equal(t, "start_run", ErrorClass(wrapped))
	assert.Equal(t, "outer: boom", wrapped.Error(), "the class adds nothing to the text")
}

// A failed SIEM export logs the error class, the status and the sink's scheme
// and host, and nothing of a URL that carries credentials.
func TestSIEMExporter_ExportFailureLogsNoURL(t *testing.T) {
	claims, _ := newClaimsDB(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)
	const user, pass, pathToken = "siemuser", "s3cretPass", "tok-path-9f8e7d6c"
	sinkURL := strings.Replace(srv.URL, "http://", "http://"+user+":"+pass+"@", 1) + "/ingest/" + pathToken + "?key=qk-123"

	// A refused connection: the Go client's error embeds the full URL.
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := strings.Replace(closed.URL, "http://", "http://"+user+":"+pass+"@", 1) + "/ingest/" + pathToken
	closed.Close()

	var buf syncBuffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	for i, u := range []string{sinkURL, closedURL} {
		bus := NewChannelEventBus()
		exp := NewSIEMExporter(bus, &HTTPSink{URL: u}, claims)
		ev := platev.Event{ID: fmt.Sprintf("evt-siem-fail-%d", i), Type: platev.EventPushCompleted}
		require.NoError(t, exp.enqueue(ev))
		require.Eventually(t, func() bool {
			_, prior, err := claims.Claim(context.Background(), SIEMConsumer, ev.ID)
			return err == nil && prior != nil && prior.Settled
		}, 15*time.Second, 10*time.Millisecond)
		exp.Close()
		bus.Close()
	}

	logged := buf.String()
	require.Contains(t, logged, "evt-siem-fail-0")
	require.Contains(t, logged, "evt-siem-fail-1")
	assert.Contains(t, logged, "error_class=siem_export")
	assert.Contains(t, logged, "status=403", "the sink's answer is named")
	for _, secret := range []string{user, pass, pathToken, "qk-123", "/ingest/"} {
		assert.NotContains(t, logged, secret)
	}
}

package event

import (
	"context"
	"log/slog"
	"sync"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// PushTrackerConsumer is the consumer group, and the claim consumer name, of
// the push completion tracker.
const PushTrackerConsumer = "push-tracker"

// PushCompletionTracker monitors automation jobs triggered by pushes and
// emits EventPushAutomationsCompleted when all jobs for a push_id finish.
//
// With claims, it emits once per push.completed event: a redelivered event
// registers the push again, and the claim taken when the summary is published
// keeps the second registration from publishing it again.
type PushCompletionTracker struct {
	bus          platev.EventBus
	jobStore     jobs.JobStore
	extractStore jobs.ExtractionJobStore
	contentStore platstore.ContentStore
	runStore     *bstore.AutomationRunStore // optional; enables DB-based push discovery for multi-instance
	claims       EventClaims
	sub          *platev.Subscription

	mu      sync.Mutex
	pending map[string]*pendingPush

	pollInterval time.Duration
	timeout      time.Duration
	done         chan struct{}
}

type pendingPush struct {
	// eventID is the id of the push.completed event that registered the push,
	// the key the summary is claimed under. Empty for a push read from the
	// database, which has no event.
	eventID      string
	projectID    string
	items        string
	wsSlug       string
	actor        string
	registeredAt time.Time
}

// PushTrackerOption configures a PushCompletionTracker.
type PushTrackerOption func(*PushCompletionTracker)

// WithPollInterval sets the poll interval (default 5s).
func WithPollInterval(d time.Duration) PushTrackerOption {
	return func(t *PushCompletionTracker) { t.pollInterval = d }
}

// WithEventClaims makes the tracker publish one summary per push.completed
// event however often the bus delivers it.
func WithEventClaims(c EventClaims) PushTrackerOption {
	return func(t *PushCompletionTracker) { t.claims = c }
}

// NewPushCompletionTracker creates a tracker that subscribes to push events
// and monitors job completion.
func NewPushCompletionTracker(
	bus platev.EventBus,
	jobStore jobs.JobStore,
	extractStore jobs.ExtractionJobStore,
	contentStore platstore.ContentStore,
	opts ...PushTrackerOption,
) *PushCompletionTracker {
	t := &PushCompletionTracker{
		bus:          bus,
		jobStore:     jobStore,
		extractStore: extractStore,
		contentStore: contentStore,
		pending:      make(map[string]*pendingPush),
		pollInterval: 5 * time.Second,
		timeout:      30 * time.Minute,
		done:         make(chan struct{}),
	}
	for _, opt := range opts {
		opt(t)
	}
	t.sub = bus.SubscribeGroup("push-tracker", t.handlePush)
	go t.pollLoop()
	return t
}

// SetRunStore enables DB-based push discovery for multi-instance deployments.
func (t *PushCompletionTracker) SetRunStore(store *bstore.AutomationRunStore) {
	t.runStore = store
}

// Close stops the tracker and unsubscribes from the event bus.
func (t *PushCompletionTracker) Close() {
	close(t.done)
	if t.sub != nil {
		t.bus.Unsubscribe(t.sub)
	}
}

// handlePush registers a push for completion tracking. It always acknowledges:
// registration is keyed on the push id and cannot fail, and an instance that
// misses the event picks the push up from the database on its next poll
// (ingestFromDB), which is also how a push that arrived on another instance is
// discovered.
func (t *PushCompletionTracker) handlePush(ev platev.Event) error {
	if ev.Type != platev.EventPushCompleted {
		return nil // only interested in push events
	}
	pushID := ev.Data["push_id"]
	if pushID == "" {
		return nil
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if _, exists := t.pending[pushID]; exists {
		return nil // already tracking
	}

	t.pending[pushID] = &pendingPush{
		eventID:      ev.ID,
		projectID:    ev.ProjectID,
		items:        ev.Data["items"],
		wsSlug:       ev.Data["workspace_slug"],
		actor:        ev.Actor,
		registeredAt: time.Now(),
	}
	return nil
}

func (t *PushCompletionTracker) pollLoop() {
	ticker := time.NewTicker(t.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-t.done:
			return
		case <-ticker.C:
			t.ingestFromDB()
			t.checkPending()
		}
	}
}

// ingestFromDB reads pending pushes from the database and registers them
// in the in-memory map. This enables the leader to discover pushes that
// arrived on other server instances (which have their own local event bus).
func (t *PushCompletionTracker) ingestFromDB() {
	if t.runStore == nil {
		return
	}
	ctx := context.Background()
	pushes, err := t.runStore.ListPendingPushes(ctx)
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, pp := range pushes {
		if _, exists := t.pending[pp.PushID]; exists {
			continue
		}
		t.pending[pp.PushID] = &pendingPush{
			projectID:    pp.ProjectID,
			items:        pp.Items,
			wsSlug:       pp.WsSlug,
			actor:        pp.Actor,
			registeredAt: pp.CreatedAt,
		}
	}
}

func (t *PushCompletionTracker) checkPending() {
	t.mu.Lock()
	// Copy keys to avoid holding lock during I/O.
	pushIDs := make([]string, 0, len(t.pending))
	for id := range t.pending {
		pushIDs = append(pushIDs, id)
	}
	t.mu.Unlock()

	ctx := context.Background()

	for _, pushID := range pushIDs {
		t.mu.Lock()
		pp, exists := t.pending[pushID]
		if !exists {
			t.mu.Unlock()
			continue
		}
		t.mu.Unlock()

		timedOut := time.Since(pp.registeredAt) > t.timeout
		translationStatus, extractionStatus, allDone := t.checkJobs(ctx, pushID)

		if allDone || timedOut {
			if timedOut && !allDone {
				translationStatus = "timeout"
			}

			trigger := platev.Event{ID: pp.eventID, Type: platev.EventPushCompleted}
			_, err := ActOnce(ctx, t.claims, PushTrackerConsumer, trigger, func() error {
				t.bus.Publish(platev.Event{
					Type:      platev.EventPushAutomationsCompleted,
					Source:    "push_completion_tracker",
					ProjectID: pp.projectID,
					Actor:     pp.actor,
					Data: map[string]string{
						"push_id":            pushID,
						"items":              pp.items,
						"workspace_slug":     pp.wsSlug,
						"translation_status": translationStatus,
						"extraction_status":  extractionStatus,
					},
				})
				return nil
			})
			if err != nil {
				// The claim could not be taken; keep the push and try on the
				// next poll.
				slog.Warn("push-tracker: cannot claim the push summary", "push_id", pushID, "error", err)
				continue
			}

			t.mu.Lock()
			delete(t.pending, pushID)
			t.mu.Unlock()

			// Clean up the DB record.
			if t.runStore != nil {
				_ = t.runStore.DeletePendingPush(ctx, pushID)
			}
		}
	}
}

func (t *PushCompletionTracker) checkJobs(ctx context.Context, pushID string) (translationStatus, extractionStatus string, allDone bool) {
	translationStatus = "none"
	extractionStatus = "none"

	// Check translation jobs.
	if t.jobStore != nil {
		tjobs, err := t.jobStore.ListJobsByPushID(ctx, pushID)
		if err != nil {
			slog.Info("push-tracker: failed to list translation jobs for", "id", pushID, "error", err)
			return translationStatus, extractionStatus, false
		}
		if len(tjobs) > 0 {
			translationStatus = aggregateJobStatus(tjobs)
			if translationStatus != "all_completed" && translationStatus != "some_failed" {
				return translationStatus, extractionStatus, false
			}
		}
	}

	// Check extraction jobs.
	if t.extractStore != nil {
		ejobs, err := t.extractStore.ListByPushID(ctx, pushID)
		if err != nil {
			slog.Info("push-tracker: failed to list extraction jobs for", "id", pushID, "error", err)
			return translationStatus, extractionStatus, false
		}
		if len(ejobs) > 0 {
			extractionStatus = aggregateExtractionStatus(ejobs)
			if extractionStatus != "all_completed" && extractionStatus != "some_failed" {
				return translationStatus, extractionStatus, false
			}
		}
	}

	return translationStatus, extractionStatus, true
}

func aggregateJobStatus(tjobs []*jobs.TranslationJob) string {
	hasFailed := false
	for _, j := range tjobs {
		switch j.Status {
		case jobs.StatusQueued, jobs.StatusProcessing:
			return "in_progress"
		case jobs.StatusFailed:
			hasFailed = true
		}
	}
	if hasFailed {
		return "some_failed"
	}
	return "all_completed"
}

func aggregateExtractionStatus(ejobs []*jobs.ExtractionJob) string {
	hasFailed := false
	for _, j := range ejobs {
		switch j.Status {
		case jobs.ExtractionStatusQueued, jobs.ExtractionStatusProcessing:
			return "in_progress"
		case jobs.ExtractionStatusFailed:
			hasFailed = true
		}
	}
	if hasFailed {
		return "some_failed"
	}
	return "all_completed"
}

package event

import (
	"context"
	"sync"
	"testing"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockSender struct {
	mu            sync.Mutex
	notifications []*bstore.Notification
}

func (m *mockSender) NotifyUser(userID string, n *bstore.Notification) {
	m.mu.Lock()
	m.notifications = append(m.notifications, n)
	m.mu.Unlock()
}

func (m *mockSender) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.notifications)
}

func newTestNotifStore(t *testing.T) *bstore.NotificationStore {
	t.Helper()
	db := pgtest.NewTestDB(t)
	_, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	return bstore.NewNotificationStore(db.DB)
}

// TestNotificationDispatcher_FansOutToProjectMembers: a mapped event becomes
// one notification per resolved target, persisted and pushed.
//
// The event is a quality-gate failure rather than a flow failure: a failed job
// has its own consumer (server.subscribeJobFailures), which routes to the
// person who asked for the work and the workspace's owners instead of summoning
// the whole project alongside them.
func TestNotificationDispatcher_FansOutToProjectMembers(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	notifStore := newTestNotifStore(t)
	sender := &mockSender{}

	targetFn := func(ctx context.Context, projectID, excludeActorID string) ([]string, error) {
		return []string{"user-1", "user-2"}, nil
	}

	d := NewNotificationDispatcher(bus, notifStore, nil, sender, targetFn)
	defer d.Close()

	bus.Publish(platev.Event{
		Type:      platev.EventQualityGateFail,
		ProjectID: "proj-1",
		Actor:     "system",
		Data:      map[string]string{"actor_name": "System", "workspace_slug": "ws-1"},
	})

	require.Eventually(t, func() bool {
		return sender.count() == 2
	}, 2*time.Second, 10*time.Millisecond)

	// Verify persisted.
	notifs, err := notifStore.List(t.Context(), "user-1", 10, false)
	require.NoError(t, err)
	require.Len(t, notifs, 1)
	assert.Equal(t, bstore.NotificationGateFailed, notifs[0].Type)
}

func TestNotificationDispatcher_ExcludesActor(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	notifStore := newTestNotifStore(t)
	sender := &mockSender{}

	targetFn := func(ctx context.Context, projectID, excludeActorID string) ([]string, error) {
		// Simulate excluding the actor.
		users := []string{"user-1", "user-2", "user-3"}
		var result []string
		for _, u := range users {
			if u != excludeActorID {
				result = append(result, u)
			}
		}
		return result, nil
	}

	d := NewNotificationDispatcher(bus, notifStore, nil, sender, targetFn)
	defer d.Close()

	bus.Publish(platev.Event{
		Type:      platev.EventQualityGateFail,
		ProjectID: "proj-1",
		Actor:     "user-1",
		Data:      map[string]string{"workspace_slug": "ws-1"},
	})

	require.Eventually(t, func() bool {
		return sender.count() == 2 // user-2, user-3 (not user-1)
	}, 2*time.Second, 10*time.Millisecond)
}

func TestNotificationDispatcher_SkipsUnmappedEvents(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	notifStore := newTestNotifStore(t)
	sender := &mockSender{}

	targetFn := func(ctx context.Context, projectID, excludeActorID string) ([]string, error) {
		return []string{"user-1"}, nil
	}

	d := NewNotificationDispatcher(bus, notifStore, nil, sender, targetFn)
	defer d.Close()

	bus.Publish(platev.Event{
		Type:      platev.EventProjectCreated, // Not mapped to notification.
		ProjectID: "proj-1",
		Data:      map[string]string{"workspace_slug": "ws-1"},
	})

	// Unmapped events should not produce notifications. Give bus time to deliver.
	time.Sleep(50 * time.Millisecond)

	assert.Equal(t, 0, sender.count())
}

func TestNotificationDispatcher_PreferencesOptOut(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	db := pgtest.NewTestDB(t)
	_, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)

	notifStore := bstore.NewNotificationStore(db.DB)
	prefStore := bstore.NewPreferenceStore(db.DB)
	sender := &mockSender{}

	ctx := t.Context()

	// User-1 opts out of automation notifications.
	require.NoError(t, prefStore.Upsert(ctx, &bstore.NotificationPreference{
		UserID:      "user-1",
		WorkspaceID: "ws-1",
		Category:    bstore.CategoryAutomation,
		Web:         false,
	}))

	targetFn := func(ctx context.Context, projectID, excludeActorID string) ([]string, error) {
		return []string{"user-1", "user-2"}, nil
	}

	d := NewNotificationDispatcher(bus, notifStore, prefStore, sender, targetFn)
	defer d.Close()

	bus.Publish(platev.Event{
		Type:      platev.EventExtractionCompleted, // an automation-category event
		ProjectID: "proj-1",
		Data:      map[string]string{"workspace_slug": "ws-1"},
	})

	require.Eventually(t, func() bool {
		return sender.count() == 1 // Only user-2 should be notified (user-1 opted out).
	}, 2*time.Second, 10*time.Millisecond)
}

func TestNotificationDispatcher_DispatchTaskNotification(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	notifStore := newTestNotifStore(t)
	sender := &mockSender{}

	d := NewNotificationDispatcher(bus, notifStore, nil, sender, nil)
	defer d.Close()

	task := &bstore.Task{
		ID:         "task-1",
		ProjectID:  "proj-1",
		AssigneeID: "user-2",
		CreatedBy:  "user-1",
		Title:      "Review translations",
		Priority:   bstore.TaskPriorityHigh,
	}

	ctx := t.Context()
	d.DispatchTaskNotification(ctx, task, bstore.NotificationTaskAssigned, "Task assigned", "You have a new task")

	assert.Equal(t, 1, sender.count())

	notifs, err := notifStore.List(ctx, "user-2", 10, false)
	require.NoError(t, err)
	require.Len(t, notifs, 1)
	assert.Equal(t, bstore.NotificationTaskAssigned, notifs[0].Type)
	assert.Equal(t, "task-1", notifs[0].TaskID)
}

func TestNotificationDispatcher_NewEventMappings(t *testing.T) {
	tests := []struct {
		name      string
		eventType platev.EventType
		wantType  bstore.NotificationType
		wantCat   string
	}{
		{"stream merged", platev.EventStreamMerged, bstore.NotificationStreamMerged, "project"},
		{"push completed", platev.EventPushCompleted, bstore.NotificationContentAvailable, "task"},
		{"version created", platev.EventVersionCreated, bstore.NotificationVersionReady, "project"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bus := NewChannelEventBus()
			defer bus.Close()

			notifStore := newTestNotifStore(t)
			sender := &mockSender{}

			targetFn := func(ctx context.Context, projectID, excludeActorID string) ([]string, error) {
				return []string{"user-1"}, nil
			}

			d := NewNotificationDispatcher(bus, notifStore, nil, sender, targetFn)
			defer d.Close()

			bus.Publish(platev.Event{
				Type:      tt.eventType,
				ProjectID: "proj-1",
				Data:      map[string]string{"stream": "feature/test", "label": "v1.0", "workspace_slug": "ws-1"},
			})

			require.Eventually(t, func() bool {
				return sender.count() == 1
			}, 2*time.Second, 10*time.Millisecond)

			notifs, err := notifStore.List(t.Context(), "user-1", 10, false)
			require.NoError(t, err)
			require.Len(t, notifs, 1)
			assert.Equal(t, tt.wantType, notifs[0].Type)
			assert.Equal(t, tt.wantCat, notifs[0].Category)
		})
	}
}

func TestNotificationDispatcher_DispatchMention(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	notifStore := newTestNotifStore(t)
	sender := &mockSender{}

	d := NewNotificationDispatcher(bus, notifStore, nil, sender, nil)
	defer d.Close()

	ctx := t.Context()
	d.DispatchMention(ctx, "user-2", "user-1", "Alice", "Hey @user-2 check this", "proj-1", "/editor/block/123")

	assert.Equal(t, 1, sender.count())

	notifs, err := notifStore.List(ctx, "user-2", 10, false)
	require.NoError(t, err)
	require.Len(t, notifs, 1)
	assert.Equal(t, bstore.NotificationMention, notifs[0].Type)
	assert.Equal(t, "mention", notifs[0].Category)
	assert.Equal(t, "Alice mentioned you", notifs[0].Title)
}

func TestNotificationDispatcher_DispatchMentionSkipsSelf(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	notifStore := newTestNotifStore(t)
	sender := &mockSender{}

	d := NewNotificationDispatcher(bus, notifStore, nil, sender, nil)
	defer d.Close()

	// Should not create notification when mentioning yourself.
	d.DispatchMention(t.Context(), "user-1", "user-1", "Alice", "note to @user-1", "proj-1", "")

	assert.Equal(t, 0, sender.count())
}

func TestNotificationDispatcher_DispatchDeadlineApproaching(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	notifStore := newTestNotifStore(t)
	sender := &mockSender{}

	d := NewNotificationDispatcher(bus, notifStore, nil, sender, nil)
	defer d.Close()

	task := &bstore.Task{
		ID:         "task-1",
		ProjectID:  "proj-1",
		AssigneeID: "user-2",
		Title:      "Translate homepage",
	}

	d.DispatchDeadlineApproaching(t.Context(), task)

	assert.Equal(t, 1, sender.count())

	notifs, err := notifStore.List(t.Context(), "user-2", 10, false)
	require.NoError(t, err)
	require.Len(t, notifs, 1)
	assert.Equal(t, bstore.NotificationDeadlineApproaching, notifs[0].Type)
	assert.Equal(t, "high", notifs[0].Priority)
	assert.Equal(t, "Due soon: Translate homepage", notifs[0].Title)
}

// A passing gate marks read the failure notifications for the same gate,
// language and project, and leaves another project's failure of the same gate
// unread.
func TestNotificationDispatcher_AutoMuteOnGatePass(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	notifStore := newTestNotifStore(t)
	sender := &mockSender{}

	targetFn := func(ctx context.Context, projectID, excludeActorID string) ([]string, error) {
		return []string{"user-1"}, nil
	}

	d := NewNotificationDispatcher(bus, notifStore, nil, sender, targetFn)
	defer d.Close()

	ctx := t.Context()
	gate := func(eventID string, typ platev.EventType, projectID string) platev.Event {
		return platev.Event{ID: eventID, Type: typ, ProjectID: projectID, Data: map[string]string{
			"workspace_slug": "ws-1", "stream": "main", "locale": "nb", "gate_name": "translated",
			"actual": "1", "required": "2", "not_checked": "false",
		}}
	}
	unread := func(want int) func() bool {
		return func() bool {
			count, err := notifStore.UnreadCount(ctx, "user-1")
			return err == nil && count == want
		}
	}

	bus.Publish(gate("fail-1", platev.EventQualityGateFail, "proj-1"))
	bus.Publish(gate("fail-2", platev.EventQualityGateFail, "proj-2"))
	require.Eventually(t, unread(2), 2*time.Second, 10*time.Millisecond)

	bus.Publish(gate("pass-1", platev.EventQualityGatePass, "proj-1"))
	require.Eventually(t, unread(1), 2*time.Second, 10*time.Millisecond,
		"the pass marks the failure it clears as read")

	left, err := notifStore.List(ctx, "user-1", 10, true)
	require.NoError(t, err)
	require.Len(t, left, 1)
	assert.Equal(t, "proj-2", left[0].ProjectID, "another project's failure of the same gate stays unread")
}

func TestNotificationDispatcher_TaskNotificationSkipsNoAssignee(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()

	notifStore := newTestNotifStore(t)
	sender := &mockSender{}

	d := NewNotificationDispatcher(bus, notifStore, nil, sender, nil)
	defer d.Close()

	task := &bstore.Task{
		ID:        "task-1",
		ProjectID: "proj-1",
		CreatedBy: "user-1",
		Title:     "Unassigned task",
	}

	d.DispatchTaskNotification(t.Context(), task, bstore.NotificationTaskAssigned, "Task assigned", "Body")

	assert.Equal(t, 0, sender.count())
}

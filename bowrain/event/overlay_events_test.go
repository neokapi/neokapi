package event

import (
	"testing"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A pull request's overlay is shown on its pull request only (#4487): an
// event that names an overlay files no feed entry and notifies no one, while
// the same event about a branch stream does both.
func TestOverlayEvents_FileNoFeedEntryAndNoNotification(t *testing.T) {
	bus := NewChannelEventBus()
	defer bus.Close()
	store := newTestActivityStore(t)
	recorder := NewActivityRecorder(store, bus)

	event := func(stream string, overlay bool) platev.Event {
		data := map[string]string{"workspace_slug": "ws-1", "stream": stream, "parent": "main"}
		if overlay {
			data[platev.DataStreamKind] = platev.StreamKindOverlay
		}
		return platev.Event{Type: platev.EventStreamCreated, ProjectID: "proj-1", Data: data}
	}
	bus.Publish(event("pr/4", true))
	bus.Publish(event("feature", false))
	recorder.Close()

	result, err := store.List(t.Context(), bstore.ActivityQuery{WorkspaceID: "ws-1"})
	require.NoError(t, err)
	require.Len(t, result.Activities, 1, "only the branch stream is in the feed")
	assert.Equal(t, "feature", result.Activities[0].Stream)

	d := &NotificationDispatcher{}
	gate := func(overlay bool) platev.Event {
		ev := event("pr/4", overlay)
		ev.Type = platev.EventQualityGateFail
		ev.Data["locale"], ev.Data["gate_name"] = "fr", "translated"
		return ev
	}
	assert.Nil(t, d.mapEventToNotification(gate(true)), "an overlay's gate notifies no one")
	assert.NotNil(t, d.mapEventToNotification(gate(false)))
}

package service

import (
	"context"
	"sync"
	"testing"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingTracker is a test EventTracker that records captured events.
type recordingTracker struct {
	mu     sync.Mutex
	events []capturedEvent
}

type capturedEvent struct {
	distinctID string
	event      string
	props      map[string]any
	// person is true for what a person did, which is sent only after a yes.
	person bool
}

func (r *recordingTracker) CaptureEvent(distinctID, event string, properties map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, capturedEvent{distinctID, event, properties, false})
}

func (r *recordingTracker) CapturePersonEvent(_ context.Context, personID, event string, properties map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, capturedEvent{personID, event, properties, true})
}

func (r *recordingTracker) captured() []capturedEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]capturedEvent(nil), r.events...)
}

func (r *recordingTracker) find(event string) *capturedEvent {
	for _, e := range r.captured() {
		if e.event == event {
			ev := e
			return &ev
		}
	}
	return nil
}

// TestFlowServiceExecuteFlow_TracksFlowRunCompleted proves ExecuteFlow fires a
// flow_run_completed event with the taxonomy properties after a successful run,
// and that a nil tracker is a safe no-op.
func TestFlowServiceExecuteFlow_TracksFlowRunCompleted(t *testing.T) {
	f, err := flow.NewFlow("test-flow").
		AddTool(&tool.BaseTool{ToolName: "pass"}).
		Build()
	require.NoError(t, err)

	items := []*flow.Item{{OutputBlocks: []*model.Block{model.NewBlock("b1", "hello")}}}

	// Nil tracker: must not panic.
	fs := NewFlowService(nil, nil, nil)
	require.NoError(t, fs.ExecuteFlow(context.Background(), f, items))

	rec := &recordingTracker{}
	fs.tracker = rec
	require.NoError(t, fs.ExecuteFlow(context.Background(), f, items))

	ev := rec.find(analytics.EventFlowRunCompleted)
	require.NotNil(t, ev, "flow_run_completed not captured")
	assert.Equal(t, "server", ev.distinctID, "no project scope falls back to server")
	assert.False(t, ev.person)
	assert.Equal(t, "custom", ev.props["flow"], "the caller chose the name of this flow")
	assert.Equal(t, "completed", ev.props["outcome"])
	assert.Equal(t, 1, ev.props["part_count"])
	assert.NotEmpty(t, ev.props["duration_bucket"])
	assert.NotContains(t, ev.props, analytics.PropProjectID,
		"empty project id must be omitted")
}

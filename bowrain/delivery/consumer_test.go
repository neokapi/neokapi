package delivery

import (
	"testing"

	"github.com/stretchr/testify/assert"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
)

// TestWants pins which events publish: main going quiet after an item
// converged, and a member's request, each for the stream it names.
func TestWants(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ev     platev.Event
		stream string
		ok     bool
	}{
		{"a summary that delivers", platev.Event{Type: platev.EventConvergenceActivitySummarized, Data: map[string]string{"deliver": "true", "stream": "main"}}, "main", true},
		{"a summary that does not", platev.Event{Type: platev.EventConvergenceActivitySummarized, Data: map[string]string{"stream": "main"}}, "", false},
		{"a request for a stream", platev.Event{Type: platev.EventContentPublishRequested, Data: map[string]string{"stream": "release"}}, "release", true},
		{"a request naming none", platev.Event{Type: platev.EventContentPublishRequested}, "main", true},
		{"another event", platev.Event{Type: platev.EventItemConverged, Data: map[string]string{"deliver": "true"}}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream, ok := Wants(tc.ev)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.stream, stream)
		})
	}
}

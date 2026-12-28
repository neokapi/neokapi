package jobs

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

// sentPushes records under which id a push is reported, and as whose event.
type sentPushes struct{ person, other []string }

func (s *sentPushes) CaptureEvent(id, _ string, _ map[string]any) { s.other = append(s.other, id) }
func (s *sentPushes) CapturePersonEvent(_ context.Context, id, _ string, _ map[string]any) {
	s.person = append(s.person, id)
}

func TestTrackPushed(t *testing.T) {
	var sent sentPushes
	trackPushed(t.Context(), &sent, "u-ada", nil)
	trackPushed(t.Context(), &sent, "", nil)
	assert.Equal(t, []string{"u-ada"}, sent.person, "sent only after a yes of that person")
	assert.Equal(t, []string{"server"}, sent.other)
}

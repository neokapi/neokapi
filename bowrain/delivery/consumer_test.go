package delivery

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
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

// settledClaims records how each claim ended.
type settledClaims struct{ settled chan error }

func (settledClaims) Claim(context.Context, string, string) (bool, *bstore.EventClaim, error) {
	return true, nil, nil
}
func (c settledClaims) Settle(_ context.Context, _, _, _ string, actErr error) error {
	c.settled <- actErr
	return nil
}
func (settledClaims) Release(context.Context, string, string) error { return nil }

// A publication that panics settles its claim with an error, as one that
// fails does, and the process carries on.
func TestHandle_PanicSettlesTheClaimAsFailed(t *testing.T) {
	claims := settledClaims{settled: make(chan error, 1)}
	c := &Consumer{Publisher: &Publisher{}, Claims: claims} // a publisher with no store panics
	require.NoError(t, c.Handle(platev.Event{ID: "ev-1", Type: platev.EventContentPublishRequested, ProjectID: "p"}))
	select {
	case err := <-claims.settled:
		require.Error(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the claim was never settled")
	}
}

func TestHandle_FailedPublicationSettlesTheClaimAsFailed(t *testing.T) {
	claims := settledClaims{settled: make(chan error, 1)}
	c := &Consumer{Claims: claims}
	require.NoError(t, c.Handle(platev.Event{
		ID: "quiet", Type: platev.EventConvergenceActivitySummarized,
		ProjectID: "p", Data: map[string]string{"deliver": "true", "stream": "main"},
	}))
	select {
	case err := <-claims.settled:
		require.ErrorContains(t, err, "content delivery is not configured")
	case <-time.After(10 * time.Second):
		t.Fatal("the publication claim was never settled")
	}
}

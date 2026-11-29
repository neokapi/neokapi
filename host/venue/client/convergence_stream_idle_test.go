package client

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/convergence"
)

// A connection can die with no FIN and no reset: Docker Desktop's port proxy
// kept the client's socket open after the server container restarted, and a
// NAT or proxy that forgets a connection does the same. Nothing arrives and no
// read returns, so the stream has to measure the silence itself, close the
// connection, and resume from the last event it saw.
func TestStreamConvergenceRunEvents_ReconnectsAfterASilentConnection(t *testing.T) {
	var mu sync.Mutex
	attempts := 0
	var resumeSeen []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		n := attempts
		resumeSeen = append(resumeSeen, r.Header.Get("Last-Event-ID"))
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if n == 1 {
			// One event, then the connection stays open with nothing on it
			// until the client closes it.
			_, _ = fmt.Fprint(w, "id: 1\ndata: {\"type\":\"pass_start\",\"pass\":1}\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		_, _ = fmt.Fprint(w, "id: 2\ndata: {\"type\":\"done\",\"state\":\"converged\"}\n\n")
	}))
	defer srv.Close()

	c := NewProjectBearerClient(srv.URL, "proj1", "tok")
	c.streamIdleBound = 100 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var seen []convergence.EventType
	err := c.StreamConvergenceRunEvents(ctx, "run1", func(ev convergence.Event) {
		seen = append(seen, ev.Type)
	})

	require.NoError(t, err, "a silent connection is a dropped one, not the run's failure")
	assert.Equal(t, []convergence.EventType{convergence.EventPassStart, convergence.EventDone}, seen,
		"each event arrives once, the terminal frame included")

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 2, attempts, "the silent connection is replaced by one resume")
	require.Len(t, resumeSeen, 2)
	assert.Equal(t, "1", resumeSeen[1], "the resume starts after the last event this client saw")
}

// Heartbeat comments are what tell a quiet run apart from a dead connection:
// a stream that carries only comments for longer than the bound keeps its
// connection.
func TestStreamConvergenceRunEvents_HeartbeatsKeepAQuietConnection(t *testing.T) {
	const bound = 300 * time.Millisecond
	var mu sync.Mutex
	attempts := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "id: 1\ndata: {\"type\":\"pass_start\",\"pass\":1}\n\n")
		w.(http.Flusher).Flush()

		// Three bounds of silence, broken only by a comment every tenth of one.
		tick := time.NewTicker(bound / 10)
		defer tick.Stop()
		quietUntil := time.After(3 * bound)
		for {
			select {
			case <-r.Context().Done():
				return
			case <-tick.C:
				_, _ = fmt.Fprint(w, ": heartbeat\n\n")
				w.(http.Flusher).Flush()
			case <-quietUntil:
				_, _ = fmt.Fprint(w, "id: 2\ndata: {\"type\":\"done\",\"state\":\"converged\"}\n\n")
				return
			}
		}
	}))
	defer srv.Close()

	c := NewProjectBearerClient(srv.URL, "proj1", "tok")
	c.streamIdleBound = bound

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var seen []convergence.EventType
	err := c.StreamConvergenceRunEvents(ctx, "run1", func(ev convergence.Event) {
		seen = append(seen, ev.Type)
	})

	require.NoError(t, err)
	assert.Equal(t, []convergence.EventType{convergence.EventPassStart, convergence.EventDone}, seen)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, attempts, "a connection carrying heartbeats is never replaced")
}

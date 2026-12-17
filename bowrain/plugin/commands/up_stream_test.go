package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// streamServer answers the stream-state route with st, or 404 when st is
// nil, as a server that predates stream state does.
func streamServer(t *testing.T, st *apiclient.ConvergenceStream) *apiclient.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/convergence/streams/main") || st == nil {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(st)
	}))
	t.Cleanup(srv.Close)
	return apiclient.NewProjectBearerClient(srv.URL, "proj1", "tok")
}

func TestNextView(t *testing.T) {
	ctx := t.Context()
	working := &apiclient.ConvergenceStream{Stream: "main", State: "working",
		LatestRun: &apiclient.ConvergenceRun{ID: "r2", State: "running"}}

	next := nextView(ctx, streamServer(t, working), "r1")
	require.NotNil(t, next, "a view opened while r1 worked is followed")
	assert.Equal(t, "r2", next.ID)

	assert.Nil(t, nextView(ctx, streamServer(t, working), "r2"), "the watched view is not followed twice")

	done := &apiclient.ConvergenceStream{Stream: "main", State: "converged",
		LatestRun: &apiclient.ConvergenceRun{ID: "r2", State: "converged"}}
	assert.Nil(t, nextView(ctx, streamServer(t, done), "r1"), "an ended view is not followed")

	assert.Nil(t, nextView(ctx, streamServer(t, nil), "r1"), "a server without stream state has no next view")
}

func TestStreamStateNow(t *testing.T) {
	ctx := t.Context()
	held := &apiclient.ConvergenceStream{
		Stream: "main", State: "held", HoldReason: "needs_credits",
		Work: apiclient.ConvergenceStreamWork{NeedsWork: 2, Held: 3, NeedsPerson: 1},
		Languages: []apiclient.ConvergenceStreamLanguage{
			{Locale: "de", State: "passed"}, {Locale: "nb", State: "behind"},
		},
	}
	got := streamStateNow(ctx, streamServer(t, held))
	require.NotNil(t, got)
	assert.Equal(t, "main", got.Name)
	assert.Equal(t, "held", got.State)
	assert.Equal(t, "needs_credits", got.HoldReason)
	assert.Equal(t, 2, got.Owed)
	assert.Equal(t, 3, got.Held)
	assert.Equal(t, 1, got.NeedsPerson)
	assert.Equal(t, []string{"nb"}, got.Behind)
	assert.Equal(t, "stream main held (needs_credits) · 3 held · 1 need a person · 2 owed", got.Line())

	assert.Nil(t, streamStateNow(ctx, streamServer(t, nil)), "a server without stream state reports none")
}

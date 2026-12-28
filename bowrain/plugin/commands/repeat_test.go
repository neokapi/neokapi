package commands

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/cli"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// quickRepeatPauses makes the pauses between repeats short enough for a test.
func quickRepeatPauses(t *testing.T) {
	t.Helper()
	before := repeatPauses
	repeatPauses = apiclient.Repeats{First: time.Millisecond, Longest: 4 * time.Millisecond}
	t.Cleanup(func() { repeatPauses = before })
}

// The server is replaced while `kapi up` watches a run. The person reads one
// line about it, and the watch ends with the run.
func TestWatchServerRun_GoesOnWhenTheServerIsReplaced(t *testing.T) {
	quickRepeatPauses(t)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch n := requests.Add(1); {
		case n == 1:
			_, _ = io.WriteString(w, "id: 1\ndata: {\"type\":\"pass_start\",\"pass\":1}\n\n")
		case n <= 9:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			assert.Equal(t, "1", r.Header.Get("Last-Event-ID"))
			_, _ = io.WriteString(w, "id: 2\ndata: {\"type\":\"done\",\"state\":\"converged\"}\n\n")
		}
	}))
	defer srv.Close()
	var stderr bytes.Buffer
	cmd := &cobra.Command{Use: "up"}
	cmd.SetErr(&stderr)
	cmd.SetContext(RepeatRequests(t.Context(), &stderr))

	watch, err := watchServerRun(cmd, nil, apiclient.NewProjectBearerClient(srv.URL, "p", "tok"),
		&apiclient.ConvergenceRun{ID: "r1"}, newRunAccumulator(), 0)

	require.NoError(t, err)
	assert.True(t, watch.Complete, watch.Detail)
	assert.Equal(t, 1, strings.Count(stderr.String(), apiclient.NoResponseLine), stderr.String())
}

func TestRepeatRequests_QuietPrintsNoLine(t *testing.T) {
	quickRepeatPauses(t)
	before := app
	app = &cli.App{}
	t.Cleanup(func() { app = before })
	for _, quiet := range []bool{false, true} {
		var requests atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if requests.Add(1) <= 2 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_, _ = io.WriteString(w, `{"id":"r1"}`)
		}))
		defer srv.Close()
		app.Quiet = quiet
		var stderr bytes.Buffer

		_, err := apiclient.NewProjectBearerClient(srv.URL, "p", "tok").GetConvergenceRun(RepeatRequests(t.Context(), &stderr), "r1")

		require.NoError(t, err)
		assert.Equal(t, quiet, stderr.Len() == 0, stderr.String())
	}
}

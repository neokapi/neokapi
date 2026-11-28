package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/plugin/commands/output"
	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// A watch that ends before the run does is said where each reader looks: in
// the NDJSON document when it happens, on standard error for a person reading
// a log, and beside the closing summary.

// runEvents serves a run's event stream: it sends each event and then either
// closes the stream or holds it open until the client leaves.
func runEvents(t *testing.T, hold bool, events ...convergence.Event) *apiclient.BowrainClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/events") {
			// The run's own state, which the closing record reads again.
			_ = json.NewEncoder(w).Encode(apiclient.ConvergenceRun{ID: "r1", State: "running"})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i, ev := range events {
			data, err := json.Marshal(ev)
			if err != nil {
				return
			}
			fmt.Fprintf(w, "id: %d\ndata: %s\n\n", i+1, data)
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		if hold {
			<-r.Context().Done()
		}
	}))
	t.Cleanup(srv.Close)
	return apiclient.NewProjectBearerClient(srv.URL, "proj1", "tok")
}

// serverUpCmd builds a cobra command with up's flag set, with standard output
// and standard error captured.
func serverUpCmd(t *testing.T, jsonOut bool) (*cobra.Command, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	cmd := &cobra.Command{Use: "server-up"}
	cli.AddUpFlags(cmd)
	// The server run's own flag, which the plugin's command declares.
	cmd.Flags().Bool("fail-on-incomplete-watch", false, "")
	if jsonOut {
		require.NoError(t, cmd.Flags().Set("json", "true"))
	}
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetContext(t.Context())
	return cmd, &stdout, &stderr
}

// records reads an NDJSON document into its records.
func records(t *testing.T, doc string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(doc), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &rec), line)
		out = append(out, rec)
	}
	return out
}

// A run that is still settling its source when --timeout passes: the document
// and the log both say the watch ended, and where the run was, before the
// pull begins.
func TestWatchServerRun_AWatchThatTimesOutIsSaidUnderJSON(t *testing.T) {
	client := runEvents(t, true, convergence.Event{
		Type: convergence.EventLog, Stage: convergence.StageSettleSource, Message: "Settling source…",
	})
	cmd, stdout, stderr := serverUpCmd(t, true)
	stream := output.NewNDJSONStream(cmd.OutOrStdout())
	run := &apiclient.ConvergenceRun{ID: "r1", State: "running"}

	watch, err := watchServerRun(cmd, stream, client, run, newRunAccumulator(), 300*time.Millisecond)

	require.NoError(t, err, "the caller's own --timeout ends the watch and nothing else")
	assert.False(t, watch.Complete)
	assert.Equal(t, watchTimeout, watch.Reason)
	assert.Equal(t, convergence.StageSettleSource, watch.Stage, "the outcome names the phase the run was in")

	recs := records(t, stdout.String())
	require.Len(t, recs, 2, "the event, then the record of the watch ending: %s", stdout.String())
	assert.Equal(t, "log", recs[0]["type"])
	ended := recs[1]
	assert.Equal(t, "watch_ended", ended["type"])
	assert.Equal(t, "r1", ended["id"], "the record names the run, as run_started does")
	assert.Equal(t, watchTimeout, ended["reason"])
	assert.Equal(t, convergence.StageSettleSource, ended["stage"])

	said := stderr.String()
	assert.Contains(t, said, "Stopped waiting for run r1", "a person reading the log is told, --json or not")
	assert.Contains(t, said, "settling the source")
	assert.Contains(t, said, "kapi status")
}

func TestWatchServerRun_ALostStreamIsSaidUnderJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)
	client := apiclient.NewProjectBearerClient(srv.URL, "proj1", "tok")
	cmd, stdout, stderr := serverUpCmd(t, true)
	stream := output.NewNDJSONStream(cmd.OutOrStdout())

	watch, err := watchServerRun(cmd, stream, client, &apiclient.ConvergenceRun{ID: "r1", State: "running"},
		newRunAccumulator(), time.Minute)

	require.NoError(t, err)
	assert.Equal(t, watchStreamError, watch.Reason)
	assert.Empty(t, watch.Stage, "no event arrived, so no phase is claimed")

	recs := records(t, stdout.String())
	require.Len(t, recs, 1)
	assert.Equal(t, "watch_ended", recs[0]["type"])
	assert.Equal(t, watchStreamError, recs[0]["reason"])
	assert.Contains(t, recs[0]["detail"], "403")
	assert.NotContains(t, recs[0], "stage")

	assert.Contains(t, stderr.String(), "Lost the event stream for run r1")
}

// A watch that saw the run end adds nothing: the document holds the events and
// standard error stays empty under --json.
func TestWatchServerRun_ACompleteWatchAddsNothing(t *testing.T) {
	client := runEvents(t, false,
		convergence.Event{Type: convergence.EventPassStart, Pass: 1},
		convergence.Event{Type: convergence.EventDone, State: convergence.RunConverged})
	cmd, stdout, stderr := serverUpCmd(t, true)
	stream := output.NewNDJSONStream(cmd.OutOrStdout())

	watch, err := watchServerRun(cmd, stream, client, &apiclient.ConvergenceRun{ID: "r1", State: "running"},
		newRunAccumulator(), time.Minute)

	require.NoError(t, err)
	assert.True(t, watch.Complete)
	for _, rec := range records(t, stdout.String()) {
		assert.NotEqual(t, "watch_ended", rec["type"])
	}
	assert.Empty(t, stderr.String())
}

// The closing record carries the phase beside the reason, so a consumer that
// reads only the result knows the run had not reached translation.
func TestServerUpJSONDocument_TheResultNamesThePhaseTheWatchEndedIn(t *testing.T) {
	cmd, stdout, _ := serverUpCmd(t, true)
	stream := output.NewNDJSONStream(cmd.OutOrStdout())

	require.NoError(t, writeServerUpResult(cmd, stream, cli.ConvergeOutput{},
		&apiclient.ConvergenceRun{ID: "r1", State: "running"},
		watchOutcome{Reason: watchTimeout, Stage: convergence.StageSettleSource}, nil))

	recs := records(t, stdout.String())
	require.Len(t, recs, 1)
	watch, ok := recs[0]["watch"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, false, watch["complete"])
	assert.Equal(t, watchTimeout, watch["reason"])
	assert.Equal(t, convergence.StageSettleSource, watch["stage"])
	run, ok := recs[0]["run"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "running", run["state"])
}

// The closing summary is what a person reads last. A table of pending locales
// under a run that is still going reads as the run's outcome unless the
// summary says the watch ended first.
func TestServerUpText_TheSummarySaysTheWatchEndedFirst(t *testing.T) {
	tests := []struct {
		name  string
		run   *apiclient.ConvergenceRun
		watch watchOutcome
		want  []string
		not   []string
	}{
		{
			name:  "the run is still going",
			run:   &apiclient.ConvergenceRun{ID: "r1", State: "running"},
			watch: watchOutcome{Reason: watchTimeout, Stage: convergence.StageSettleSource},
			want:  []string{"Run r1 was still going", "settling the source", "kapi status"},
		},
		{
			name:  "the run ended after the watch did",
			run:   &apiclient.ConvergenceRun{ID: "r1", State: convergence.RunParked, Passes: 2},
			watch: watchOutcome{Reason: watchStreamError, Stage: convergence.StageAITranslate},
			want:  []string{"Run r1 ended (parked) after this command stopped watching it", "kapi pull"},
			not:   []string{"still going"},
		},
		{
			name:  "the watch saw the run end",
			run:   &apiclient.ConvergenceRun{ID: "r1", State: convergence.RunConverged, Passes: 1},
			watch: watchOutcome{Complete: true, Reason: watchDone},
			not:   []string{"stopped watching", "still going"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd, stdout, _ := serverUpCmd(t, false)
			require.NoError(t, writeServerUpResult(cmd, nil, cli.ConvergeOutput{Flow: "default (server)"}, tt.run, tt.watch, nil))
			for _, want := range tt.want {
				assert.Contains(t, stdout.String(), want)
			}
			for _, not := range tt.not {
				assert.NotContains(t, stdout.String(), not)
			}
		})
	}
}

func TestWatchEndedLine_NamesThePhaseWhenItKnowsOne(t *testing.T) {
	assert.Equal(t,
		"Stopped waiting for run r1 while it was translating; pulling what has landed. The run goes on, and `kapi status` reports where it got to.",
		watchEndedLine(watchOutcome{Reason: watchTimeout, Stage: convergence.StageAITranslate}, "r1", false))
	assert.Equal(t,
		"Lost the event stream for run r1; pulling what has landed. The run goes on, and `kapi status` reports where it got to.",
		watchEndedLine(watchOutcome{Reason: watchStreamError}, "r1", false))
	assert.Contains(t,
		watchEndedLine(watchOutcome{Reason: watchTimeout, Stage: "a_later_stage"}, "r1", false),
		`while it was at the stage "a_later_stage";`,
		"a phase this kapi has no words for is named as the server names it, quoted")
}

// A stage this kapi does not know and a run's id are the server's text. Neither
// may act on the terminal the line is printed to, or add a line of its own.
func TestWatchLines_TextFromTheServerStaysInsideItsLine(t *testing.T) {
	stage := "later\x1b[2K\r\nRun r1 converged.\x1b[1A" + strings.Repeat("x", 500)
	id := "r1\x1b[31m\nPulled everything."
	watch := watchOutcome{Reason: watchTimeout, Stage: stage}
	lines := []string{
		watchEndedLine(watch, id, false),
		watchEndedLine(watch, id, true),
		watchClosingLine(watch, &apiclient.ConvergenceRun{ID: id, State: "running"}, false),
		watchClosingLine(watch, &apiclient.ConvergenceRun{ID: id, State: convergence.RunParked}, false),
		watchClosingLine(watch, &apiclient.ConvergenceRun{ID: id, State: "running"}, true),
		watchClosingLine(watch, &apiclient.ConvergenceRun{ID: id, State: convergence.RunParked}, true),
	}
	for _, line := range lines {
		for _, r := range line {
			assert.False(t, r < 0x20 || r == 0x7f, "the character %U reached the terminal in %q", r, line)
		}
		assert.Less(t, len(line), 500, "a stage of any length is cut")
	}
	assert.Contains(t, lines[0], `at the stage "later [2K  Run r1 converged. [1Axxxxxxxx…"`)
}

// pulledTree is a working tree with one translation in it, and a pull that
// rewrites the translation and adds a file, as a pull of a run's work does.
type pulledTree struct {
	root   string
	pulled bool
}

func newPulledTree(t *testing.T) *pulledTree {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "site"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "site", "fr.json"), []byte(`{"title":"Bienvenue"}`), 0o644))
	return &pulledTree{root: root}
}

func (p *pulledTree) pull() ([]connector.UnwrittenEdition, error) {
	p.pulled = true
	if err := os.WriteFile(filepath.Join(p.root, "site", "fr.json"), []byte(`{"title":"Bienvenue","body":"Lisez ceci"}`), 0o644); err != nil {
		return nil, err
	}
	return nil, os.WriteFile(filepath.Join(p.root, "site", "nb.json"), []byte(`{"title":"Velkommen"}`), 0o644)
}

// files reads every file of the tree, by path.
func (p *pulledTree) files(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(p.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		rel, _ := filepath.Rel(p.root, path)
		out[filepath.ToSlash(rel)] = string(raw)
		return err
	}))
	return out
}

// watchThenConclude runs the watch and the close of a server run as
// runServerUp does, against a run that is still settling its source when the
// watch times out.
func watchThenConclude(t *testing.T, cmd *cobra.Command, tree *pulledTree) error {
	t.Helper()
	client := runEvents(t, true, convergence.Event{
		Type: convergence.EventLog, Stage: convergence.StageSettleSource, Message: "Settling source",
	})
	stream := output.NewNDJSONStream(cmd.OutOrStdout())
	run := &apiclient.ConvergenceRun{ID: "r1", State: "running"}
	acc := newRunAccumulator()
	watch, err := watchServerRun(cmd, stream, client, run, acc, 300*time.Millisecond)
	require.NoError(t, err)
	require.False(t, watch.Complete)
	return concludeServerRun(cmd, stream, client, run, acc, watch, tree.pull)
}

// All or nothing: with --fail-on-incomplete-watch, a run this command stopped
// watching before it ended is not pulled. The working tree is as it was, the
// command fails, and the document and the log say nothing was pulled.
func TestServerUp_TheFlagPullsNothingWhenTheWatchEndedEarly(t *testing.T) {
	tree := newPulledTree(t)
	before := tree.files(t)
	cmd, stdout, stderr := serverUpCmd(t, true)
	require.NoError(t, cmd.Flags().Set("fail-on-incomplete-watch", "true"))

	err := watchThenConclude(t, cmd, tree)

	require.Error(t, err, "the command fails")
	assert.Contains(t, err.Error(), "nothing was pulled")
	assert.Contains(t, err.Error(), "kapi status")
	assert.False(t, tree.pulled, "the pull did not run")
	assert.Equal(t, before, tree.files(t), "the working tree is as it was: no file changed and none was added")

	var ended, result map[string]any
	for _, rec := range records(t, stdout.String()) {
		switch rec["type"] {
		case "watch_ended":
			ended = rec
		case "result":
			result = rec
		}
	}
	require.NotNil(t, ended)
	assert.Equal(t, true, ended["pull_skipped"], "the record of the watch ending says the pull is skipped")
	require.NotNil(t, result, "the document still closes with a result")
	assert.Equal(t, true, result["pull_skipped"])
	assert.Equal(t, false, result["watch"].(map[string]any)["complete"])
	assert.Equal(t, "running", result["run"].(map[string]any)["state"])

	assert.Contains(t, stderr.String(), "pulling nothing, because --fail-on-incomplete-watch is set")
	assert.NotContains(t, stderr.String(), "pulling what has landed")
}

// Without the flag the same run is pulled and the command succeeds, with the
// watch's early end said in the document and the log.
func TestServerUp_WithoutTheFlagAnEarlyEndedWatchStillPulls(t *testing.T) {
	tree := newPulledTree(t)
	before := tree.files(t)
	cmd, stdout, stderr := serverUpCmd(t, true)

	require.NoError(t, watchThenConclude(t, cmd, tree))

	assert.True(t, tree.pulled)
	assert.NotEqual(t, before, tree.files(t), "the pull wrote what had landed")
	for _, rec := range records(t, stdout.String()) {
		assert.NotContains(t, rec, "pull_skipped")
	}
	assert.Contains(t, stderr.String(), "pulling what has landed")
}

// The flag is about a watch that ended early. A watch that saw the run end is
// pulled with it set.
func TestServerUp_TheFlagPullsARunTheWatchSawEnd(t *testing.T) {
	tree := newPulledTree(t)
	client := runEvents(t, false, convergence.Event{Type: convergence.EventDone, State: convergence.RunConverged})
	cmd, _, _ := serverUpCmd(t, true)
	require.NoError(t, cmd.Flags().Set("fail-on-incomplete-watch", "true"))
	stream := output.NewNDJSONStream(cmd.OutOrStdout())
	run := &apiclient.ConvergenceRun{ID: "r1", State: "running"}
	acc := newRunAccumulator()

	watch, err := watchServerRun(cmd, stream, client, run, acc, time.Minute)
	require.NoError(t, err)
	require.True(t, watch.Complete)
	require.NoError(t, concludeServerRun(cmd, stream, client, run, acc, watch, tree.pull))
	assert.True(t, tree.pulled)
}

// The text summary of a run the flag did not pull says so, whether the run is
// still going or has ended since.
func TestServerUpText_TheSummarySaysNothingWasPulled(t *testing.T) {
	watch := watchOutcome{Reason: watchTimeout, Stage: convergence.StageSettleSource}
	for _, state := range []string{"running", convergence.RunParked} {
		cmd, stdout, _ := serverUpCmd(t, false)
		require.NoError(t, cmd.Flags().Set("fail-on-incomplete-watch", "true"))
		require.NoError(t, writeServerUpResult(cmd, nil, cli.ConvergeOutput{Flow: "default (server)"},
			&apiclient.ConvergenceRun{ID: "r1", State: state}, watch, nil))
		assert.Contains(t, stdout.String(), "Nothing was pulled, because --fail-on-incomplete-watch is set", state)
		assert.NotContains(t, stdout.String(), "what had landed", state)
	}
}

package host

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/convergence"
)

// `kapi up` sends a reader to `kapi status` for where a run it stopped
// watching got to. The status line names the phase the server reports beside
// the run's state and pass.
func TestStatusServerLine_NamesThePhaseAnActiveRunIsIn(t *testing.T) {
	tests := []struct {
		name string
		run  StatusActiveRun
		want string
	}{
		{name: "a run settling its source",
			run:  StatusActiveRun{ID: "r1", State: "running", Stage: convergence.StageSettleSource},
			want: "run r1 running (settling the source)"},
		{name: "a run translating in its second pass",
			run:  StatusActiveRun{ID: "r1", State: "running", Passes: 2, Stage: convergence.StageAITranslate},
			want: "run r1 running (pass 2, translating)"},
		{name: "a run whose phase the server does not give",
			run:  StatusActiveRun{ID: "r1", State: "running", Passes: 1},
			want: "run r1 running (pass 1)"},
		{name: "a phase this kapi has no words for",
			run:  StatusActiveRun{ID: "r1", State: "running", Stage: "a_later_stage"},
			want: `run r1 running (stage "a_later_stage")`},
		{name: "a run with neither",
			run:  StatusActiveRun{ID: "r1", State: "running"},
			want: "run r1 running\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			writeServerLine(&buf, StatusServerSection{ServerURL: "https://example.test", ActiveRuns: []StatusActiveRun{tt.run}})
			assert.Contains(t, buf.String(), tt.want)
		})
	}
}

// A run's id, state and stage are the server's text.
func TestStatusServerLine_ARunsTextStaysInsideItsLine(t *testing.T) {
	var buf bytes.Buffer
	writeServerLine(&buf, StatusServerSection{ServerURL: "https://example.test", ActiveRuns: []StatusActiveRun{{
		ID: "r1\x1b[2K\r\ncontent  up to date", State: "running\x1b[1A", Stage: "later\nterms  in sync",
	}}})
	for _, r := range buf.String() {
		if r == '\n' {
			continue
		}
		assert.False(t, r < 0x20 || r == 0x7f, "the character %U reached the terminal in %q", r, buf.String())
	}
	assert.NotContains(t, buf.String(), "\ncontent  up to date")
	assert.NotContains(t, buf.String(), "\nterms  in sync")
}

// The stage travels in the report as data, spelled as the server spells it.
func TestStatusActiveRun_CarriesTheStage(t *testing.T) {
	raw, err := json.Marshal(StatusActiveRun{ID: "r1", State: "running", Passes: 1, Stage: convergence.StageSettleSource})
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":"r1","state":"running","passes":1,"stage":"settle_source"}`, string(raw))

	var back StatusActiveRun
	require.NoError(t, json.Unmarshal([]byte(`{"id":"r1","state":"running","passes":0}`), &back))
	assert.Empty(t, back.Stage, "a plugin that sends no stage leaves it empty")
}

// A stream that owes work says so on the content line when no run is in
// flight; a converged one adds nothing.
func TestStatusServerLine_SaysWhatTheStreamOwes(t *testing.T) {
	var buf bytes.Buffer
	writeServerLine(&buf, StatusServerSection{ServerURL: "https://example.test", Stream: &ServerStream{
		Name: "main", State: "held", HoldReason: "needs_credits", Held: 3,
	}})
	assert.Contains(t, buf.String(), "stream main held (needs_credits) · 3 held")

	buf.Reset()
	writeServerLine(&buf, StatusServerSection{ServerURL: "https://example.test", Stream: &ServerStream{Name: "main", State: "converged"}})
	assert.NotContains(t, buf.String(), "stream main")
}

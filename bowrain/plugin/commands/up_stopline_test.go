package commands

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/cli"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// A server run that parked says why, in the words its stall reason names,
// rather than reading every stop as work waiting for review.
func TestServerUpText_SaysWhyTheRunParked(t *testing.T) {
	for reason, want := range map[string]string{
		"checks_failing": "Not yet up to date: some translations fail the checks",
		"needs_person":   "Not yet up to date: some files wait for a person to translate them",
		"no_progress":    "Not yet up to date: some languages wait for review",
	} {
		t.Run(reason, func(t *testing.T) {
			var out bytes.Buffer
			cmd := &cobra.Command{Use: "server-up"}
			cli.AddUpFlags(cmd)
			cmd.SetOut(&out)
			require.NoError(t, writeServerUpResult(cmd, nil, cli.ConvergeOutput{Passes: 1},
				&apiclient.ConvergenceRun{ID: "r1", State: "parked", Passes: 1, StallReason: reason},
				watchOutcome{Complete: true, Reason: watchDone}, nil))
			assert.Contains(t, out.String(), want)
		})
	}
}

// A run parked on a stop a person acts on (a usage limit, an outage,
// drafting that is off) closes with the run's own sentence, so the CI log
// names it. --json carries the sentence as stall_message.
func TestServerUpText_NamesTheStopInTheRunsWords(t *testing.T) {
	const msg = "this workspace has reached its monthly AI usage limit. Work so far is saved; it continues when the limit resets or is raised"
	run := &apiclient.ConvergenceRun{ID: "r1", State: "parked", Passes: 1, StallReason: "quota_exceeded", Error: msg}

	var text bytes.Buffer
	cmd := &cobra.Command{Use: "server-up"}
	cli.AddUpFlags(cmd)
	cmd.SetOut(&text)
	require.NoError(t, writeServerUpResult(cmd, nil, cli.ConvergeOutput{Passes: 1}, run,
		watchOutcome{Complete: true, Reason: watchDone}, nil))
	assert.Contains(t, text.String(), "Not yet up to date: this workspace has reached its monthly AI usage limit. "+
		"Work so far is saved; it continues when the limit resets or is raised (never a build failure).")

	var js bytes.Buffer
	cmd = &cobra.Command{Use: "server-up"}
	cli.AddUpFlags(cmd)
	require.NoError(t, cmd.Flags().Set("json", "true"))
	cmd.SetOut(&js)
	require.NoError(t, writeServerUpResult(cmd, nil, cli.ConvergeOutput{Passes: 1}, run,
		watchOutcome{Complete: true, Reason: watchDone}, nil))
	assert.Contains(t, js.String(), `"stall_reason":"quota_exceeded"`)
	assert.Contains(t, js.String(), `"stall_message":"this workspace has reached its monthly AI usage limit.`)
}

// A run with no stop of its own keeps its error out of the closing line: an
// ordinary park says work waits for review.
func TestServerUpText_OrdinaryParkHasNoSentence(t *testing.T) {
	var out bytes.Buffer
	cmd := &cobra.Command{Use: "server-up"}
	cli.AddUpFlags(cmd)
	cmd.SetOut(&out)
	require.NoError(t, writeServerUpResult(cmd, nil, cli.ConvergeOutput{Passes: 1},
		&apiclient.ConvergenceRun{ID: "r1", State: "parked", Passes: 1},
		watchOutcome{Complete: true, Reason: watchDone}, nil))
	assert.Contains(t, out.String(), "Not yet up to date: some languages wait for review")
}

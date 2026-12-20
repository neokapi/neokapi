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

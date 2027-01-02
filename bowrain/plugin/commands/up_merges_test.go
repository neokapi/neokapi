package commands

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host/venue/transfer"
)

// The push of a run writes what the server kept of the originals that somebody
// corrected there, and --quiet does not hide it.
func TestReportPushMerges(t *testing.T) {
	automationApp(t).Quiet = true
	kept := &transfer.PushResult{Merges: &venue.PushMerges{Kept: 1, KeptUnits: []venue.MergedUnit{{Item: "guide.md", Unit: "u1"}}}}
	report := func(pr *transfer.PushResult, asJSON bool) (stdout, stderr string) {
		var out, errs bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&out)
		cmd.SetErr(&errs)
		require.NoError(t, reportPushMerges(cmd, nil, pr, asJSON))
		return out.String(), errs.String()
	}

	stdout, stderr := report(kept, false)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "Kept 1 original that somebody corrected on the server: guide.md\n")

	stdout, stderr = report(kept, true)
	assert.JSONEq(t, `{"type":"merges","kept":1,"kept_units":[{"item":"guide.md","unit":"u1"}]}`, stdout)
	assert.Empty(t, stderr)

	for _, asJSON := range []bool{false, true} {
		stdout, stderr = report(&transfer.PushResult{}, asJSON)
		assert.Empty(t, stdout+stderr)
	}
}

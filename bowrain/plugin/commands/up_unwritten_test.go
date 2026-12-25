package commands

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/plugin/commands/output"
	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

var unwrittenFixture = []connector.UnwrittenEdition{
	{File: "docs/nb/guide.md", Block: "intro/p", Language: "nb", Reason: "unsupported: the file still holds the edition as it was before the change"},
	{File: "site/nb.json", Block: "title", Language: "nb", Reason: "unsupported: site/en.json marks block title as content an edit does not change, such as code"},
}

// The result record of a server run names each translation the pull could
// not write, with the four fields a pipeline reads, spelled in snake_case.
func TestServerUpJSONDocument_NamesTheUnwrittenTranslations(t *testing.T) {
	w := &nthWriteFailer{n: 0}
	cmd := serverUpJSONCmd(t, w)
	stream := output.NewNDJSONStream(cmd.OutOrStdout())
	run := &apiclient.ConvergenceRun{ID: "r1", State: "parked", Passes: 1}

	require.NoError(t, writeServerUpResult(cmd, stream, cli.ConvergeOutput{Passes: 1}, run,
		watchOutcome{Complete: true, Reason: watchDone}, unwrittenFixture))

	var result map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(w.buf.String()), "\n") {
		var rec map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &rec), line)
		if rec["type"] == "result" {
			result = rec
		}
	}
	require.NotNil(t, result)
	unwritten, ok := result["unwritten"].([]any)
	require.True(t, ok, "the result lists the unwritten translations: %v", result)
	require.Len(t, unwritten, 2)
	assert.Equal(t, map[string]any{
		"file": "docs/nb/guide.md", "block": "intro/p", "language": "nb",
		"reason": "unsupported: the file still holds the edition as it was before the change",
	}, unwritten[0])

	// A run that wrote everything says nothing about it.
	w = &nthWriteFailer{n: 0}
	cmd = serverUpJSONCmd(t, w)
	require.NoError(t, writeServerUpResult(cmd, output.NewNDJSONStream(cmd.OutOrStdout()), cli.ConvergeOutput{Passes: 1}, run,
		watchOutcome{Complete: true, Reason: watchDone}, nil))
	assert.NotContains(t, w.buf.String(), "unwritten")
}

// The text a person reads lists each unwritten translation on a line of its
// own, after the run's summary.
func TestServerUpText_ListsTheUnwrittenTranslations(t *testing.T) {
	var out bytes.Buffer
	cmd := &cobra.Command{Use: "server-up"}
	cli.AddUpFlags(cmd)
	cmd.SetOut(&out)

	require.NoError(t, writeServerUpResult(cmd, nil, cli.ConvergeOutput{Passes: 1},
		&apiclient.ConvergenceRun{ID: "r1", State: "parked", Passes: 1},
		watchOutcome{Complete: true, Reason: watchDone}, unwrittenFixture))

	text := out.String()
	assert.Contains(t, text, "2 translations were not written. Every other translation was written, and the next pull tries these again:")
	assert.Contains(t, text, "  docs/nb/guide.md (nb), block intro/p: unsupported: the file still holds the edition as it was before the change\n")
	assert.Contains(t, text, "  site/nb.json (nb), block title: ")
}

// `kapi pull` reports the same list, as text and under --json.
func TestPullOutput_ListsTheUnwrittenTranslations(t *testing.T) {
	out := output.PullOutput{BlocksPulled: 5, LocalesCount: 1, FilesWritten: 2, Unwritten: unwrittenFixture[:1]}

	var text bytes.Buffer
	require.NoError(t, out.FormatText(&text))
	assert.Contains(t, text.String(), "1 translation was not written. Every other translation was written, and the next pull tries these again:")
	assert.Contains(t, text.String(), "  docs/nb/guide.md (nb), block intro/p: ")

	data, err := json.Marshal(out)
	require.NoError(t, err)
	var rec map[string]any
	require.NoError(t, json.Unmarshal(data, &rec))
	assert.Equal(t, []any{map[string]any{
		"file": "docs/nb/guide.md", "block": "intro/p", "language": "nb",
		"reason": "unsupported: the file still holds the edition as it was before the change",
	}}, rec["unwritten"])

	// A pull that was served nothing still lists what it tried again.
	text.Reset()
	require.NoError(t, output.PullOutput{UpToDate: true, Unwritten: unwrittenFixture[:1]}.FormatText(&text))
	assert.Contains(t, text.String(), "Already up to date.")
	assert.Contains(t, text.String(), "1 translation was not written.")

	data, err = json.Marshal(output.PullOutput{BlocksPulled: 5})
	require.NoError(t, err)
	assert.NotContains(t, string(data), "unwritten")
}

// What a pull filled in is counted in the text and listed in the JSON.
func TestPullOutput_SaysWhatItFilledIn(t *testing.T) {
	out := output.PullOutput{FilesWritten: 1, Filled: []connector.FilledEdition{{File: "nb.json", Block: "open", Language: "nb"}}}
	var text bytes.Buffer
	require.NoError(t, out.FormatText(&text))
	assert.Contains(t, text.String(), "Filled in 1 translation your files were missing\n")
	assert.NotContains(t, text.String(), "block open")

	data, err := json.Marshal(out)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"filled":[{"file":"nb.json","block":"open","language":"nb"}]`)
	data, err = json.Marshal(output.PullOutput{BlocksPulled: 5})
	require.NoError(t, err)
	assert.NotContains(t, string(data), "filled")
}

// An unwritten translation is reported and, by default, is not a failure:
// kapi-action treats any non-zero exit as a failed run and delivers nothing.
// --fail-on-unwritten is for a pipeline that would rather stop.
func TestUnwrittenError_OnlyWithTheFlag(t *testing.T) {
	require.NoError(t, connector.UnwrittenError(unwrittenFixture, false), "by default the list is reported, not raised")
	require.NoError(t, connector.UnwrittenError(nil, true), "a pull that wrote everything is never a failure")

	err := connector.UnwrittenError(unwrittenFixture, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "2 translations were not written")
	assert.Contains(t, err.Error(), "--fail-on-unwritten")
}

// Both commands that pull declare the flag.
func TestFailOnUnwritten_IsDeclaredWhereAPullRuns(t *testing.T) {
	for _, cmd := range []*cobra.Command{upCmd, pullCmd} {
		f := cmd.Flags().Lookup("fail-on-unwritten")
		require.NotNil(t, f, "%s declares --fail-on-unwritten", cmd.Name())
		assert.Equal(t, "false", f.DefValue)
	}
	assert.Contains(t, ServerRunFlags, "fail-on-unwritten", "a server run reads it")
}

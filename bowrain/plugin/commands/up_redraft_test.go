package commands

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/neokapi/neokapi/bowrain/plugin/commands/output"
	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/project"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A local run of a connected project takes the project's
// redraft_on_contract_change from the platform, unless --redraft says.
func TestApplyProjectRedraftPolicy(t *testing.T) {
	read := func(props map[string]string, err error) {
		prev := projectSettingsReader
		projectSettingsReader = func(context.Context, *project.Project) (map[string]string, error) { return props, err }
		t.Cleanup(func() { projectSettingsReader = prev })
	}
	run := func(args ...string) (venue.RedraftPolicy, string) {
		a := automationApp(t)
		cmd := &cobra.Command{Use: "server-up"}
		cli.AddUpFlags(cmd)
		require.NoError(t, cmd.Flags().Parse(args))
		var stderr bytes.Buffer
		cmd.SetErr(&stderr)
		cmd.SetContext(t.Context())
		applyProjectRedraftPolicy(cmd, &project.Project{})
		return a.RedraftPolicy(), stderr.String()
	}

	read(map[string]string{venue.PropertyRedraftOnContractChange: "always"}, nil)
	got, _ := run()
	assert.Equal(t, venue.RedraftAlways, got)

	got, _ = run("--redraft=keep")
	assert.Empty(t, got, "--redraft wins, and the setting is not read")

	read(nil, nil)
	got, _ = run()
	assert.Equal(t, venue.RedraftAsk, got, "an unset setting is the default, ask")

	read(nil, errors.New("offline"))
	got, note := run()
	assert.Empty(t, got)
	assert.Contains(t, note, "could not read the project's redraft_on_contract_change setting (offline)")
}

// A server run of `kapi up --redraft` refuses a value the server would
// refuse before anything is pushed, and says what the server did with the
// flag, including when a server too old to read it did nothing.
func TestServerRunRedraft(t *testing.T) {
	automationApp(t)
	flags := func(args ...string) *cobra.Command {
		cmd := &cobra.Command{Use: "server-up"}
		cli.AddUpFlags(cmd)
		require.NoError(t, cmd.Flags().Parse(args))
		return cmd
	}
	_, err := serverRedraft(flags("--redraft=sometimes"))
	require.ErrorContains(t, err, "--redraft takes keep or redraft")
	got, err := serverRedraft(flags("--redraft=redraft"))
	require.NoError(t, err)
	assert.Equal(t, "redraft", got)

	report := func(redraft string, older *apiclient.ConvergenceRunOlderPrompt) string {
		cmd := flags()
		var stderr bytes.Buffer
		cmd.SetErr(&stderr)
		reportRunOlderPrompt(cmd, nil, redraft, older)
		return stderr.String()
	}
	assert.Empty(t, report("", nil), "no flag, nothing to say")
	assert.Contains(t, report("redraft", nil), "the server did not act on --redraft")
	assert.Equal(t, "4 AI translation(s) made with an older prompt are translated again.\n",
		report("redraft", &apiclient.ConvergenceRunOlderPrompt{Decision: "redraft", Count: 4}))
	assert.Equal(t, "Kept 2 AI translation(s) made with an older prompt.\n",
		report("keep", &apiclient.ConvergenceRunOlderPrompt{Decision: "keep", Count: 2}))
	assert.Empty(t, report("keep", &apiclient.ConvergenceRunOlderPrompt{Decision: "keep"}))

	var out bytes.Buffer
	reportRunOlderPrompt(flags(), output.NewNDJSONStream(&out), "keep", &apiclient.ConvergenceRunOlderPrompt{Decision: "keep", Count: 2})
	assert.JSONEq(t, `{"type":"older_prompt","decision":"keep","count":2,"applied":true}`, out.String())
}

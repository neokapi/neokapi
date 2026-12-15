package commands

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/venue"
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

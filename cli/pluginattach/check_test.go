package pluginattach

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/plugin/manifest"
	"github.com/neokapi/neokapi/host/pluginhost"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The Check hook runs before a plugin command is dispatched, under every
// spelling of it, and its error refuses the command. The plugin has no binary,
// so a command that got past the hook fails to start one.
func TestAttachCommands_CheckRunsBeforeDispatch(t *testing.T) {
	const name = "checked"
	host := pluginhost.NewHost([]*pluginhost.Plugin{{
		Dir:        t.TempDir(),
		BinaryPath: filepath.Join(t.TempDir(), "absent"),
		Manifest: &manifest.Manifest{
			ManifestVersion: "1", Plugin: name, Version: "0.0.0", Binary: "absent",
			Capabilities: manifest.Capabilities{Commands: []manifest.Command{
				{Name: "push"},
				{Name: "stream", Subcommands: []manifest.Subcommand{{Name: "list"}}},
			}},
		},
	}}, nil)
	refusal := errors.New("refused by the check")

	for _, tc := range []struct {
		argv []string
		verb string
		args []string
	}{
		{[]string{"push", "-p", "x"}, "push", []string{"-p", "x"}},
		{[]string{name, "push", "-p", "x"}, "push", []string{"-p", "x"}},
		{[]string{"stream", "list", "-p", "x"}, "stream", []string{"-p", "x"}},
	} {
		var gotVerb string
		var gotArgs []string
		root := &cobra.Command{Use: "kapi", SilenceUsage: true, SilenceErrors: true}
		AttachCommandsWithOptions(root, host, AttachOptions{
			Check: func(route *pluginhost.CommandRoute, args []string) error {
				gotVerb, gotArgs = route.Command.Name, args
				return refusal
			},
		})
		root.SetArgs(tc.argv)
		require.ErrorIs(t, root.Execute(), refusal, "%v", tc.argv)
		assert.Equal(t, tc.verb, gotVerb)
		assert.Equal(t, tc.args, gotArgs)
	}
}

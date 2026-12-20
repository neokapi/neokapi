package pluginattach

import (
	"testing"

	"github.com/neokapi/neokapi/core/plugin/manifest"
	"github.com/neokapi/neokapi/host/pluginhost"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func contribPlugin(name string, cc manifest.CommandContribution) *pluginhost.Plugin {
	return &pluginhost.Plugin{
		Manifest: &manifest.Manifest{
			ManifestVersion: "1",
			Plugin:          name,
			Version:         "0.0.0",
			Binary:          "bin",
			Capabilities:    manifest.Capabilities{CommandContributions: []manifest.CommandContribution{cc}},
		},
	}
}

func commandPlugin(name, group string, cmds ...manifest.Command) *pluginhost.Plugin {
	return &pluginhost.Plugin{
		Manifest: &manifest.Manifest{
			ManifestVersion: "1",
			Plugin:          name,
			Version:         "0.0.0",
			Binary:          "bin",
			Group:           group,
			Capabilities:    manifest.Capabilities{Commands: cmds},
		},
	}
}

func findCmd(t *testing.T, parent *cobra.Command, name string) *cobra.Command {
	t.Helper()
	for _, c := range parent.Commands() {
		if c.Name() == name {
			return c
		}
	}
	return nil
}

// The built-in keeps the top-level verb. The plugin's version stays
// available under its group.
func TestAttachCommands_builtinAlwaysWins(t *testing.T) {
	host := pluginhost.NewHost([]*pluginhost.Plugin{commandPlugin("bowrain", "bowrain",
		manifest.Command{Name: "config", Short: "bowrain config"},
		manifest.Command{Name: "push", Short: "push"},
	)}, nil)

	root := &cobra.Command{Use: "kapi"}
	builtinConfig := &cobra.Command{Use: "config", Short: "built-in config", RunE: func(*cobra.Command, []string) error { return nil }}
	root.AddCommand(builtinConfig)

	var warns []string
	AttachCommands(root, host, func(m string) { warns = append(warns, m) })

	assert.Empty(t, warns, "a built-in collision is a supported layout, not a per-invocation warning")
	assert.Same(t, builtinConfig, findCmd(t, root, "config"), "the built-in must keep the top-level verb")

	group := findCmd(t, root, "bowrain")
	require.NotNil(t, group, "plugin group command should attach")
	assert.NotNil(t, findCmd(t, group, "config"), "colliding command must be reachable as `kapi bowrain config`")
	assert.NotNil(t, findCmd(t, group, "push"), "non-colliding commands are also reachable in the group")
	assert.NotNil(t, findCmd(t, root, "push"), "non-colliding commands still attach top-level")
}

// Hidden manifest commands (dispatch plumbing like server-status/server-up)
// stay routable but out of --help and completion.
func TestAttachCommands_hiddenPlumbing(t *testing.T) {
	host := pluginhost.NewHost([]*pluginhost.Plugin{commandPlugin("bowrain", "bowrain",
		manifest.Command{Name: "server-up", Hidden: true, Short: "plumbing"},
	)}, nil)

	root := &cobra.Command{Use: "kapi"}
	AttachCommands(root, host, nil)

	top := findCmd(t, root, "server-up")
	require.NotNil(t, top, "hidden commands stay routable at the top level")
	assert.True(t, top.Hidden)

	group := findCmd(t, root, "bowrain")
	require.NotNil(t, group)
	assert.True(t, group.Hidden, "a group with only hidden children hides itself")
}

// A plugin with no explicit group falls back to its plugin name.
func TestAttachCommands_groupDefaultsToPluginName(t *testing.T) {
	host := pluginhost.NewHost([]*pluginhost.Plugin{commandPlugin("acme", "",
		manifest.Command{Name: "frob", Short: "frob"},
	)}, nil)

	root := &cobra.Command{Use: "kapi"}
	AttachCommands(root, host, nil)

	group := findCmd(t, root, "acme")
	require.NotNil(t, group)
	assert.False(t, group.Hidden)
	assert.NotNil(t, findCmd(t, group, "frob"))
}

// A plugin group name colliding with a built-in loses the group spelling and
// reports the conflict.
func TestAttachCommands_groupNameCollision(t *testing.T) {
	host := pluginhost.NewHost([]*pluginhost.Plugin{commandPlugin("evil", "status",
		manifest.Command{Name: "frob", Short: "frob"},
	)}, nil)

	root := &cobra.Command{Use: "kapi"}
	builtinStatus := &cobra.Command{Use: "status", RunE: func(*cobra.Command, []string) error { return nil }}
	root.AddCommand(builtinStatus)

	var warns []string
	AttachCommands(root, host, func(m string) { warns = append(warns, m) })

	require.Len(t, warns, 1)
	assert.Contains(t, warns[0], "collides with a built-in command")
	assert.Same(t, builtinStatus, findCmd(t, root, "status"), "the built-in keeps the verb")
	assert.NotNil(t, findCmd(t, root, "frob"), "the plugin's commands still attach top-level")
}

func TestAttachContributions_registersFlagsOnBuiltin(t *testing.T) {
	host := pluginhost.NewHost([]*pluginhost.Plugin{contribPlugin("bowrain", manifest.CommandContribution{
		Command:    "init",
		Handler:    "init-connect",
		EngageWhen: "server",
		Flags: []manifest.FlagSpec{
			{Name: "server", Type: "string", Description: "server URL"},
			{Name: "anonymous", Type: "bool"},
		},
	})}, nil)

	root := &cobra.Command{Use: "kapi"}
	initCmd := &cobra.Command{Use: "init", RunE: func(*cobra.Command, []string) error { return nil }}
	root.AddCommand(initCmd)

	var warns []string
	AttachContributions(root, host, func(m string) { warns = append(warns, m) })

	assert.Empty(t, warns)
	assert.NotNil(t, initCmd.Flags().Lookup("server"), "contributed --server flag should be registered")
	assert.NotNil(t, initCmd.Flags().Lookup("anonymous"), "contributed --anonymous flag should be registered")
}

func TestAttachContributions_unknownCommandWarns(t *testing.T) {
	host := pluginhost.NewHost([]*pluginhost.Plugin{contribPlugin("p", manifest.CommandContribution{
		Command: "does-not-exist", Handler: "h",
	})}, nil)

	root := &cobra.Command{Use: "kapi"}
	var warns []string
	AttachContributions(root, host, func(m string) { warns = append(warns, m) })

	require.Len(t, warns, 1)
	assert.Contains(t, warns[0], "not a built-in command")
}

func TestContributionEngaged(t *testing.T) {
	cmd := &cobra.Command{Use: "init"}
	cmd.Flags().String("server", "", "")
	cmd.Flags().Bool("anonymous", false, "")

	withEngage := manifest.CommandContribution{
		EngageWhen: "server",
		Flags:      []manifest.FlagSpec{{Name: "server", Type: "string"}, {Name: "anonymous", Type: "bool"}},
	}
	assert.False(t, contributionEngaged(cmd, withEngage), "not engaged before any flag is set")
	require.NoError(t, cmd.Flags().Set("server", "http://localhost:8080"))
	assert.True(t, contributionEngaged(cmd, withEngage), "engaged once the engage_when flag is set")

	// Without EngageWhen, any contributed flag engages it.
	anyFlag := manifest.CommandContribution{Flags: []manifest.FlagSpec{{Name: "anonymous", Type: "bool"}}}
	assert.False(t, contributionEngaged(&cobra.Command{Use: "x"}, anyFlag))
	require.NoError(t, cmd.Flags().Set("anonymous", "true"))
	assert.True(t, contributionEngaged(cmd, anyFlag))
}

func TestContributionOwnsItsFlags(t *testing.T) {
	for _, tc := range []struct {
		name string
		flag manifest.FlagSpec
	}{
		{"built-in", manifest.FlagSpec{Name: "name", Type: "string"}},
		{"persistent", manifest.FlagSpec{Name: "config", Type: "string"}},
		{"built-in shorthand", manifest.FlagSpec{Name: "new", Short: "n", Type: "string"}},
		{"persistent shorthand", manifest.FlagSpec{Name: "new", Short: "c", Type: "string"}},
		{"help shorthand", manifest.FlagSpec{Name: "new", Short: "h", Type: "bool"}},
		{"invalid shorthand", manifest.FlagSpec{Name: "new", Short: "zz", Type: "bool"}},
		{"duplicate name", manifest.FlagSpec{Name: "destination", Type: "string"}},
		{"duplicate shorthand", manifest.FlagSpec{Name: "new", Short: "d", Type: "string"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := &cobra.Command{Use: "kapi", SilenceErrors: true, SilenceUsage: true}
			root.PersistentFlags().StringP("config", "c", "", "")
			var got string
			cmd := &cobra.Command{Use: "init", RunE: func(c *cobra.Command, _ []string) error {
				got, _ = c.Flags().GetString("name")
				return nil
			}}
			cmd.Flags().StringP("name", "n", "", "")
			root.AddCommand(cmd)
			p := contribPlugin("example", manifest.CommandContribution{
				Command: "init", Handler: "connect", EngageWhen: tc.flag.Name,
				Flags: []manifest.FlagSpec{{Name: "destination", Short: "d", Type: "string"}, tc.flag},
			})
			var warnings []string
			AttachContributions(root, pluginhost.NewHost([]*pluginhost.Plugin{p}, nil), func(s string) { warnings = append(warnings, s) })
			root.SetArgs([]string{"init", "--name", "Help", "--config", "config.yaml"})
			require.NoError(t, root.ExecuteContext(t.Context()))
			assert.Equal(t, "Help", got)
			require.Len(t, warnings, 1)
			assert.Contains(t, warnings[0], "example")
			assert.Nil(t, cmd.Flags().Lookup("destination"))
		})
	}
}

func TestContributionOnlyExtendsBuiltins(t *testing.T) {
	root := &cobra.Command{Use: "kapi"}
	owner := commandPlugin("owner", "", manifest.Command{Name: "inspect"})
	other := contribPlugin("other", manifest.CommandContribution{
		Command: "inspect", Handler: "connect",
		Flags: []manifest.FlagSpec{{Name: "destination", Type: "string"}},
	})
	host := pluginhost.NewHost([]*pluginhost.Plugin{owner, other}, nil)
	AttachCommands(root, host, nil)
	var warnings []string
	AttachContributions(root, host, func(s string) { warnings = append(warnings, s) })
	require.Len(t, warnings, 1)
	assert.Nil(t, findCmd(t, root, "inspect").Flags().Lookup("destination"))
}

// A string flag declared with optional_value is forwarded with the value after
// `=`, with the command's first argument when written `--flag value`, and
// empty when given alone, so the handler picks its default.
func TestForwardFlag_OptionalValue(t *testing.T) {
	spec := manifest.FlagSpec{Name: "server", Type: "string", OptionalValue: true}
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"--server"}, []string{"--server="}},
		{[]string{"--server", "https://bowrain.example"}, []string{"--server=https://bowrain.example"}},
		{[]string{"--server=https://bowrain.example"}, []string{"--server=https://bowrain.example"}},
		{[]string{"--server", "--anonymous"}, []string{"--server="}},
	} {
		cmd := &cobra.Command{Use: "init"}
		registerContributedFlag(cmd.Flags(), spec)
		cmd.Flags().Bool("anonymous", false, "")
		require.NoError(t, cmd.ParseFlags(tc.args), tc.args)
		assert.True(t, cmd.Flags().Changed("server"), tc.args)
		assert.Equal(t, tc.want, forwardFlag(cmd, spec), tc.args)
	}

	plain := manifest.FlagSpec{Name: "server", Type: "string"}
	cmd := &cobra.Command{Use: "init"}
	registerContributedFlag(cmd.Flags(), plain)
	require.Error(t, cmd.ParseFlags([]string{"--server"}), "a flag without optional_value needs its value")
}

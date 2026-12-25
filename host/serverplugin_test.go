package host

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/plugin/manifest"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/project/projecttest"
	"github.com/neokapi/neokapi/core/version"
	"github.com/neokapi/neokapi/host/pluginhost"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stalePluginHost is the plugin host of a kapi that reads `server:` beside a
// bowrain plugin whose manifest declares the recipe key `bowrain:`.
func stalePluginHost(t *testing.T) (*pluginhost.Host, *serverUpStub) {
	t.Helper()
	stub := newServerUpStub(t)
	p := stub.host.CommandRoute(serverUpCommand).Plugin
	p.Manifest.Plugin = "bowrain"
	p.Manifest.Version = "1.5.0-rc8"
	p.Source.Order = pluginhost.UserSourceOrder
	p.Manifest.Capabilities.Commands = append(p.Manifest.Capabilities.Commands,
		manifest.Command{Name: "push"}, manifest.Command{Name: "auth"})
	p.Manifest.Capabilities.SchemaExtensions = []manifest.SchemaExtension{
		{Name: "bowrain", Scope: "project", Group: "bowrain", Venue: true},
		{Name: "automations", Scope: "project", Group: "bowrain", DependsOn: "bowrain"},
	}
	require.NoError(t, p.Manifest.Validate())
	return pluginhost.NewHost([]*pluginhost.Plugin{p}, nil), stub
}

// undecodedServerRecipe is a connected recipe in a kapi where no installed
// plugin registered the `server:` key.
func undecodedServerRecipe(t *testing.T) string {
	t.Helper()
	recipe := newVenueTestProject(t, true)
	projecttest.ResetExtensions()
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)
	_, decoded := proj.Venue()
	require.False(t, decoded, "sanity: nothing decodes the block here")
	return recipe
}

func setKapiVersion(t *testing.T, v string) {
	t.Helper()
	was := version.Version
	version.Version = v
	t.Cleanup(func() { version.Version = was })
}

// A connected project whose server no installed plugin serves is refused,
// with the plugin and the version to install, on the embedded surface and in
// the decision the command reads.
func TestUpVenue_NoPluginServesAConnectedProject(t *testing.T) {
	setKapiVersion(t, "1.5.0-rc9")
	for _, tc := range []struct {
		name  string
		stale bool
		want  []string
	}{
		{"the plugin reads an older recipe key", true, []string{
			"bowrain plugin 1.5.0-rc8", "does not read the `server:` block of kapi.yaml", "it reads `bowrain:`",
			"kapi plugin install bowrain@1.5.0-rc9 --channel beta",
		}},
		{"no plugin is installed", false, []string{
			"is not installed", "kapi plugin install bowrain@1.5.0-rc9 --channel beta", "brew install neokapi/tap/bowrain-cli-beta",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recipe := undecodedServerRecipe(t)
			a := &App{}
			a.SourceLang = "en"
			var stub *serverUpStub
			if tc.stale {
				a.PluginHost, stub = stalePluginHost(t)
			}

			_, err := a.RunUpDispatch(t.Context(), recipe, "", UpOptions{MaxPasses: 1, NoChecks: true})
			require.Error(t, err, "the run does not fall back to this machine")
			for _, want := range append(tc.want, "--local") {
				require.ErrorContains(t, err, want)
			}
			assert.Equal(t, ExitUsage, ExitCode(nil, err))

			_, err = a.ResolveUpVenue(recipe, UpVenueOptions{ForceServer: true})
			require.Error(t, err)
			for _, want := range tc.want {
				require.ErrorContains(t, err, want, "--server names the plugin, not a missing server block")
			}

			plan, err := a.ResolveUpVenue(recipe, UpVenueOptions{Plan: true})
			require.NoError(t, err, "a plan runs nothing")
			assert.Equal(t, UpVenueLocal, plan.Venue)

			// Asked for, the loop runs here and says the results stay here.
			var log bytes.Buffer
			out, err := a.RunUpDispatch(t.Context(), recipe, "", UpOptions{MaxPasses: 1, NoChecks: true, Local: true, LogWriter: &log})
			require.NoError(t, err)
			require.NotNil(t, out)
			assert.Contains(t, log.String(), "its results are not pushed to the server")
			if stub != nil {
				assert.Nil(t, stub.dispatchedArgs(t), "a plugin that cannot read the server is handed no run")
			}
		})
	}
}

// Every reader of the server binding sees a connected project, decoded or not.
func TestServerBinding_AnUndecodedBlockStillConnects(t *testing.T) {
	recipe := undecodedServerRecipe(t)
	binding, ok := recipeServerBinding(recipe)
	require.True(t, ok)
	assert.Equal(t, project.VenueBinding{Key: "server", URL: "https://bowrain.example/ws/venue-test", Converge: "manual"}, binding)

	a := &App{}
	_, err := a.Redraft(t.Context(), recipe, RedraftRequest{})
	require.ErrorContains(t, err, "this project converges on the server")

	_, ok = recipeServerBinding(newVenueTestProject(t, false))
	assert.False(t, ok, "a recipe with no block connects nowhere")
}

// The recycle pass fills nothing in a connected project, whose content memory
// is the server's, whether or not a plugin serves it.
func TestRecycleExactMatches_ConnectedProjectRunsNothing(t *testing.T) {
	recipe := undecodedServerRecipe(t)
	a := &App{}
	res, err := a.RecycleExactMatches(t.Context(), recipe, "en", RecycleOptions{})
	require.NoError(t, err)
	assert.Equal(t, RecycleResult{}, res)
}

// A verb that works with the project's server is refused before a plugin that
// cannot read the server block is started. Other verbs and help pass.
func TestCheckServerPlugin(t *testing.T) {
	setKapiVersion(t, "1.5.0-rc9")
	recipe := undecodedServerRecipe(t)
	local := filepath.Join(t.TempDir(), project.RecipeFileName)
	require.NoError(t, os.WriteFile(local, []byte("version: v1\nname: Local\n"), 0o644))
	ph, _ := stalePluginHost(t)
	a := &App{PluginHost: ph}

	for _, args := range [][]string{{"-p", recipe}, {"--project=" + recipe, "--force"}, {"--force", "src", "-p", recipe}} {
		err := a.CheckServerPlugin(ph.CommandRoute("push"), args)
		require.ErrorContains(t, err, "`kapi push` works with the server", "%v", args)
		require.ErrorContains(t, err, "bowrain@1.5.0-rc9")
	}
	require.NoError(t, a.CheckServerPlugin(ph.CommandRoute("push"), []string{"-p", recipe, "--help"}))
	require.NoError(t, a.CheckServerPlugin(ph.CommandRoute("push"), []string{"-p", local}), "no server block")
	require.NoError(t, a.CheckServerPlugin(ph.CommandRoute("push"), nil), "no project: the plugin reports it")
	require.NoError(t, a.CheckServerPlugin(ph.CommandRoute("auth"), []string{"-p", recipe}), "signing in needs no project")

	ph.CommandRoute("push").Plugin.Manifest.Capabilities.SchemaExtensions[0].Name = "server"
	require.NoError(t, a.CheckServerPlugin(ph.CommandRoute("push"), []string{"-p", recipe}), "the plugin reads the block")
}

// `kapi push -p <project>` with no plugin installed names the plugin: cobra
// parsed no flag of the unknown verb, so -p is read from its arguments.
func TestResolveMissingPluginCommand_ReadsTheProjectFlag(t *testing.T) {
	recipe := undecodedServerRecipe(t)
	handled, err := (&App{}).ResolveMissingPluginCommand(NewEnvCommand(context.Background(), "kapi"), "push",
		[]string{"-p", recipe}, MissingPluginOptions{IsTTYFn: func() bool { return false }})
	require.True(t, handled)
	require.ErrorContains(t, err, "comes from the bowrain plugin, which is not installed")
}

func TestReleaseOf(t *testing.T) {
	for in, want := range map[string]string{
		"1.5.0":                          "1.5.0",
		"v1.5.0-rc9":                     "1.5.0-rc9",
		"v1.5.0-rc9-39-g0d4983380":       "1.5.0-rc9",
		"1.4.0-12-gabcdef0-dirty":        "1.4.0",
		"v1.5.0-rc9-39-g0d4983380-dirty": "1.5.0-rc9",
		"dev":                            "",
		"0d4983380":                      "",
		"1.5.0-something":                "",
	} {
		got, ok := releaseOf(in)
		assert.Equal(t, want, got, in)
		assert.Equal(t, want != "", ok, in)
	}
}

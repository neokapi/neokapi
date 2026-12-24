package main

import (
	"os"
	"testing"

	"github.com/neokapi/neokapi/bowrain/plugin/commands"
	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/plugin/manifest"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/venue/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The no-shadowing rule (strategy: 2026-07-product-surface, Option A):
// installing this plugin must never change what an existing kapi verb means.
// A manifest command may collide with a built-in only when that is a
// deliberate group-scoped surface (reachable as `kapi bowrain <verb>`, with
// the built-in keeping the top-level verb), and dispatch plumbing consumed
// by built-ins must be hidden. This test makes any new collision a conscious
// decision instead of a silent override.
func TestManifestNeverShadowsBuiltins(t *testing.T) {
	data, err := os.ReadFile("manifest.json")
	require.NoError(t, err)
	m, err := manifest.Parse(data)
	require.NoError(t, err)

	builtins := map[string]bool{}
	for _, c := range cli.KapiCommandSet(app) {
		builtins[c.Name()] = true
	}
	require.True(t, builtins["up"], "sanity: the built-in command set should be populated")

	// Verbs deliberately group-scoped: the built-in keeps the top level and
	// the plugin's version lives under `kapi bowrain <verb>`. Grow this list
	// only with a matching docs update.
	groupScoped := map[string]bool{
		"config": true, // built-in: app config (+ positional recipe keys); plugin: --global bowrain.yaml
	}

	for _, c := range m.Capabilities.Commands {
		if c.Hidden {
			assert.False(t, builtins[c.Name],
				"hidden plumbing %q must not reuse a built-in verb; pick a distinct name (server-*)", c.Name)
			continue
		}
		if builtins[c.Name] {
			assert.True(t, groupScoped[c.Name],
				"command %q collides with a built-in kapi verb without being on the acknowledged group-scoped list: plugins extend kapi, they never override it", c.Name)
		}
	}

	// The plumbing consumed by built-ins must stay declared and hidden:
	// kapi status shells server-status, kapi up dispatches server-up.
	plumbing := map[string]bool{}
	for _, c := range m.Capabilities.Commands {
		if c.Hidden {
			plumbing[c.Name] = true
		}
	}
	assert.True(t, plumbing["server-status"], "kapi status depends on the hidden server-status plumbing")
	assert.True(t, plumbing["server-up"], "kapi up's server venue depends on the hidden server-up plumbing")
	assert.True(t, plumbing["server-ls"], "kapi ls's sync column depends on the hidden server-ls plumbing")
}

// kapi carries a compiled-in hint table (host.PluginHint) naming the verbs this
// plugin provides, so that typing one of them without the plugin installed
// yields an install offer instead of cobra's bare "unknown command". When the
// plugin is absent, kapi cannot read this manifest, so the table is
// hand-written, and this test keeps it in step.
//
// The table must hold exactly the verbs that would surface as unknown: visible
// commands that no built-in already owns. Hidden plumbing never gets typed, and
// a group-scoped verb (config) resolves to the built-in, so neither belongs.
func TestPluginHintMatchesManifestVerbs(t *testing.T) {
	data, err := os.ReadFile("manifest.json")
	require.NoError(t, err)
	m, err := manifest.Parse(data)
	require.NoError(t, err)

	builtins := map[string]bool{}
	for _, c := range cli.KapiCommandSet(app) {
		builtins[c.Name()] = true
	}
	require.True(t, builtins["up"], "sanity: the built-in command set should be populated")

	var want []string
	for _, c := range m.Capabilities.Commands {
		if c.Hidden || builtins[c.Name] {
			continue
		}
		want = append(want, c.Name)
	}
	require.NotEmpty(t, want, "sanity: the plugin should contribute at least one top-level verb")

	hint, ok := host.PluginHintFor("bowrain")
	require.True(t, ok, "kapi must carry a plugin hint for bowrain")
	assert.ElementsMatch(t, want, hint.Verbs,
		"host.pluginHints for bowrain has drifted from manifest.json; update the table in host/missingplugin.go")
	assert.Subset(t, hint.Verbs, hint.ServerVerbs, "a server verb is one of the plugin's verbs")
	assert.Equal(t, schema.VenueKey, hint.RecipeKey,
		"the hint's recipe key must be the top-level block this plugin's schema extension owns")

	// Every declared schema extension group belongs to this plugin, so the
	// hinted key must really be one of them.
	var groups []string
	for _, ext := range m.Capabilities.SchemaExtensions {
		groups = append(groups, ext.Name)
	}
	assert.Contains(t, groups, hint.RecipeKey)
}

// kapi dispatches the manifest's commands and contribution handlers to the
// `command` subtree, so each of them must be a command there. kapi's own verbs
// stay in kapi: a copy here would be reachable by nobody.
func TestCommandSubtreeServesTheManifest(t *testing.T) {
	data, err := os.ReadFile("manifest.json")
	require.NoError(t, err)
	m, err := manifest.Parse(data)
	require.NoError(t, err)

	subtree, _, err := rootCmd.Find([]string{"command"})
	require.NoError(t, err)
	served := map[string]bool{}
	for _, c := range subtree.Commands() {
		served[c.Name()] = true
	}
	for _, c := range m.Capabilities.Commands {
		assert.True(t, served[c.Name], "manifest command %q has no handler", c.Name)
	}
	for _, cc := range m.Capabilities.CommandContributions {
		assert.True(t, served[cc.Handler], "contribution handler %q is no command", cc.Handler)
	}
	for _, name := range []string{"run", "extract", "merge", "flows", "tools", "formats", "terms", "memory"} {
		assert.False(t, served[name], "%q is kapi's own command", name)
		assert.Error(t, subtree.ValidateArgs([]string{name}), "an unknown command must be refused")
	}
}

// The manifest declares, for server-up, exactly the flags a server run
// reads: kapi up forwards a server run those and refuses every other flag
// before it dispatches.
func TestManifestDeclaresTheServerRunFlags(t *testing.T) {
	data, err := os.ReadFile("manifest.json")
	require.NoError(t, err)
	m, err := manifest.Parse(data)
	require.NoError(t, err)
	var declared []string
	for _, c := range m.Capabilities.Commands {
		if c.Name == "server-up" {
			for _, f := range c.Flags {
				declared = append(declared, f.Name)
			}
		}
	}
	assert.ElementsMatch(t, commands.ServerRunFlags, declared)
}

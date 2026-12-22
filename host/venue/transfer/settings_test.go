package transfer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBuildPushContext_CarriesRecipeSettings pins that every push route carries
// the recipe's project settings, resolved: an unset key travels as its default,
// so a recipe that drops a setting returns the venue to the default.
func TestBuildPushContext_CarriesRecipeSettings(t *testing.T) {
	build := func(t *testing.T, defaults coreproj.Defaults, server *bproject.ServerSpec) venue.ProjectSettings {
		t.Helper()
		defaults.SourceLanguage = "en"
		proj, err := bproject.InitProject(t.Context(), t.TempDir(), &bproject.Recipe{
			Defaults: defaults,
			Server:   server,
		})
		require.NoError(t, err)
		pushCtx, _, err := BuildPushContext(t.Context(), &host.App{}, proj, false)
		require.NoError(t, err)
		require.NotNil(t, pushCtx)
		return pushCtx.Settings
	}

	t.Run("declared", func(t *testing.T) {
		got := build(t,
			coreproj.Defaults{TranslateAfter: "established", FrozenLanguages: []model.LocaleID{"nb"}, TargetLanguages: []model.LocaleID{"qpa", "de-de"}},
			&bproject.ServerSpec{URL: "https://bowrain.example.com/team/proj", Converge: "manual"})
		assert.Equal(t, venue.ProjectSettings{
			venue.SettingConvergePolicy:  "manual",
			venue.SettingTranslateAfter:  "established",
			venue.SettingTermRules:       "",
			venue.SettingFrozenLanguages: "nb",
			venue.SettingTargetLanguages: "qpa,de-DE",
		}, got)
	})

	t.Run("unset travels as the default", func(t *testing.T) {
		got := build(t, coreproj.Defaults{},
			&bproject.ServerSpec{URL: "https://bowrain.example.com/team/proj"})
		assert.Equal(t, venue.ProjectSettings{
			venue.SettingConvergePolicy:  "on-push",
			venue.SettingTranslateAfter:  "written",
			venue.SettingTermRules:       "",
			venue.SettingFrozenLanguages: "",
			venue.SettingTargetLanguages: "",
		}, got)
	})

	t.Run("term rules travel encoded", func(t *testing.T) {
		rules := []any{map[string]any{"term": "billing period", "replacement": "période de facturation"}}
		got := build(t, coreproj.Defaults{Tools: map[string]map[string]any{"term-check": {"term_rules": rules}}},
			&bproject.ServerSpec{URL: "https://bowrain.example.com/team/proj"})
		want, err := profile.RecipeTermRules{All: []profile.TermRule{
			{Term: "billing period", Replacement: "période de facturation"},
		}}.Encode()
		require.NoError(t, err)
		assert.Equal(t, want, got[venue.SettingTermRules])
	})

	t.Run("no venue binding carries none", func(t *testing.T) {
		assert.Nil(t, build(t, coreproj.Defaults{TranslateAfter: "none"}, nil))
	})
}

// TestBuildPushContext_CarriesTheGovernanceDocument pins that a push carries
// the recipe's governance part as one document, which resolves as the recipe
// does and leaves out the platform block.
func TestBuildPushContext_CarriesTheGovernanceDocument(t *testing.T) {
	proj, err := bproject.InitProject(t.Context(), t.TempDir(), &bproject.Recipe{
		Defaults: coreproj.Defaults{SourceLanguage: "en"},
		Profiles: map[string]coreproj.Profile{"app": {Channels: []coreproj.Channel{{ID: "mobile", Surface: "phone", Modality: "screen"}}}},
		Collections: []coreproj.Collection{{Name: "ui", Channel: "app/mobile", Content: []coreproj.ContentItem{{
			Path: "ui/*.json",
		}}}},
		Server: &bproject.ServerSpec{URL: "https://bowrain.example.com/team/proj"},
	})
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(proj.Root, "ui"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(proj.Root, "ui", coreproj.ContextFileName), []byte("kind: button\nmax_chars: 50\n"), 0o600))
	require.NoError(t, proj.Recipe.LoadContextFilesAt(proj.Root))
	pushCtx, _, err := BuildPushContext(t.Context(), &host.App{}, proj, false)
	require.NoError(t, err)
	require.NotEmpty(t, pushCtx.Governance)
	assert.NotContains(t, string(pushCtx.Governance), "bowrain.example.com", "the platform block stays out")

	held, err := coreproj.DecodeGovernance(pushCtx.Governance)
	require.NoError(t, err)
	rc, err := held.ResolveGovernanceFor(coreproj.GovernancePoint{Path: "ui/a.json"})
	require.NoError(t, err)
	assert.Equal(t, 50, rc.Constraints.MaxChars, "the folder's context file travels")
	assert.Equal(t, "button", rc.Constraints.Kind)
	assert.Equal(t, "phone", rc.Constraints.Surface, "and the channel's surface")
}

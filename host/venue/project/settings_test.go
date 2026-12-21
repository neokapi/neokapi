package project

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host/venue/schema"
)

// A push carries the recipe's frozen languages, normalized, sorted and
// comma-joined, and an empty value when the recipe declares none, so a recipe
// that drops them returns the venue to none.
func TestProjectSettingsCarryFrozenLanguages(t *testing.T) {
	load := func(t *testing.T, defaults string) *Recipe {
		t.Helper()
		path := filepath.Join(t.TempDir(), "kapi.yaml")
		src := "version: v1\nname: docs\ndefaults:\n  source_language: en\n  target_languages: [qpa]\n" + defaults +
			"server:\n  url: https://bowrain.example.com/team/proj\n"
		require.NoError(t, os.WriteFile(path, []byte(src), 0o644))
		r, err := LoadRecipe(path)
		require.NoError(t, err)
		return r
	}

	s, err := load(t, "  frozen_languages: [nb, de-de]\n").ProjectSettings(t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, "de-DE,nb", s[venue.SettingFrozenLanguages])

	s, err = load(t, "").ProjectSettings(t.TempDir())
	require.NoError(t, err)
	v, ok := s[venue.SettingFrozenLanguages]
	assert.True(t, ok, "the setting is sent when the recipe declares none")
	assert.Empty(t, v)
}

// A converge policy changed on the venue reaches the recipe as a pending
// change to server.converge. Once a pull writes it, the push carries the
// venue's value, so the checkout's settings match the head again.
func TestAPulledConvergeChangeIsWhatThePushCarries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kapi.yaml")
	src := "version: v1\nname: docs\ndefaults:\n  source_language: en\n  target_languages: [fr]\n" +
		"server:\n  url: https://bowrain.example.com/team/proj\n"
	require.NoError(t, os.WriteFile(path, []byte(src), 0o644))

	raw, err := json.Marshal("manual")
	require.NoError(t, err)
	_, err = coreproj.Edit(t.Context(), path, coreproj.LoadOptions{SkipRequiresCheck: true}, func(p *coreproj.KapiProject) error {
		_, err := coreproj.SetField(p, schema.VenueKey+".converge", raw)
		return err
	})
	require.NoError(t, err)

	r, err := LoadRecipe(path)
	require.NoError(t, err)
	s, err := r.ProjectSettings(t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, "manual", s[venue.SettingConvergePolicy])
	assert.Equal(t, "https://bowrain.example.com/team/proj", r.Server.URL)
}

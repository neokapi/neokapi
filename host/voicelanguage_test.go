package host

import (
	"os"
	"testing"

	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A translation is drafted in the voice of its language: what the voice sets
// under `locales` for Norwegian holds for a draft into Norwegian and for no
// other language.
func TestResolveBindings_VoiceOfTheTargetLanguage(t *testing.T) {
	recipe, root := governedProject(t, "")
	require.NoError(t, os.WriteFile(layoutVoicePath(t, root), []byte(`id: house
name: House Style
tone:
  formality: neutral
locales:
  nb:
    formality: casual
`), 0o644))
	readContextAt(t, recipe)

	proj, err := project.Load(recipe)
	require.NoError(t, err)
	a := &App{}
	formality := func(lang string) string {
		b, err := a.resolveBindingsFor(bindingsCmd(t, recipe), proj, recipe, project.GovernancePoint{}, lang)
		require.NoError(t, err)
		require.NotNil(t, b)
		var p *profile.VoiceProfile = b.profile
		require.NotNil(t, p)
		return p.Tone.Formality
	}
	assert.Equal(t, "neutral", formality("fr"))
	assert.Equal(t, "casual", formality("nb"))
}

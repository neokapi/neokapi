package transfer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newBareProject scaffolds a project whose recipe lists only bare entries and
// binds the voice under defaults, with the Acme Voice profile in its store.
func newBareProject(t *testing.T, bound string) (*host.App, *bproject.Project) {
	t.Helper()
	app := &host.App{}
	root := t.TempDir()
	voice := filepath.Join(root, coreproj.RelStatePath(coreproj.ProfilesDirName, "kapi", "voice.yaml"))
	require.NoError(t, os.MkdirAll(filepath.Dir(voice), 0o755))
	require.NoError(t, os.WriteFile(voice, []byte("name: Acme Voice\ntone:\n  formality: neutral\n"), 0o644))

	recipe := &bproject.Recipe{
		Defaults: coreproj.Defaults{
			SourceLanguage:  "en",
			TargetLanguages: []model.LocaleID{"fr"},
			Voice:           &coreproj.VoiceBinding{Profile: bound},
		},
		Collections: []coreproj.Collection{{Path: "en.json"}},
	}
	proj, err := bproject.InitProject(t.Context(), root, recipe)
	require.NoError(t, err)
	readProjectContext(t, app, proj)
	return app, proj
}

// A recipe of bare entries binds its voice at the project's default point,
// which no context entry carries. The push says so rather than leaving the
// voice out without a word.
func TestBuildPushContext_ReportsTheDefaultVoiceItDoesNotCarry(t *testing.T) {
	app, proj := newBareProject(t, "acme-voice")

	pushCtx, brand, err := BuildPushContext(t.Context(), app, proj, false)
	require.NoError(t, err)
	assert.Empty(t, pushCtx.Entries, "a bare entry declares no collection")

	require.NotNil(t, brand, "the bound voice is reported")
	assert.Equal(t, "Acme Voice", brand.Name)
	assert.Equal(t, "skipped", brand.Action)
	assert.Contains(t, brand.Reason, "no named collection carries it")
}

// A recipe of bare entries that binds a voice this machine's store does not
// hold fails the push, as a named collection on the same voice does.
func TestBuildPushContext_RefusesADefaultVoiceTheStoreDoesNotHold(t *testing.T) {
	app, proj := newBareProject(t, "absent-voice")

	_, _, err := BuildPushContext(t.Context(), app, proj, false)
	require.ErrorIs(t, err, host.ErrVoiceProfileNotFound)
	assert.Contains(t, err.Error(), "does not hold it")
}

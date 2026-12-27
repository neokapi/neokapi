package host

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
)

// A checkout that authors its voice in `.kapi/voice.yaml`, and a person who
// then edits the profile with `kapi voice edit` (#4106).
//
// The project's store is the source of truth, and the file is an input to it.
// An edit made in the store survives a second import in the same checkout and
// an import in a second checkout holding the same file. A file that changes is
// read again.

const authoredVoice = `name: House Voice
description: From the file
version: 1
tone:
  formality: neutral
`

// writeVoiceCheckout writes one checkout of the VoiceEditImport project, its
// voice authored in `.kapi/voice.yaml`, and returns its recipe path.
func writeVoiceCheckout(t *testing.T, voice string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	recipe := filepath.Join(root, project.RecipeFileName)
	require.NoError(t, project.Save(recipe, &project.KapiProject{
		Version: project.CurrentVersion,
		Name:    "VoiceEditImport",
		Defaults: project.Defaults{
			SourceLanguage:  "en",
			TargetLanguages: []model.LocaleID{"fr"},
		},
	}))
	require.NoError(t, os.WriteFile(layoutVoicePath(t, root), []byte(voice), 0o644))
	return recipe
}

// importVoiceCheckout runs `kapi store import` on a checkout with a fresh App,
// the way a later command reaches it.
func importVoiceCheckout(t *testing.T, recipe string) ContextImport {
	t.Helper()
	a := &App{}
	a.InitRegistries()
	defer a.Shutdown()
	res, err := a.ImportProjectContext(context.Background(), recipe, ContextImportRequest{})
	require.NoError(t, err)
	return res
}

// storedDescription is the description the project's store holds for the
// profile, read with a fresh App.
func storedDescription(t *testing.T, recipe string) string {
	t.Helper()
	a := &App{}
	a.InitRegistries()
	defer a.Shutdown()
	ctx := context.Background()
	store, release, err := a.ProjectVoiceStore(ctx, filepath.Dir(recipe))
	require.NoError(t, err)
	defer release()
	prof, err := store.GetProfile(ctx, "house-voice")
	require.NoError(t, err)
	return prof.Description
}

// voiceWrites counts the operations on the project's record that wrote the
// profile: an import of a voice file, or an edit.
func voiceWrites(t *testing.T, recipe string) int {
	t.Helper()
	a := &App{}
	a.InitRegistries()
	defer a.Shutdown()
	n := 0
	for _, op := range recordedOps(t, a, recipe) {
		if op.Kind == contextop.KindImport || op.Kind == contextop.KindEdit {
			n++
		}
	}
	return n
}

func TestVoiceEdit_SurvivesTheNextImport(t *testing.T) {
	devenvtest.DataRoot(t)
	t.Setenv(EnvActor, "person")
	main := writeVoiceCheckout(t, authoredVoice)
	res := importVoiceCheckout(t, main)
	require.Equal(t, 1, res.VoiceProfiles)
	require.Equal(t, "From the file", storedDescription(t, main))

	a := &App{}
	a.InitRegistries()
	t.Cleanup(a.Shutdown)
	cmd := NewEnvCommand(context.Background(), "voice")
	AddProjectFlag(cmd)
	require.NoError(t, cmd.Flags().Set("project", main))
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", writingEditor(t, "name: House Voice\ndescription: Edited in the store\nversion: 1\ntone:\n  formality: neutral\n"))
	edited, err := a.EditVoiceProfile(context.Background(), cmd, VoiceEditRequest{Profile: "house-voice"})
	require.NoError(t, err)
	require.True(t, edited.Changed)
	assert.Equal(t, ".kapi/voice.yaml", edited.AuthoredIn, "the edit names the file it leaves as it was")
	var out bytes.Buffer
	require.NoError(t, edited.FormatText(&out))
	assert.Contains(t, out.String(), ".kapi/voice.yaml still contains the profile as it was")
	writes := voiceWrites(t, main)

	// The same checkout, again: its file has not changed since it read it.
	res = importVoiceCheckout(t, main)
	assert.Zero(t, res.VoiceProfiles, "an unchanged file is not read again")
	assert.Equal(t, "Edited in the store", storedDescription(t, main))

	// A second checkout of the project, holding the same file. The store last
	// took these bytes in from main, so reading them would only undo the edit.
	clone := writeVoiceCheckout(t, authoredVoice)
	res = importVoiceCheckout(t, clone)
	assert.Zero(t, res.VoiceProfiles, "bytes the store already took in are not read over an edit")
	assert.Equal(t, "Edited in the store", storedDescription(t, clone))
	assert.Equal(t, writes, voiceWrites(t, main), "no operation undoes the edit")

	// The clone's file changes: that is new input, and it is read.
	changed := authoredVoice + "  emotion: warm\n"
	require.NoError(t, os.WriteFile(layoutVoicePath(t, filepath.Dir(clone)), []byte(changed), 0o644))
	res = importVoiceCheckout(t, clone)
	assert.Equal(t, 1, res.VoiceProfiles, "a file that changed is read")
	assert.Equal(t, "From the file", storedDescription(t, clone))

	// main still holds the bytes it read before. They are no news to main, so
	// they do not put the older profile back over the clone's.
	res = importVoiceCheckout(t, main)
	assert.Zero(t, res.VoiceProfiles)
	assert.Equal(t, writes+1, voiceWrites(t, main))
}

// A recipe in a file not named kapi.yaml keys its store by the checkout, so
// two checkouts that share a project name hold two stores. The second reads
// its file even though the first read the same bytes under that name.
func TestImport_CheckoutKeyedStoreReadsBytesAnotherCheckoutRead(t *testing.T) {
	devenvtest.DataRoot(t)
	checkout := func() string {
		t.Helper()
		recipe := writeVoiceCheckout(t, authoredVoice)
		renamed := filepath.Join(filepath.Dir(recipe), "project.kapi")
		require.NoError(t, os.Rename(recipe, renamed))
		return renamed
	}
	first, second := checkout(), checkout()
	assert.Equal(t, 1, importVoiceCheckout(t, first).VoiceProfiles)
	assert.Equal(t, 1, importVoiceCheckout(t, second).VoiceProfiles, "the second checkout's own store has not read the file")
}

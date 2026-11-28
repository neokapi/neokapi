package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// BindVoice writes the bound recipe beside the file and renames it into
// place, never into the file itself: a second name for the old file (a hard
// link) keeps the old bytes, and the recipe keeps its mode.
func TestBindVoice_ReplacesTheFileRatherThanWritingIntoIt(t *testing.T) {
	path := writeBindRecipe(t, "version: v1\nname: app\ndefaults:\n  source_language: en\n")
	require.NoError(t, os.Chmod(path, 0o600))
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	alias := filepath.Join(filepath.Dir(path), "alias.yaml")
	require.NoError(t, os.Link(path, alias))

	require.NoError(t, BindVoice(t.Context(), path, "", "house"))

	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(got), "house")
	old, err := os.ReadFile(alias)
	require.NoError(t, err)
	assert.Equal(t, before, old, "the old file was replaced, not written into")
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

// SaveNew checks what it would write as a load checks a recipe: a template
// and a project that make a recipe no load accepts are refused, and nothing
// is written.
func TestSaveNew_RefusesARecipeNoLoadAccepts(t *testing.T) {
	path := filepath.Join(t.TempDir(), RecipeFileName)

	err := SaveNew(t.Context(), path, []byte("version: v9\nname: from a newer kapi\n"), nil)
	require.Error(t, err)
	assert.NoFileExists(t, path)

	err = SaveNew(t.Context(), path, []byte("# A tutorial.\nname: draft\n"), &KapiProject{Name: "app", Context: &ContextBackend{Backend: "dropbox"}})
	require.Error(t, err)
	assert.NoFileExists(t, path)

	require.NoError(t, SaveNew(t.Context(), path, []byte("# A tutorial.\nname: draft\n"), &KapiProject{Name: "app"}))
	got, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, "app", got.Name)
}

// platformRecipe is a recipe held in a type of its own, with a field of its
// own at the top level, as a platform's view of the recipe is.
type platformRecipe struct {
	KapiProject `yaml:",inline"`

	Venue string `yaml:"venue,omitempty"`
}

// A recipe read into a type of its own through LoadDocument is saved as a
// loaded project is: only while the file still holds what was read.
func TestLoadDocument_GuardsTheSave(t *testing.T) {
	path := writeBindRecipe(t, "version: v1\nname: app\nvenue: one\n")
	var doc platformRecipe
	data, err := LoadDocument(path, &doc.KapiProject, &doc)
	require.NoError(t, err)
	assert.Contains(t, string(data), "venue: one")
	assert.Equal(t, "one", doc.Venue)

	require.NoError(t, os.WriteFile(path, []byte("version: v1\nname: elsewhere\nvenue: one\n"), 0o644))
	doc.Venue = "two"
	err = SaveDocument(t.Context(), path, &doc.KapiProject, &doc)
	require.ErrorIs(t, err, ErrRecipeChanged)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "version: v1\nname: elsewhere\nvenue: one\n", string(got))
}

// EditDocument applies its change to the recipe as it stands under the lock,
// so a change made since the caller read the recipe is kept beside it.
func TestEditDocument_KeepsAChangeMadeSinceTheRead(t *testing.T) {
	path := writeBindRecipe(t, "version: v1\nname: app\nvenue: one\n")
	var stale platformRecipe
	_, err := LoadDocument(path, &stale.KapiProject, &stale)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte("# kept\nversion: v1\nname: renamed\nvenue: one\n"), 0o644))

	var doc platformRecipe
	err = EditDocument(t.Context(), path, LoadOptions{}, &doc.KapiProject, &doc, func([]byte) error {
		doc.Venue = "two"
		return nil
	})
	require.NoError(t, err)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(got), "# kept")
	assert.Contains(t, string(got), "name: renamed")
	assert.Contains(t, string(got), "venue: two")

	// The edit's own error writes nothing.
	before := got
	var failed platformRecipe
	err = EditDocument(t.Context(), path, LoadOptions{}, &failed.KapiProject, &failed, func([]byte) error {
		return os.ErrInvalid
	})
	require.ErrorIs(t, err, os.ErrInvalid)
	got, err = os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, before, got)
}

// A save removes the <recipe>.tmp an earlier writer could leave beside the
// recipe, whether or not the recipe's bytes change.
func TestSave_RemovesALeftoverStagedRecipe(t *testing.T) {
	for _, rename := range []bool{true, false} {
		path := writeBindRecipe(t, "version: v1\nname: app\n")
		stage := path + ".tmp"
		require.NoError(t, os.WriteFile(stage, []byte("version: v1\nname: half written\n"), 0o644))
		proj, err := Load(path)
		require.NoError(t, err)
		if rename {
			proj.Name = "renamed"
		}
		require.NoError(t, Save(path, proj))
		assert.NoFileExists(t, stage, "rename=%v", rename)
	}
}

// Only a regular file of exactly that name is removed: a link of that name
// is left, and the file it points at with it, as is a directory of that name
// and a file of another name.
func TestSave_LeavesAStagedNameThatIsNotARegularFile(t *testing.T) {
	path := writeBindRecipe(t, "version: v1\nname: app\n")
	dir := filepath.Dir(path)
	outside := filepath.Join(t.TempDir(), "outside.yaml")
	require.NoError(t, os.WriteFile(outside, []byte("not the recipe's\n"), 0o644))
	stage := path + ".tmp"
	require.NoError(t, os.Symlink(outside, stage))
	other := filepath.Join(dir, "notes.tmp")
	require.NoError(t, os.WriteFile(other, []byte("mine\n"), 0o644))

	proj, err := Load(path)
	require.NoError(t, err)
	proj.Name = "renamed"
	require.NoError(t, Save(path, proj))

	info, err := os.Lstat(stage)
	require.NoError(t, err)
	assert.Equal(t, os.ModeSymlink, info.Mode()&os.ModeSymlink)
	assert.FileExists(t, outside)
	assert.FileExists(t, other)

	require.NoError(t, os.Remove(stage))
	require.NoError(t, os.Mkdir(stage, 0o755))
	proj.Name = "again"
	require.NoError(t, Save(path, proj))
	assert.DirExists(t, stage)
}

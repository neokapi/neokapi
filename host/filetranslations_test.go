package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
)

// readTranslations reads every Norwegian translation the files hold of doc's
// texts, as "key wording" in the document's order, and names what was left out.
func readTranslations(t *testing.T, a *App, root, recipe, doc string, units ...string) ([]string, FileTranslationsLeft) {
	t.Helper()
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	files, err := a.FileTranslations(t.Context(), proj, recipe, root)
	require.NoError(t, err)
	asked := map[string]bool{}
	for _, u := range units {
		asked[u] = true
	}
	var left FileTranslationsLeft
	found, err := files.Read(t.Context(), doc, map[model.LocaleID]map[string]bool{"nb": asked}, &left)
	require.NoError(t, err)
	var out []string
	for _, f := range found {
		assert.Equal(t, model.LocaleID("nb"), f.Locale)
		out = append(out, f.Unit+" "+model.RunsText(f.Edition.Runs))
	}
	return out, left
}

// What the files hold is every translation somebody wrote. A text that repeats
// the original counts once a person approved it so, a wording a reviewer
// rejected waits for another one, and only the texts asked for are answered.
func TestFileTranslations(t *testing.T) {
	a, root, recipe := newRecordProject(t, ".json")
	writeDoc(t, root, "src/en.json", `{"greeting":"Hello","ok":"OK","name":"Kapi","farewell":"Goodbye","empty":"Later","asked":"Not asked for"}`)
	writeDoc(t, root, "src/nb.json", `{"greeting":"Hei","ok":"OK","name":"Kapi","farewell":"Ha det","empty":"","asked":"Ikke spurt om"}`)
	approveRecordUnit(t, a, recipe, "name")
	rejected, err := decideUnit(t.Context(), a, recipe,
		ReviewUnitRef{File: "src/nb.json", Key: "farewell", Locale: "nb"}, ReviewDecisionRejected, "too casual")
	require.NoError(t, err)
	require.True(t, rejected)
	units := []string{"greeting", "ok", "name", "farewell", "empty", "unknown"}

	got, left := readTranslations(t, a, root, recipe, "src/en.json", units...)
	assert.Equal(t, []string{"greeting Hei", "name Kapi"}, got)
	assert.Empty(t, left)

	writeDoc(t, root, "src/nb.json", `{"greeting":"Hei","ok":"OK","name":"Kapi","farewell":"Farvel"}`)
	got, _ = readTranslations(t, a, root, recipe, "src/en.json", units...)
	assert.Equal(t, []string{"greeting Hei", "name Kapi", "farewell Farvel"}, got, "another wording than the rejected one")
}

// A project's translated files are the ones that exist at the places a run
// writes to, inside the project.
func TestFileTranslations_Languages(t *testing.T) {
	a, root, recipe := newRecordProjectLocales(t, "nb", "fr", "de")
	writeDoc(t, root, "src/en.json", `{"greeting":"Hello"}`)
	writeDoc(t, root, "src/nb.json", `{"greeting":"Hei"}`)
	outside := filepath.Join(t.TempDir(), "de.json")
	require.NoError(t, os.WriteFile(outside, []byte(`{"greeting":"Hallo"}`), 0o644))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "src", "de.json")))
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	files, err := a.FileTranslations(t.Context(), proj, recipe, root)
	require.NoError(t, err)
	assert.Equal(t, []model.LocaleID{"nb"}, files.Languages("src/en.json"))
	assert.Empty(t, files.Languages("src/other.json"))
}

// A digest is of a file inside the project. A link that leads out of it has none.
func TestFileTranslations_Digest(t *testing.T) {
	a, root, recipe := newRecordProject(t, ".json")
	writeDoc(t, root, "src/en.json", `{"greeting":"Hello"}`)
	writeDoc(t, root, "src/nb.json", `{"greeting":"Hei"}`)
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	files, err := a.FileTranslations(t.Context(), proj, recipe, root)
	require.NoError(t, err)

	path, digest := files.Digest("src/en.json", "nb")
	assert.Equal(t, "src/nb.json", path)
	assert.NotEmpty(t, digest)

	inside := filepath.Join(root, "src", "nb.json")
	outside := filepath.Join(t.TempDir(), "nb.json")
	require.NoError(t, os.WriteFile(outside, []byte(`{"greeting":"Hei"}`), 0o644))
	require.NoError(t, os.Remove(inside))
	require.NoError(t, os.Symlink(outside, inside))
	path, digest = files.Digest("src/en.json", "nb")
	assert.Equal(t, "src/nb.json", path)
	assert.Empty(t, digest)
}

// A file that holds more texts than its original pairs some by place alone, and
// one that cannot be read pairs none. Both are named.
func TestFileTranslations_NamesTheFilesItLeavesOut(t *testing.T) {
	a, root, recipe := newRecordProject(t, ".md")
	writeDoc(t, root, "src/en.md", "# Guide\n\nFirst paragraph.\n\nSecond paragraph.\n")
	writeDoc(t, root, "src/nb.md", "# Veiledning\n\nFørste avsnitt.\n\nNoe mer.\n\nAndre avsnitt.\n")
	blocks, _, err := project.ReadSourceBlocks(t.Context(), a.FormatReg, root, "markdown", filepath.Join(root, "src", "en.md"), "en", "nb", nil)
	require.NoError(t, err)
	var units []string
	for _, b := range blocks {
		units = append(units, blockKey(b))
	}
	got, left := readTranslations(t, a, root, recipe, "src/en.md", units...)
	assert.Equal(t, []string{"src/nb.md"}, left.Unpaired)
	for _, words := range got {
		assert.NotContains(t, words, "Noe mer")
	}

	a, root, recipe = newRecordProject(t, ".json")
	writeDoc(t, root, "src/en.json", `{"greeting":"Hello"}`)
	writeDoc(t, root, "src/nb.json", `{"greeting":`)
	got, left = readTranslations(t, a, root, recipe, "src/en.json", "greeting")
	assert.Empty(t, got)
	assert.Equal(t, []string{"src/nb.json"}, left.Unreadable)
}

// A file with both languages gives its translations with its texts.
func TestFileTranslations_LeavesAFileWithBothLanguagesAlone(t *testing.T) {
	a, root, recipe := newRecordProject(t, ".json")
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Collections[0].Path, proj.Collections[0].Target = "src/*.po", "src/*.po"
	require.NoError(t, project.Save(recipe, proj))
	writeDoc(t, root, "src/app.po", "msgid \"\"\nmsgstr \"\"\n\nmsgid \"Hello\"\nmsgstr \"Hei\"\n")
	files, err := a.FileTranslations(t.Context(), proj, recipe, root)
	require.NoError(t, err)
	assert.Empty(t, files.Languages("src/app.po"))
}

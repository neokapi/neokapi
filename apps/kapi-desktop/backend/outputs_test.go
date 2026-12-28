package backend

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListOutputs(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "input"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "input", "en.json"), []byte(`{"a":"b"}`), 0o644))
	// One target already generated, one not yet.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "output", "fr-FR"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "output", "fr-FR", "en.json"), []byte(`{"a":"x"}`), 0o644))

	kapiPath := filepath.Join(dir, "test.kapi")
	proj := &project.KapiProject{
		Version: project.CurrentVersion,
		Name:    "Test",
		Defaults: project.Defaults{
			SourceLanguage:  "en-US",
			TargetLanguages: []model.LocaleID{"fr-FR", "de-DE"},
		},
		Collections: []project.Collection{
			// Directory-mirror target: output path mirrors the source under the
			// per-language root (no wildcard, no double extension).
			{Path: "input/*.json", Target: "output/{lang}", Format: &project.FormatSpec{Name: "json"}},
		},
	}
	require.NoError(t, project.Save(kapiPath, proj))

	app := newTestApp(t)
	tab := openTestProjectFile(t, app, kapiPath)

	outs, err := app.ListOutputs(tab.ID)
	require.NoError(t, err)

	// Keyed by the source file's relative path.
	list, ok := outs["input/en.json"]
	require.True(t, ok, "expected outputs keyed by source relative path, got keys %v", keysOf(outs))
	require.Len(t, list, 2)

	byLang := map[string]OutputFileInfo{}
	for _, o := range list {
		byLang[o.Lang] = o
	}

	fr := byLang["fr-FR"]
	assert.True(t, fr.Exists, "fr-FR output should exist on disk")
	assert.Equal(t, "output/fr-FR/en.json", fr.Relative)
	assert.Positive(t, fr.Size)
	assert.NotEmpty(t, fr.ModTime)

	de := byLang["de-DE"]
	assert.False(t, de.Exists, "de-DE output should not exist yet")
	assert.Equal(t, "output/de-DE/en.json", de.Relative)
}

func TestListOutputsDiscoversUndeclaredLang(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "input"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "input", "en.json"), []byte(`{"a":"b"}`), 0o644))
	// A pseudo-translate run produced output/qps/en.json even though qps is not
	// a declared target language.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "output", "qps"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "output", "qps", "en.json"), []byte(`{"a":"x"}`), 0o644))

	kapiPath := filepath.Join(dir, "test.kapi")
	proj := &project.KapiProject{
		Version:  project.CurrentVersion,
		Name:     "Test",
		Defaults: project.Defaults{SourceLanguage: "en-US", TargetLanguages: []model.LocaleID{"fr-FR"}},
		Collections: []project.Collection{
			{Path: "input/*.json", Target: "output/{lang}/*.json", Format: &project.FormatSpec{Name: "json"}},
		},
	}
	require.NoError(t, project.Save(kapiPath, proj))

	app := newTestApp(t)
	tab := openTestProjectFile(t, app, kapiPath)

	outs, err := app.ListOutputs(tab.ID)
	require.NoError(t, err)

	byLang := map[string]OutputFileInfo{}
	for _, o := range outs["input/en.json"] {
		byLang[o.Lang] = o
	}
	// Declared fr-FR is shown as pending; discovered qps is shown as existing.
	require.Contains(t, byLang, "fr-FR")
	assert.False(t, byLang["fr-FR"].Exists)
	require.Contains(t, byLang, "qps", "undeclared qps output should be discovered")
	assert.True(t, byLang["qps"].Exists)
	assert.Equal(t, "output/qps/en.json", byLang["qps"].Relative)
}

func TestListOutputsNoTarget(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "input"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "input", "en.json"), []byte(`{}`), 0o644))

	kapiPath := filepath.Join(dir, "test.kapi")
	proj := &project.KapiProject{
		Version: project.CurrentVersion,
		Name:    "Test",
		// No target template → no outputs to resolve.
		Collections: []project.Collection{
			{Path: "input/*.json", Format: &project.FormatSpec{Name: "json"}},
		},
	}
	require.NoError(t, project.Save(kapiPath, proj))

	app := newTestApp(t)
	tab := openTestProjectFile(t, app, kapiPath)

	outs, err := app.ListOutputs(tab.ID)
	require.NoError(t, err)
	assert.Empty(t, outs)
}

func TestInspectOutputRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	kapiPath := filepath.Join(dir, "test.kapi")
	proj := &project.KapiProject{Version: project.CurrentVersion, Name: "Test"}
	require.NoError(t, project.Save(kapiPath, proj))

	app := newTestApp(t)
	tab := openTestProjectFile(t, app, kapiPath)

	_, err := app.InspectOutput(tab.ID, "../escape.txt")
	require.Error(t, err)
}

func keysOf(m map[string][]OutputFileInfo) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// A source is claimed by the first item that matches it, so its outputs are
// that item's alone: an explicit item before a glob lists its own target, and a
// source-only item before a targeted glob lists nothing for the file (#2288).
func TestListOutputs_FirstMatchingItemClaimsTheSource(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "docs"), 0o755))
	for _, name := range []string{"README.md", "api.md", "guide.md"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "docs", name), []byte("# x\n"), 0o644))
	}

	kapiPath := filepath.Join(dir, "test.kapi")
	proj := &project.KapiProject{
		Version:  project.CurrentVersion,
		Name:     "Test",
		Defaults: project.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
		Collections: []project.Collection{
			{Name: "Docs", Content: []project.ContentItem{
				{Path: "docs/README.md"},
				{Path: "docs/api.md", Target: "reference/{lang}/{name}.md"},
				{Path: "docs/**/*.md", Target: "output/{lang}/{name}.md"},
			}},
		},
	}
	require.NoError(t, project.Save(kapiPath, proj))

	app := newTestApp(t)
	tab := openTestProjectFile(t, app, kapiPath)

	outs, err := app.ListOutputs(tab.ID)
	require.NoError(t, err)

	require.Len(t, outs["docs/api.md"], 1, "one output per declared language, from one item")
	assert.Equal(t, "reference/fr/api.md", outs["docs/api.md"][0].Relative)
	require.Len(t, outs["docs/guide.md"], 1)
	assert.Equal(t, "output/fr/guide.md", outs["docs/guide.md"][0].Relative)
	assert.NotContains(t, outs, "docs/README.md", "a source-only item claims it; the glob's target is not borrowed")
}

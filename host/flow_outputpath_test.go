package host

import (
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Ad-hoc `-o` template expansion shares the core path-token vocabulary, supports
// the directory-mirror form, and the legacy `*` (stem).
func TestExpandAdhocOutputTemplate(t *testing.T) {
	tests := []struct {
		name  string
		tmpl  string
		input string
		base  string
		lang  string
		want  string
	}{
		{"tokens", "out/{lang}/{name}.{ext}", "input/api.md", "", "fr", "out/fr/api.md"},
		{"dir-mirror with base", "out/{lang}", "docs/api.md", "docs", "fr", "out/fr/api.md"},
		{"dir-mirror trailing slash", "out/{lang}/", "x/api.md", "", "fr", "out/fr/api.md"},
		{"legacy star keeps extension", "out/{lang}/*.json", "src/messages.json", "", "fr", "out/fr/messages.json"},
		{"no double extension", "out/{lang}/{name}.{ext}", "docs/a.md", "", "de", "out/de/a.md"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := expandAdhocOutputTemplate(tt.tmpl, tt.input, tt.base, tt.lang)
			require.NoError(t, err)
			assert.Equal(t, filepath.FromSlash(tt.want), got)
		})
	}
}

// In project mode, a tool/flow run resolves the output via the matched content
// item's target through the one core resolver, including the directory-mirror
// form and the old double-extension-prone `*.ext` form (now correct).
func TestProjectItemTargetPath(t *testing.T) {
	root := t.TempDir()
	proj := &project.KapiProject{
		Version:  "v1",
		Defaults: project.Defaults{SourceLanguage: "en-US", TargetLanguages: []model.LocaleID{"fr"}},
		Collections: []project.Collection{
			{Name: "Docs", Content: []project.ContentItem{
				{Path: "input/docs/**/*.md", Target: "output/{lang}/docs"}, // directory-mirror
			}},
			{Name: "Store", Content: []project.ContentItem{
				{Path: "input/store/*.json", Target: "output/{lang}/store/*.json"}, // legacy *.ext
			}},
		},
	}
	a := &App{ProjectContext: project.NewProjectContext(proj, filepath.Join(root, "kapi.yaml"))}

	got, ok, _ := a.projectItemTargetPath(filepath.Join(root, "input/docs/api-reference.md"), "fr")
	require.True(t, ok)
	assert.Equal(t, filepath.Join(root, "output/fr/docs/api-reference.md"), got)

	// A legacy `*.ext` target resolves to `checkout.json`, not `.json.json`.
	got, ok, _ = a.projectItemTargetPath(filepath.Join(root, "input/store/checkout.json"), "fr")
	require.True(t, ok)
	assert.Equal(t, filepath.Join(root, "output/fr/store/checkout.json"), got)

	// A file outside any content pattern: no project target → caller falls back.
	_, ok, _ = a.projectItemTargetPath(filepath.Join(root, "elsewhere/readme.md"), "fr")
	assert.False(t, ok)
}

// A destination inside the collection that supplied the input is self-feeding:
// the glob reads back whatever the run writes, and the project doubles on every
// pass. There is no safe sibling to fall back to, so the run is refused and the
// message names the two ways out.
func TestResolveOutputPath_RefusesADestinationTheCollectionTracks(t *testing.T) {
	root := t.TempDir()
	proj := &project.KapiProject{
		Version:  "v1",
		Defaults: project.Defaults{SourceLanguage: "en"},
		Collections: []project.Collection{
			{Name: "docs", Content: []project.ContentItem{{Path: "docs/**/*.md"}}},
			{Name: "site", Content: []project.ContentItem{
				{Path: "site/**/*.md", Target: "build/{lang}/{name}.md"},
			}},
		},
	}
	a := &App{ProjectContext: project.NewProjectContext(proj, filepath.Join(root, "kapi.yaml"))}
	a.TargetLang = "en"

	_, err := a.resolveOutputPath(filepath.Join(root, "docs/index.md"), "")
	require.Error(t, err, "docs/index_en.md is matched by docs/**/*.md")
	assert.Contains(t, err.Error(), "docs/**/*.md")
	assert.Contains(t, err.Error(), "target:")

	// A collection WITH a target resolves normally, the fallback is never reached.
	out, err := a.resolveOutputPath(filepath.Join(root, "site/index.md"), "")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "build/en/index.md"), out)

	// An explicit -o is the user's own choice of destination, and wins.
	out, err = a.resolveOutputPath(filepath.Join(root, "docs/index.md"), filepath.Join(root, "out/{lang}"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "out/en/index.md"), out)
}

// Outside a project there are no collections to feed, so the sibling default
// stands, that is the ad-hoc `kapi run <flow> -i file` shape.
func TestResolveOutputPath_AdHocKeepsTheSibling(t *testing.T) {
	a := &App{}
	a.TargetLang = "fr"

	out, err := a.resolveOutputPath(filepath.Join("docs", "index.md"), "")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("docs", "index_fr.md"), out)
}

// A bundle document holds every language of its blocks, so a run that names no
// output adds its language to the file it read. A project target and an
// explicit -o still say where the result goes, and a collection that tracks the
// file as source only still refuses.
func TestResolveOutputPath_BundleDocumentInPlace(t *testing.T) {
	root := t.TempDir()
	proj := &project.KapiProject{
		Version:  "v1",
		Defaults: project.Defaults{SourceLanguage: "en"},
		Collections: []project.Collection{
			{Name: "app", Content: []project.ContentItem{
				{Path: "i18n/src/**/*.kbf.json", Target: "i18n/{lang}/{path}.kbf.json"},
			}},
			{Name: "source only", Content: []project.ContentItem{{Path: "lib/**/*.kbf.json"}}},
		},
	}
	inProject := &App{ProjectContext: project.NewProjectContext(proj, filepath.Join(root, "kapi.yaml"))}
	inProject.TargetLang = "fr"
	adHoc := &App{}
	adHoc.TargetLang = "fr"

	source := filepath.Join(root, "i18n", "src", "App.kbf.json")
	out, err := adHoc.resolveOutputPath(source, "")
	require.NoError(t, err)
	assert.Equal(t, source, out)

	out, err = adHoc.resolveOutputPath(source, filepath.Join(root, "out/{lang}"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "out/fr/App.kbf.json"), out)

	out, err = inProject.resolveOutputPath(source, "")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "i18n/fr/App.kbf.json"), out)

	_, err = inProject.resolveOutputPath(filepath.Join(root, "lib", "Button.kbf.json"), "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "target:")
}

// With no target language the sibling would be `index_.md`, a name for
// nothing. Refuse and say what is missing instead of writing it.
func TestResolveOutputPath_RefusesWithNoTargetLanguage(t *testing.T) {
	a := &App{}

	_, err := a.resolveOutputPath(filepath.Join("docs", "index.md"), "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no output destination")
}

// A file is claimed by the first item that matches it, so the target it
// resolves to is that item's. An explicit item listed before a glob supplies
// its own target. A source-only item listed before a targeted glob makes the
// file source-only, so it does not borrow the glob's target (#2288).
func TestProjectItemTargetPath_FirstMatchingItemClaims(t *testing.T) {
	root := t.TempDir()
	proj := &project.KapiProject{
		Version:  "v1",
		Defaults: project.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
		Collections: []project.Collection{
			{Name: "Docs", Content: []project.ContentItem{
				{Path: "docs/README.md"},
				{Path: "docs/api.md", Target: "reference/{lang}/{name}.md"},
				{Path: "docs/**/*.md", Target: "output/{lang}/{name}.md"},
			}},
		},
	}
	a := &App{ProjectContext: project.NewProjectContext(proj, filepath.Join(root, "kapi.yaml"))}

	got, ok, _ := a.projectItemTargetPath(filepath.Join(root, "docs/api.md"), "fr")
	require.True(t, ok)
	assert.Equal(t, filepath.Join(root, "reference/fr/api.md"), got, "the explicit item's target, not the glob's")

	got, ok, _ = a.projectItemTargetPath(filepath.Join(root, "docs/guide.md"), "fr")
	require.True(t, ok)
	assert.Equal(t, filepath.Join(root, "output/fr/guide.md"), got)

	_, ok, _ = a.projectItemTargetPath(filepath.Join(root, "docs/README.md"), "fr")
	assert.False(t, ok, "a source-only item claims the file; the glob's target is not borrowed")
}

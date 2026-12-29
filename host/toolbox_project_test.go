package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const textProjectRecipe = `version: v1
name: tides
defaults:
  source_language: en
  target_languages: [nb]
  formats:
    markdown:
      config: { translate_front_matter: true, front_matter_keys: [title] }
collections:
  - path: "docs/*.md"
    target: "i18n/{lang}/*.md"
    format:
      name: markdown
      config: { front_matter_keys: [title, description] }
  - path: "ui/*.conf"
    format: properties
`

// textProjectDir is a project with format settings, and one file of each kind.
func textProjectDir(t *testing.T, recipe string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range map[string]string{
		"kapi.yaml":        recipe,
		"docs/tides.md":    formatConfigDoc,
		"i18n/nb/tides.md": formatConfigDoc,
		"notes/tides.md":   formatConfigDoc,
		"ui/app.conf":      "greeting = Hello\n",
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
	return root
}

// presetFile writes a preset with config and returns its path, for --format
// name:path.
func presetFile(t *testing.T, config string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "preset.yaml")
	require.NoError(t, os.WriteFile(p, []byte(config), 0o644))
	return p
}

// textsRead are the texts to translate that a text command reads in path, in the project at recipe.
func textsRead(t *testing.T, app *App, recipe, path string) []string {
	t.Helper()
	ctx, err := app.ReadInProject(t.Context(), projectCommand(t.Context(), "cat", recipe))
	require.NoError(t, err)
	var texts []string
	_, err = app.StreamBlocks(ctx, path, func(_ int, b *model.Block) error {
		if b.Translatable {
			texts = append(texts, b.SourceText())
		}
		return nil
	})
	require.NoError(t, err)
	return texts
}

func TestStreamBlocks_ProjectFormatSettings(t *testing.T) {
	root := textProjectDir(t, textProjectRecipe)
	recipe := filepath.Join(root, "kapi.yaml")
	body := []string{"Reading the tide", "A paragraph under the heading."}
	with := func(texts ...string) []string { return append(texts, body...) }

	tests := []struct {
		name, file, format string
		want               []string
	}{
		{"a file of a collection", "docs/tides.md", "", with("Tide tables", "How to read them")},
		{"the file of a translation", "i18n/nb/tides.md", "", with("Tide tables", "How to read them")},
		{"a file in no collection takes the defaults", "notes/tides.md", "", with("Tide tables")},
		{"the format of the collection", "ui/app.conf", "", []string{"Hello"}},
		{"--format sets another format", "ui/app.conf", "plaintext", []string{"greeting = Hello"}},
		{"--format sets the same format", "docs/tides.md", "markdown", with("Tide tables", "How to read them")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := newToolboxApp(t)
			app.FormatFlag = tt.format
			assert.Equal(t, tt.want, textsRead(t, app, recipe, filepath.Join(root, tt.file)))
		})
	}

	t.Run("a preset of --format takes priority over the project", func(t *testing.T) {
		app := newToolboxApp(t)
		app.FormatFlag = "markdown:" + presetFile(t, "front_matter_keys: [description]\n")
		for _, file := range []string{"docs/tides.md", "notes/tides.md"} {
			assert.Equal(t, with("How to read them"), textsRead(t, app, recipe, filepath.Join(root, file)), file)
		}
	})
	t.Run("a file outside the project", func(t *testing.T) {
		out := writeToolboxFile(t, t.TempDir(), "tides.md", formatConfigDoc)
		assert.Equal(t, body, textsRead(t, newToolboxApp(t), recipe, out))
	})
	t.Run("no project", func(t *testing.T) {
		t.Setenv("KAPI_NO_PROJECT", "1")
		assert.Equal(t, body, textsRead(t, newToolboxApp(t), "", filepath.Join(root, "docs", "tides.md")))
	})
}

// A project that does not load stops the read of its own files, whose text
// depends on it, and of no other file.
func TestStreamBlocks_ProjectThatDoesNotLoad(t *testing.T) {
	root := textProjectDir(t, "version: v1\nname: tides\ncollections: 12\n")
	recipe := filepath.Join(root, "kapi.yaml")
	app := newToolboxApp(t)

	out := writeToolboxFile(t, t.TempDir(), "tides.md", formatConfigDoc)
	assert.Len(t, textsRead(t, app, recipe, out), 2)

	ctx, err := app.ReadInProject(t.Context(), projectCommand(t.Context(), "cat", recipe))
	require.NoError(t, err)
	_, err = app.StreamBlocks(ctx, filepath.Join(root, "docs", "tides.md"), func(int, *model.Block) error { return nil })
	assert.ErrorContains(t, err, "load project")
}

func TestRunConv_ProjectFormatSettings(t *testing.T) {
	root := textProjectDir(t, `version: v1
name: tides
defaults:
  source_language: en
  encoding: iso-8859-1
collections:
  - path: "docs/*.md"
    format:
      name: markdown
      config:
        translate_front_matter: true
        front_matter_keys: [title]
        output: { newline: crlf }
`)
	src := filepath.Join(root, "docs", "tides.md")
	latin1 := "---\ntitle: Tidevann p\xe5 kysten\n---\n\nFl\xf8 og fj\xe6re.\n"
	require.NoError(t, os.WriteFile(src, []byte(latin1), 0o644))
	app := newToolboxApp(t)
	app.Encoding = ""
	ctx, err := app.ReadInProject(t.Context(), projectCommand(t.Context(), "convert", filepath.Join(root, "kapi.yaml")))
	require.NoError(t, err)

	same := filepath.Join(root, "same.md")
	require.NoError(t, app.RunConv(ctx, []string{src}, ConvOptions{To: "markdown", Output: same}))
	got, err := os.ReadFile(same)
	require.NoError(t, err)
	assert.Equal(t, "---\r\ntitle: Tidevann p\xe5 kysten\r\n---\r\n\r\nFl\xf8 og fj\xe6re.\r\n", string(got),
		"the encoding of the project and the line ends of the collection")

	other := filepath.Join(root, "other.json")
	require.NoError(t, app.RunConv(ctx, []string{src}, ConvOptions{To: "json", Output: other}))
	got, err = os.ReadFile(other)
	require.NoError(t, err)
	assert.Contains(t, string(got), "Tidevann p", "the title is text of this collection")
}

func TestRunStats_ProjectFormatSettings(t *testing.T) {
	root := textProjectDir(t, textProjectRecipe)
	cmd := projectCommand(t.Context(), "inspect", filepath.Join(root, "kapi.yaml"))
	ctx, err := newToolboxApp(t).ReadInProject(t.Context(), cmd)
	require.NoError(t, err)
	out, err := newToolboxApp(t).ComputeStats(ctx, []string{filepath.Join(root, "docs", "tides.md")}, nil)
	require.NoError(t, err)
	assert.Equal(t, 4, out.Total.Translatable)
}

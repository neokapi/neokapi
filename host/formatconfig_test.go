package host

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestConfigureRun_PresetAndProject pins the priority in a run: a preset that
// --format sets, then the project, then a preset in a format reference of the
// project. Reader and writer follow the same order.
func TestConfigureRun_PresetAndProject(t *testing.T) {
	root := textProjectDir(t, `version: v1
name: tides
defaults:
  source_language: en
  formats:
    markdown:
      config: { translate_front_matter: true, front_matter_keys: [title], output.newline: crlf }
collections:
  - path: "docs/*.md"
`)
	recipe := filepath.Join(root, "kapi.yaml")
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	presetCfg := map[string]any{"front_matter_keys": []any{"description"}, "output.newline": "lf"}

	for _, tt := range []struct {
		name, flag, text, newline string
	}{
		{"a preset of --format", "markdown:strict", "How to read them", "\n"},
		{"a preset in the project", "", "Tide tables", "\r\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app := newToolboxApp(t)
			app.ProjectContext = project.NewProjectContext(proj, recipe)
			app.FormatFlag = tt.flag

			reader, err := app.FormatReg.NewReader("markdown")
			require.NoError(t, err)
			require.NoError(t, app.configureRunReader(reader, presetCfg, "markdown", nil))
			var texts []string
			var parts []*model.Part
			require.NoError(t, format.OpenDocument(t.Context(), reader, &model.RawDocument{
				URI: "tides.md", SourceLocale: "en", Encoding: "UTF-8", Reader: io.NopCloser(strings.NewReader(formatConfigDoc)),
			}))
			defer reader.Close()
			for res := range reader.Read(t.Context()) {
				require.NoError(t, res.Error)
				parts = append(parts, res.Part)
				if b, ok := res.Part.Resource.(*model.Block); ok && b.Translatable {
					texts = append(texts, b.SourceText())
				}
			}
			assert.Equal(t, []string{tt.text, "Reading the tide", "A paragraph under the heading."}, texts)

			writer, err := app.FormatReg.NewWriter("markdown")
			require.NoError(t, err)
			require.NoError(t, app.configureRunWriter(writer, presetCfg, "markdown", nil))
			var out bytes.Buffer
			require.NoError(t, writer.SetOutputWriter(&out))
			in := make(chan *model.Part, len(parts))
			for _, p := range parts {
				in <- p
			}
			close(in)
			require.NoError(t, writer.Write(t.Context(), in))
			require.NoError(t, writer.Close())
			assert.Contains(t, out.String(), "Reading the tide"+tt.newline)
		})
	}
}

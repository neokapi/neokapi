package backend

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/editor"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

// Each place that opens a file shows its text whatever charset it is in: the
// one its byte-order mark names, and the one the project declares.
func TestAFileIsReadInItsCharset(t *testing.T) {
	const text = "Grüße aus Zürich"
	for _, tc := range []struct {
		name     string
		in       encoding.Encoding
		declared string
	}{
		{"UTF-16 with a mark", unicode.UTF16(unicode.LittleEndian, unicode.UseBOM), ""},
		{"UTF-16 with a mark, in a project of another charset", unicode.UTF16(unicode.BigEndian, unicode.UseBOM), "windows-1252"},
		{"the charset of the project", charmap.Windows1252, "windows-1252"},
		{"UTF-8", unicode.UTF8, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content, err := tc.in.NewEncoder().Bytes([]byte(`{"greeting":"` + text + `"}`))
			require.NoError(t, err)
			dir := t.TempDir()
			file := filepath.Join(dir, "en.json")
			require.NoError(t, os.WriteFile(file, content, 0o644))
			archive := filepath.Join(dir, "bundle.zip")
			out, err := os.Create(archive)
			require.NoError(t, err)
			zw := zip.NewWriter(out)
			entry, err := zw.Create("en.json")
			require.NoError(t, err)
			_, err = entry.Write(content)
			require.NoError(t, err)
			require.NoError(t, zw.Close())
			require.NoError(t, out.Close())

			recipe := filepath.Join(dir, "proj.kapi")
			require.NoError(t, project.Save(recipe, &project.KapiProject{
				Version:     project.CurrentVersion,
				Defaults:    project.Defaults{SourceLanguage: "en", Encoding: tc.declared},
				Collections: []project.Collection{{Path: "en.json"}},
			}))
			app := newTestApp(t)
			tab, err := app.OpenProject(recipe)
			require.NoError(t, err)
			t.Cleanup(func() { app.CloseProject(tab.ID) })

			textOf := func(tree string, err error) string {
				require.NoError(t, err)
				var parsed editor.ContentTree
				require.NoError(t, json.Unmarshal([]byte(tree), &parsed))
				return model.RunsText(findBlock(t, &parsed).Source)
			}
			assert.Equal(t, text, textOf(app.InspectFile(tab.ID, file)))
			assert.Equal(t, text, textOf(app.InspectArchiveEntry(tab.ID, archive, "en.json")))

			if tc.declared != "" {
				return // the reader preview has no project
			}
			parts, err := app.RunFormatReader("json", file, nil)
			require.NoError(t, err)
			var texts []string
			for _, p := range parts {
				if p.SourceText != "" {
					texts = append(texts, p.SourceText)
				}
			}
			assert.Equal(t, []string{text}, texts)
		})
	}
}

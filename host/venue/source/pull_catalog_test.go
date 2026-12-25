package source

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// stringCatalog is an Xcode string catalog of strings, each with its values by
// language, in the order Xcode writes them.
func stringCatalog(strs ...string) string {
	return "{\n  \"sourceLanguage\" : \"en\",\n  \"strings\" : {\n" + strings.Join(strs, ",\n") + "\n  },\n  \"version\" : \"1.0\"\n}\n"
}

func catalogString(key string, values ...string) string {
	var all []string
	for i := 0; i < len(values); i += 2 {
		all = append(all, fmt.Sprintf("        %q : {\n          \"stringUnit\" : {\n            \"state\" : \"translated\",\n            \"value\" : %q\n          }\n        }", values[i], values[i+1]))
	}
	return fmt.Sprintf("    %q : {\n      \"localizations\" : {\n%s\n      }\n    }", key, strings.Join(all, ",\n"))
}

// One file of a string catalog takes every language of a pull and keeps the ones
// it has, whether it is the document itself or a file of its own, and also after
// the document has got another string.
func TestPull_WritesEveryLanguageOfACatalog(t *testing.T) {
	const source = "App.xcstrings"
	for _, target := range []string{source, "out/App.xcstrings"} {
		t.Run(target, func(t *testing.T) {
			p := newPulling(t, "de", coreproj.Collection{Path: source, Target: target, Format: &coreproj.FormatSpec{Name: "xcstrings"}},
				map[string]string{source: stringCatalog(catalogString("Files", "en", "Files", "fr", "Fichiers"))})
			p.conn.project.Recipe.Defaults.TargetLanguages = []model.LocaleID{"de", "es"}
			require.NoError(t, p.conn.project.Save())
			serve := func(words map[string][2]string) {
				blocks, err := p.conn.readBlocks(t.Context(), filepath.Join(p.root, source), "xcstrings")
				require.NoError(t, err)
				p.served = nil
				for _, b := range blocks {
					for _, l := range b.TargetLocales() {
						b.RemoveEdition(model.Variant(l))
					}
					if w, ok := words[b.SourceText()]; ok {
						b.SetTargetRuns("de", []model.Run{model.TextR(w[0])})
						b.SetTargetRuns("es", []model.Run{model.TextR(w[1])})
					}
					p.served = append(p.served, apiclient.BlockToSyncBlock(b, source))
				}
			}
			pull := func() string {
				res, err := p.conn.Pull(t.Context(), venueconn.PullOptions{})
				require.NoError(t, err)
				assert.Empty(t, res.Unwritten)
				assert.Empty(t, p.conn.missingTargets([]string{"de", "es"}))
				return p.read(t, target)
			}

			serve(map[string][2]string{"Files": {"Dateien", "Archivos"}})
			files := catalogString("Files", "de", "Dateien", "en", "Files", "es", "Archivos", "fr", "Fichiers")
			assert.Equal(t, stringCatalog(files), pull())
			assert.Equal(t, stringCatalog(files), pull(), "nothing to change")

			// Somebody adds Italian to the file, and a string to the document.
			files = catalogString("Files", "de", "Dateien", "en", "Files", "es", "Archivos", "fr", "Fichiers", "it", "File")
			require.NoError(t, writeProjectFile(p.root, target, stringCatalog(files)))
			added := catalogString("Folder", "en", "Folder")
			document := stringCatalog(catalogString("Files", "en", "Files", "fr", "Fichiers"), added)
			if target == source {
				document = stringCatalog(files, added)
			}
			require.NoError(t, writeProjectFile(p.root, source, document))
			serve(map[string][2]string{"Files": {"Dateien", "Archivos"}, "Folder": {"Ordner", "Carpeta"}})
			assert.Equal(t, stringCatalog(files, catalogString("Folder", "de", "Ordner", "en", "Folder", "es", "Carpeta")), pull())
		})
	}
}

func writeProjectFile(root, name, body string) error {
	return os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(body), 0o644)
}

package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
)

// A run writes each of its languages into a string catalog and leaves the
// others as they are. The first run and later ones, which read the texts from
// the cache, do the same. So do a run into the document itself and one into a
// file of its own, and a run that writes its files as it goes and one that
// writes a language once it has cleared its gate.
func TestUp_KeepsTheLanguagesOfACatalog(t *testing.T) {
	for _, target := range []string{"App.xcstrings", "out/App.xcstrings"} {
		for _, languages := range [][]model.LocaleID{{"de"}, {"de", "es"}, {"de", "es", "nl"}} {
			for _, flags := range [][]string{nil, {"--materialize"}} {
				t.Run(fmt.Sprint(target, languages, flags), func(t *testing.T) {
					c := newCatalogRun(t, target, languages, flags)

					c.write("App.xcstrings", values{"files": {"en-US": "Files", "fr": "Fichiers"}})
					c.write(target, values{"files": {"en-US": "Files", "fr": "Fichiers", "it": "File"}})
					first := c.up()
					c.has(first, "files", "Files", "Fichiers", "File")
					assert.Equal(t, first, c.up(), "nothing to do")

					// Somebody corrects the French and adds a string.
					all := c.read(first)
					all["files"]["fr"] = "Mes fichiers"
					c.write(target, all)
					document := values{"files": {"en-US": "Files", "fr": "Mes fichiers"}}
					if target == "App.xcstrings" {
						document = all
					}
					document["folder"] = map[string]string{"en-US": "Folder", "fr": "Dossier"}
					c.write("App.xcstrings", document)
					then := c.up()
					c.has(then, "files", "Files", "Mes fichiers", "File")
					c.has(then, "folder", "Folder", "Dossier", "")
					for _, l := range languages {
						assert.Equal(t, c.read(first)["files"][string(l)], c.read(then)["files"][string(l)])
					}
					assert.Equal(t, then, c.up(), "nothing to do")
				})
			}
		}
	}
}

// values are the strings of a catalog, by key and language.
type values map[string]map[string]string

type catalogRun struct {
	t                    *testing.T
	recipe, root, target string
	languages            []model.LocaleID
	flags                []string
}

func newCatalogRun(t *testing.T, target string, languages []model.LocaleID, flags []string) *catalogRun {
	recipe, root := convergeFixture(t, languages, gate.Gate{"translated": {Pct: 100}})
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Collections = []project.Collection{{
		Path: "App.xcstrings", Target: target, Format: &project.FormatSpec{Name: "xcstrings"},
	}}
	require.NoError(t, project.Save(recipe, proj))
	require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, target)), 0o755))
	return &catalogRun{t, recipe, root, target, languages, flags}
}

type catalogFile struct {
	SourceLanguage string                   `json:"sourceLanguage"`
	Strings        map[string]catalogString `json:"strings"`
	Version        string                   `json:"version"`
}

type catalogString struct {
	Localizations map[string]catalogValue `json:"localizations"`
}

type catalogValue struct {
	StringUnit struct {
		State string `json:"state"`
		Value string `json:"value"`
	} `json:"stringUnit"`
}

func (c *catalogRun) write(name string, strs values) {
	f := catalogFile{SourceLanguage: "en-US", Strings: map[string]catalogString{}, Version: "1.0"}
	for key, words := range strs {
		f.Strings[key] = catalogString{Localizations: map[string]catalogValue{}}
		for language, text := range words {
			var v catalogValue
			v.StringUnit.State, v.StringUnit.Value = "translated", text
			f.Strings[key].Localizations[language] = v
		}
	}
	b, err := json.MarshalIndent(f, "", "  ")
	require.NoError(c.t, err)
	require.NoError(c.t, os.WriteFile(filepath.Join(c.root, name), b, 0o644))
}

func (c *catalogRun) read(file string) values {
	var f catalogFile
	require.NoError(c.t, json.Unmarshal([]byte(file), &f), file)
	out := values{}
	for key, s := range f.Strings {
		out[key] = map[string]string{}
		for language, v := range s.Localizations {
			out[key][language] = v.StringUnit.Value
		}
	}
	return out
}

func (c *catalogRun) up() string {
	out, err := runUp(c.t, processOnlyApp(c.t), c.recipe, c.flags...)
	require.NoError(c.t, err, out)
	b, err := os.ReadFile(filepath.Join(c.root, c.target))
	require.NoError(c.t, err)
	return string(b)
}

// has asserts what the file holds of a string, "" for a language it has not.
func (c *catalogRun) has(file, key, english, french, italian string) {
	c.t.Helper()
	got := c.read(file)[key]
	assert.Equal(c.t, []string{english, french, italian}, []string{got["en-US"], got["fr"], got["it"]})
	for _, l := range c.languages {
		assert.NotEmpty(c.t, got[string(l)], l)
	}
}

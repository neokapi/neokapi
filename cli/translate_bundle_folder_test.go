package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/devenvtest"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// bundleFolder writes the catalogs `neokapi-i18n extract` leaves for two
// components, and returns the folder and the texts in it.
func bundleFolder(t *testing.T) (dir string, texts []string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "i18n")
	for file, words := range map[string][]string{
		"src/App.kbf.json":            {"Welcome to Acme", "Get started"},
		"src/pages/Settings.kbf.json": {"Notification sounds"},
	} {
		var blocks []string
		for i, w := range words {
			id := strings.TrimSuffix(file, ".kbf.json") + ".tsx:" + string(rune('1'+i)) + ":1"
			blocks = append(blocks, `{"id":"`+id+`","translatable":true,"type":"jsx:element","editions":{"":{"runs":[{"text":"`+w+`"}]}}}`)
			texts = append(texts, w)
		}
		source := strings.TrimSuffix(file, ".kbf.json") + ".tsx"
		path := filepath.Join(dir, filepath.FromSlash(file))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(`{"schemaVersion":"2.0","kind":"kapi-bundle",`+
			`"generator":{"id":"@neokapi/i18n-react","version":"3.0.0"},"project":{"id":"app","sourceLocale":"en"},`+
			`"documents":[{"id":"`+source+`","documentType":"jsx","path":"`+source+`","blocks":[`+strings.Join(blocks, ",")+`]}]}`), 0o644))
	}
	return dir, texts
}

// runKapi runs one kapi command as the binary does, with the tools of
// `kapi exec` mounted.
func runKapi(t *testing.T, args ...string) {
	t.Helper()
	cmd, app := newTestRoot(t)
	app.InitRegistries()
	cmd.AddCommand(NewToolCommands(app)...)
	log, err := runCLI(t, cmd, args...)
	require.NoError(t, err, log)
}

// sentTexts counts how often each text is sent to the demo provider while run
// works, over every call it makes.
func sentTexts(t *testing.T, texts []string, run func()) (calls int, sent map[string]int) {
	t.Helper()
	var mu sync.Mutex
	var exchanges []aiprovider.Exchange
	remove := aiprovider.AddRecorder(func(_ context.Context, ex aiprovider.Exchange) {
		mu.Lock()
		defer mu.Unlock()
		exchanges = append(exchanges, ex)
	})
	defer remove()
	run()

	mu.Lock()
	defer mu.Unlock()
	sent = map[string]int{}
	for _, ex := range exchanges {
		require.Equal(t, string(aiprovider.Demo), ex.Provider)
		request, err := json.Marshal(ex.Messages[len(ex.Messages)-1])
		require.NoError(t, err)
		for _, text := range texts {
			if strings.Contains(string(request), text) {
				sent[text]++
			}
		}
	}
	return len(exchanges), sent
}

// folderFiles reads every file under dir, by its path in it.
func folderFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		files[filepath.ToSlash(rel)] = string(data)
		return err
	}))
	return files
}

// translatedInto lists the languages every block of a catalog has.
func translatedInto(t *testing.T, catalog string, langs ...string) {
	t.Helper()
	for _, lang := range langs {
		runs := editionRuns(t, []byte(catalog), lang)
		assert.Len(t, runs, len(editionRuns(t, []byte(catalog), "")), "%s in %s", lang, catalog)
	}
}

// A folder of catalogs translated into one language after another keeps one
// file for each source, and each text is sent once for each language.
func TestTranslate_BundleFolderOneLanguageAfterAnother(t *testing.T) {
	t.Setenv("KAPI_NO_PROJECT", "1")
	for _, verb := range [][]string{{"translate"}, {"exec", "translate"}} {
		t.Run(strings.Join(verb, " "), func(t *testing.T) {
			dir, texts := bundleFolder(t)
			translate := func(lang string) {
				runKapi(t, append(slices.Clone(verb), dir, "--target-lang", lang, "--provider", "demo")...)
			}
			for _, lang := range []string{"fr", "de", "ja"} {
				_, sent := sentTexts(t, texts, func() { translate(lang) })
				for _, text := range texts {
					assert.Equal(t, 1, sent[text], "%q sent for %s", text, lang)
				}
			}
			files := folderFiles(t, dir)
			require.Len(t, files, 2, "one file for each source")
			for _, catalog := range files {
				translatedInto(t, catalog, "fr", "de", "ja")
			}
		})
	}
}

// A second run of the same language sends nothing and changes nothing.
func TestTranslate_BundleFolderSameLanguageAgain(t *testing.T) {
	t.Setenv("KAPI_NO_PROJECT", "1")
	dir, texts := bundleFolder(t)
	translate := func() { runKapi(t, "translate", dir, "--target-lang", "fr", "--provider", "demo") }
	translate()
	before := folderFiles(t, dir)

	calls, _ := sentTexts(t, texts, translate)

	assert.Zero(t, calls)
	assert.Equal(t, before, folderFiles(t, dir))
}

// With -o, and in a project whose collection has a target, the translation goes
// where that says and the source files keep their bytes. A run in a project
// stores its translations, and merge writes the files.
func TestTranslate_BundleFolderWithADestination(t *testing.T) {
	t.Run("-o", func(t *testing.T) {
		t.Setenv("KAPI_NO_PROJECT", "1")
		dir, _ := bundleFolder(t)
		before := folderFiles(t, dir)
		out := filepath.Join(t.TempDir(), "out")
		runKapi(t, "translate", dir, "--target-lang", "fr", "--provider", "demo", "-o", out)

		assert.Equal(t, before, folderFiles(t, dir))
		written := folderFiles(t, out)
		require.Len(t, written, 2)
		for _, catalog := range written {
			translatedInto(t, catalog, "fr")
		}
	})
	t.Run("project target", func(t *testing.T) {
		devenvtest.DataRoot(t)
		dir, _ := bundleFolder(t)
		recipe := filepath.Join(filepath.Dir(dir), "kapi.yaml")
		require.NoError(t, os.WriteFile(recipe, []byte("version: v1\nname: App\ndefaults:\n  source_language: en\n  target_languages: [fr]\n"+
			"collections:\n  - path: i18n/src/**/*.kbf.json\n    format: kbf\n    target: \"i18n/{lang}/{path}.kbf.json\"\n"), 0o644))
		before := folderFiles(t, dir)
		runKapi(t, "translate", filepath.Join(dir, "src"), "-p", recipe, "--target-lang", "fr", "--provider", "demo")
		runKapi(t, "merge", "-p", recipe)

		after := folderFiles(t, dir)
		for file, catalog := range before {
			assert.Equal(t, catalog, after[file])
		}
		for _, file := range []string{"fr/App.kbf.json", "fr/pages/Settings.kbf.json"} {
			require.Contains(t, after, file)
			translatedInto(t, after[file], "fr")
		}
	})
}

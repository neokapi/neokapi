package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// frenchProject writes a project that translates src/en.json into French. It
// returns the folder, the manifest and the source file.
func frenchProject(t *testing.T) (dir, recipe, src string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	recipe, src = filepath.Join(dir, "kapi.yaml"), filepath.Join(dir, "src", "en.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(src), 0o755))
	require.NoError(t, os.WriteFile(recipe, []byte(`version: v1
name: Pseudo
defaults:
  source_language: en
  target_languages: [fr]
collections:
  - name: app
    path: src/en.json
    target: "site/{lang}.json"
`), 0o644))
	require.NoError(t, os.WriteFile(src, []byte(`{"title": "Welcome"}`+"\n"), 0o644))
	return dir, recipe, src
}

// `kapi pseudo-translate` makes test text, so its language is qps in a project
// that translates into French too, unless --target-lang sets another (#5518).
func TestPseudoTranslate_UsesTheTestLanguageInAProject(t *testing.T) {
	for _, key := range []string{"KAPI_CONFIG_DIR", "XDG_DATA_HOME", "XDG_CACHE_HOME", "KAPI_PLUGINS_DIR"} {
		t.Setenv(key, t.TempDir())
	}
	t.Setenv("KAPI_PLUGINS_DIR_ONLY", "1")
	t.Setenv("KAPI_NO_PROJECT", "1")

	for _, tc := range []struct {
		name   string
		flags  []string
		lang   string
		stored string // what the run prints when it writes no file
	}{
		{"without the flag", nil, "qps",
			"The project has no target in qps, so `kapi merge` writes no file. Set -o to write one."},
		{"with a language of the project", []string{"--target-lang", "fr"}, "fr",
			"Run `kapi merge` to write target files."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, recipe, src := frenchProject(t)
			args := append([]string{"-p", recipe, src}, tc.flags...)

			out, err := runCLI(t, NewPseudoTranslateCmd(processOnlyApp(t)), args...)
			require.NoError(t, err, out)
			assert.Contains(t, out, tc.stored)

			out, err = runCLI(t, NewPseudoTranslateCmd(processOnlyApp(t)),
				append(args, "-o", filepath.Join(dir, "out", "{lang}.json"))...)
			require.NoError(t, err, out)
			data, err := os.ReadFile(filepath.Join(dir, "out", tc.lang+".json"))
			require.NoError(t, err, "the output is in %s: %s", tc.lang, out)
			assert.Contains(t, string(data), "Ŵ")
		})
	}
}

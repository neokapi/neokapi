package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/project"
)

// keptProjectFixture is a converged catalog whose context file keeps its
// legal.* strings as written.
func keptProjectFixture(t *testing.T) (*App, string, string) {
	t.Helper()
	devenvtest.DataRoot(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("KAPI_PLUGINS_DIR_ONLY", "1")
	t.Setenv("KAPI_PLUGINS_DIR", t.TempDir())
	t.Setenv("KAPI_NO_PROJECT", "1")

	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	}
	write(project.RecipeFileName, `version: v1
name: Kept
defaults:
  source_language: en
  target_languages: [fr]
  flow: converge
collections:
  - name: ui
    content:
      - path: src/en.json
        target: "src/{lang}.json"
flows:
  converge:
    steps:
      - tool: translate
        config: {provider: demo}
`)
	write("src/en.json"+project.ContextFileSuffix, "blocks:\n  - keys: [\"legal.*\"]\n    translate: false\n")
	write("src/en.json", `{"body":"Open the settings","legal":{"name":"Example Holdings AS"}}`)
	require.NoError(t, os.MkdirAll(filepath.Join(root, project.StateDirName), 0o755))
	t.Chdir(root)

	recipe := filepath.Join(root, project.RecipeFileName)
	a := &App{}
	a.InitRegistries()
	a.SourceLang = "en"
	cmd := NewEnvCommand(context.Background(), "up")
	a.AddFlowRunFlags(cmd)
	AddProjectFlag(cmd)
	require.NoError(t, cmd.Flags().Set("project", recipe))
	out, _ := runConverge(t, a, cmd, recipe)
	require.NotNil(t, out.Produced)
	assert.Equal(t, 1, *out.Produced, "the run translates the body and copies the kept string")
	return a, recipe, root
}

// A block a context file keeps as written is copied into the target, never
// translated, and never counted as owed: coverage counts the body alone, and
// a read of the source or of the translation marks it not translatable.
func TestContextFileTranslateFalseKeepsTheBlockAsWritten(t *testing.T) {
	_, recipe, root := keptProjectFixture(t)

	fr, err := os.ReadFile(filepath.Join(root, "src", "fr.json"))
	require.NoError(t, err)
	assert.Contains(t, string(fr), `"Example Holdings AS"`, "the kept string is written as it is")
	assert.NotContains(t, string(fr), `"Open the settings"`, "the body is translated")

	a, _, proj, units := freshStalenessCheck(t, recipe, root)
	ctx := t.Context()
	for _, path := range []string{units[0].SourcePath, units[0].TargetPath} {
		blocks, err := a.readBlocksAs(ctx, root, path, "", nil, "en")
		require.NoError(t, err)
		kept := map[string]bool{}
		for _, b := range blocks {
			kept[blockKey(b)] = !b.Translatable
			assert.Equal(t, !b.Translatable, b.KeptAsWritten(), "%s is marked for redaction as kept", blockKey(b))
		}
		assert.Equal(t, map[string]bool{"body": false, "legal.name": true}, kept, "read of %s", filepath.Base(path))
	}

	cov, err := a.ComputeShipCoverage(ctx, proj, root, units, nil)
	require.NoError(t, err)
	require.Len(t, cov, 1)
	assert.Equal(t, 1, cov[0].Total, "the kept string is owed no translation")
	assert.Equal(t, 100, cov[0].Pct["translated"])
}

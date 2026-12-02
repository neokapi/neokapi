package host

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCheckFormats_NamedBindingAnswersAsTheWholeResolution asks a binding
// made for named files and one made from the whole content about every file
// in a project, by relative and absolute name, and requires the same answers.
func TestCheckFormats_NamedBindingAnswersAsTheWholeResolution(t *testing.T) {
	isolateCheckExecution(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	writeCheckInput(t, root, "kapi.yaml", `version: v1
name: named-binding
defaults:
  source_language: en
  exclude:
    - "docs/drafts/**"
collections:
  - name: docs
    content:
      - path: "docs/api/*.txt"
        format:
          name: markdown
      - path: "docs/**/*.{md,txt}"
  - name: code
    content:
      - path: "src/**/*.go"
        comments:
          only: true
`)
	for _, rel := range []string{
		"docs/guide.md", "docs/api/ref.txt", "docs/api/ref.md", "docs/drafts/wip.md",
		"docs/notes.txt", "src/main.go", "src/util/strings.go", "README.md", "other/x.md",
	} {
		dir := filepath.Join(root, filepath.Dir(rel))
		require.NoError(t, os.MkdirAll(dir, 0o755))
		writeCheckInput(t, dir, filepath.Base(rel), "# Title\n")
	}
	require.NoError(t, os.Symlink(filepath.Join(root, "docs", "guide.md"), filepath.Join(root, "docs", "linked.md")))
	t.Chdir(root)

	app := &App{SourceLang: "en"}
	app.InitRegistries()
	binding := func(named bool) *checkFormats {
		cmd := executionCommand(t)
		cmd.Flags().String(projectFlagName, filepath.Join(root, "kapi.yaml"), "")
		f, ferr := app.newCheckFormatsFor(cmd, named)
		require.NoError(t, ferr)
		return f
	}
	whole := binding(false)
	require.NotEmpty(t, whole.byPath)

	asked := 0
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		require.NoError(t, werr)
		if d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		require.NoError(t, rerr)
		for _, name := range []string{rel, p} {
			// A fresh binding per file, so each answer is the first it gives.
			named := binding(true)
			wantRF, wantOK := whole.lookup(name)
			gotRF, gotOK := named.lookup(name)
			assert.Equal(t, wantOK, gotOK, name)
			assert.Equal(t, wantRF, gotRF, name)
			assert.Equal(t, whole.directivesFor(name), named.directivesFor(name), name)
			asked++
		}
		return nil
	}))
	assert.Greater(t, asked, 10)
}

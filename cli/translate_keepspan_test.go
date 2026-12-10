package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// kapi translate on a project whose voice keeps foreign words: the HTML
// reader marks the Latin, the translate tool hides it from the provider and
// puts it back, and the written page carries it as the source writes it while
// the words around it are translated.
func TestTranslate_KeepsTheSpansTheProjectVoiceKeeps(t *testing.T) {
	root := writeProjectRecipe(t, `version: v1
name: keep-spans
defaults:
  source_language: en
  target_languages: [fr]
  translate_after: none
  voice: keep-spans
collections:
  - name: Docs
    content:
      - path: "docs/*.html"
`)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".kapi", "voice.yaml"), []byte(`id: keep-spans
name: keep-spans
constraints:
  - id: foreign
    version: 1
    source: guide.md#foreign
    kind: keep_span
    statement: Foreign words stay as written.
    span:
      language: other
`), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "docs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "docs", "page.html"),
		[]byte(`<html><body><p>Hello <i lang="la">festina lente</i> world.</p></body></html>`), 0o644))
	readProjectContext(t, root)

	out := t.TempDir()
	cmd, _ := newTestRoot(t)
	log, err := runCLI(t, cmd, "translate", "-p", root, filepath.Join(root, "docs", "page.html"),
		"--target-lang", "fr", "--provider", "demo", "-o", out)
	require.NoError(t, err, log)

	page, err := os.ReadFile(filepath.Join(out, "page.html"))
	require.NoError(t, err)
	assert.Contains(t, string(page), `<i lang="la">festina lente</i>`, "the Latin is kept: %s", page)
	assert.Contains(t, string(page), "Bonjour", "the words around it are translated: %s", page)
}

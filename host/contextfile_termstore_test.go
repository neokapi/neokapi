package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A context file's channel can place a file under another profile, and the
// terms store follows that profile: ResolveTermsStore reads the context
// files with the recipe.
func TestResolveTermsStoreFollowsAContextFileChannel(t *testing.T) {
	t.Setenv("KAPI_NO_PROJECT", "")
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	for rel, body := range map[string]string{
		"kapi.yaml": `version: v1
name: termsplace
defaults:
  source_language: en
  target_languages: [fr]
profiles:
  app:
    channels: [desktop]
  web:
    channels: [site]
    termstore: web-terms
collections:
  - name: ui
    channel: app/desktop
    content:
      - path: "ui/*.json"
`,
		"ui/en.json":                             `{"a": "Save"}`,
		"ui/de.json":                             `{"a": "Speichern"}`,
		"ui/en.json" + project.ContextFileSuffix: "channel: web/site\n",
	} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	app, _ := contextOpsApp(t)
	configDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("KAPI_CONFIG_DIR", configDir)
	stores := filepath.Join(ConfigDir(), "terms")
	require.NoError(t, os.MkdirAll(stores, 0o755))
	webTerms := filepath.Join(stores, "web-terms.db")
	require.NoError(t, os.WriteFile(webTerms, nil, 0o600))
	cmd := newCheckCmd(t, root)

	sel, err := app.ResolveTermsStore(cmd, project.GovernancePoint{Path: "ui/en.json"})
	require.NoError(t, err)
	assert.Equal(t, "web", sel.Profile)
	assert.Equal(t, webTerms, sel.Path)

	// The file beside it has no context file, so it stays under app.
	sel, err = app.ResolveTermsStore(cmd, project.GovernancePoint{Path: "ui/de.json"})
	require.NoError(t, err)
	assert.Equal(t, "app", sel.Profile)
	assert.Empty(t, sel.Path)
}

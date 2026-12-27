package connector

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	coreproj "github.com/neokapi/neokapi/core/project"
)

const (
	rulesOn  = "version: v1\ndefaults:\n  redaction: {enabled: true, rules: names.yaml}\n"
	rulesOff = "version: v1\ndefaults:\n  redaction: {enabled: false}\n"
)

// writeTree writes files, by slash-separated path, beneath dir.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
}

// A connector reads nothing of a project whose kapi.yaml turns a redaction rule
// on, or has a redaction setting that cannot be read. The kapi.yaml of a file is
// in the file's folder or in any folder above it.
func TestFetchStopsAtRedactionRules(t *testing.T) {
	const text = `{"greeting":"Hello Ada"}`
	for _, tc := range []struct {
		name     string
		files    map[string]string
		paths    []string
		manifest string // the kapi.yaml that stops the fetch, empty for a fetch that goes on
		at       string // the setting that is on, empty for one that cannot be read
	}{
		{name: "no kapi.yaml", files: map[string]string{"en.json": text}},
		{name: "rules off", files: map[string]string{"en.json": text, "kapi.yaml": rulesOff}},
		{name: "a fault elsewhere in kapi.yaml", files: map[string]string{"en.json": text, "kapi.yaml": "version: v99\n"}},
		{name: "rules on", files: map[string]string{"en.json": text, "kapi.yaml": rulesOn}, manifest: "kapi.yaml", at: "defaults.redaction"},
		{name: "rules on, for another collection", files: map[string]string{
			"en.json":   text,
			"kapi.yaml": "version: v1\ncollections: [{path: en.json}, {path: legal.json, redaction: {enabled: true}}]\n",
		}, manifest: "kapi.yaml", at: "collections[1].redaction"},
		{name: "rules on in the project above", files: map[string]string{
			"web/locales/en.json": text, "web/kapi.yaml": rulesOn,
		}, manifest: "web/kapi.yaml", at: "defaults.redaction"},
		{name: "rules on above a project without", files: map[string]string{
			"web/en.json": text, "web/kapi.yaml": rulesOff, "kapi.yaml": rulesOn,
		}, manifest: "kapi.yaml", at: "defaults.redaction"},
		{name: "rules on in another project of the repository", files: map[string]string{
			"web/en.json": text, "api/kapi.yaml": rulesOn,
		}, paths: []string{"web/en.json"}},
		{name: "a named file", files: map[string]string{
			"web/en.json": text, "web/kapi.yaml": rulesOn,
		}, paths: []string{"web/en.json"}, manifest: "web/kapi.yaml", at: "defaults.redaction"},
		{name: "not YAML", files: map[string]string{"en.json": text, "kapi.yaml": "defaults: {redaction: "}, manifest: "kapi.yaml"},
		{name: "a setting that is not valid", files: map[string]string{"en.json": text, "kapi.yaml": "defaults: {redaction: {rules: names.yaml}}"}, manifest: "kapi.yaml"},
		{name: "too large to read", files: map[string]string{
			"en.json": text, "kapi.yaml": strings.Repeat("# padding\n", maxManifestBytes/10+1),
		}, manifest: "kapi.yaml"},
		{name: "a folder named kapi.yaml", files: map[string]string{"en.json": text, "kapi.yaml/en.json": text}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTree(t, dir, tc.files)
			items, err := setupFileConnector(t, dir).Fetch(t.Context(), platconn.FetchOptions{Paths: tc.paths})
			if tc.manifest == "" {
				require.NoError(t, err)
				assert.NotEmpty(t, items)
				return
			}
			assert.Empty(t, items)
			var stopped *RedactedSourceError
			require.ErrorAs(t, err, &stopped)
			assert.Equal(t, tc.manifest, stopped.Manifest)
			assert.Equal(t, tc.at, stopped.At)

			why, ok := refusal.Of(err)
			require.True(t, ok, "the message is written for a person")
			assert.Contains(t, why.Error(), "Nothing new was stored")
			assert.Contains(t, why.Error(), tc.manifest)
			assert.Contains(t, why.Error(), "still on the server")
			assert.NotContains(t, why.Error(), dir, "the message has no path of the server")
			if tc.at != "" {
				assert.Contains(t, why.Error(), tc.at)
				assert.Contains(t, why.Error(), "remove the rules")
				assert.Contains(t, why.Error(), "use kapi without the server")
			}
		})
	}
}

// The manifest behind a link is the one kapi reads, and a link out of the
// repository is a setting that cannot be read.
func TestFetchFollowsAManifestLinkInsideTheRoot(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	writeTree(t, dir, map[string]string{"en.json": `{"a":"b"}`, "config/kapi.yaml": rulesOn})
	require.NoError(t, os.Symlink(filepath.Join("config", "kapi.yaml"), filepath.Join(dir, "kapi.yaml")))
	_, err := setupFileConnector(t, dir).Fetch(t.Context(), platconn.FetchOptions{Paths: []string{"en.json"}})
	var stopped *RedactedSourceError
	require.ErrorAs(t, err, &stopped)
	assert.Equal(t, "defaults.redaction", stopped.At)

	writeTree(t, outside, map[string]string{"kapi.yaml": rulesOff})
	require.NoError(t, os.Remove(filepath.Join(dir, "kapi.yaml")))
	require.NoError(t, os.Symlink(filepath.Join(outside, "kapi.yaml"), filepath.Join(dir, "kapi.yaml")))
	_, err = setupFileConnector(t, dir).Fetch(t.Context(), platconn.FetchOptions{Paths: []string{"en.json"}})
	require.ErrorAs(t, err, &stopped)
	assert.Empty(t, stopped.At)
	assert.NotContains(t, err.Error(), outside)

	require.NoError(t, os.Remove(filepath.Join(dir, "kapi.yaml")))
	require.NoError(t, os.Symlink("missing.yaml", filepath.Join(dir, "kapi.yaml")))
	stopped = nil
	_, err = setupFileConnector(t, dir).Fetch(t.Context(), platconn.FetchOptions{Paths: []string{"en.json"}})
	require.ErrorAs(t, err, &stopped, "a link to a missing file")
	assert.Empty(t, stopped.At)
}

// A folder reached through a link has two folders above it, and the kapi.yaml
// of both applies.
func TestFetchReadsTheManifestWhereTheFileLies(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"legal/texts/en.json": `{"a":"b"}`, "legal/kapi.yaml": rulesOn})
	require.NoError(t, os.Symlink(filepath.Join("legal", "texts"), filepath.Join(dir, "shared")))
	_, err := setupFileConnector(t, dir).Fetch(t.Context(), platconn.FetchOptions{Paths: []string{"shared/en.json"}})
	var stopped *RedactedSourceError
	require.ErrorAs(t, err, &stopped)
	assert.Equal(t, "legal/kapi.yaml", stopped.Manifest)
}

// Rules added to a repository that was read before stop the next fetch, and
// the fetch after they are removed goes on.
func TestForgeFetchStopsWhenRulesAreAdded(t *testing.T) {
	checkoutRoot(t)
	h := gitHosts(t, "one")[0]
	c := forgeAt(t, "ws", h)
	assert.Contains(t, words(t, c), "Words of one")

	push := func(files map[string]string) {
		work := t.TempDir()
		gitRun(t, work, "clone", "-q", h.bare, "site")
		site := filepath.Join(work, "site")
		writeTree(t, site, files)
		gitRun(t, site, "add", "-A")
		gitRun(t, site, "commit", "-q", "-m", "change")
		gitRun(t, site, "push", "-q", "origin", "main")
	}
	push(map[string]string{coreproj.RecipeFileName: rulesOn, "README.md": "Words of Ada\n"})
	_, err := c.Fetch(t.Context(), platconn.FetchOptions{})
	var stopped *RedactedSourceError
	require.ErrorAs(t, err, &stopped)
	assert.Equal(t, "kapi.yaml", stopped.Manifest)

	push(map[string]string{coreproj.RecipeFileName: rulesOff})
	assert.Contains(t, words(t, c), "Words of Ada")
}

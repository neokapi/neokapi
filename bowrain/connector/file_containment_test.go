package connector

import (
	"os"
	"path/filepath"
	"testing"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// escapingPaths are the item paths a delivery must refuse to resolve. They are
// content — an item's stored Name or Path — not configuration the host chose.
var escapingPaths = []struct {
	name string
	path string
}{
	{"parent traversal", "../escaped.json"},
	{"deep traversal", "../../../../tmp/escaped.json"},
	{"traversal below a real directory", "locales/../../escaped.json"},
	{"absolute path", "/tmp/escaped.json"},
	{"absolute path with traversal", "/../../tmp/escaped.json"},
	{"traversal with a trailing segment", "..//../escaped.json"},
	{"what git keeps", ".git/fr.json"},
	{"what git keeps, in capitals", ".GIT/fr.json"},
	{"what git keeps, in capitals below", "sub/.Git/new/fr.json"},
}

// TestPublishStaysInsideTheConnectorRoot pins that delivery writes only within
// the checkout the connector was pointed at. The target path comes from stored
// content, and MkdirAll would otherwise create whatever directories were needed
// to reach a location outside it.
func TestPublishStaysInsideTheConnectorRoot(t *testing.T) {
	for _, tc := range escapingPaths {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			base := filepath.Join(root, "checkout")
			require.NoError(t, os.MkdirAll(base, 0o755))

			c := setupFileConnector(t, base)

			writeFile(t, base, "locales/en.json", `{"greeting":"Hello"}`)
			doc := translated(t, c, "locales/en.json", tc.path, map[string]string{"Hello": "Bonjour"})

			_, err := c.Publish(t.Context(), []platconn.DocumentTranslation{doc}, platconn.PublishOptions{})
			require.Error(t, err, "delivery outside the connector root must fail")

			// Nothing was created anywhere above the root.
			assertNoFilesOutside(t, root, base)
		})
	}
}

// TestPublishStillWritesNestedPaths guards the fix against over-tightening:
// a nested, relative target is the ordinary case and must keep working,
// including creating the directories it needs.
func TestPublishStillWritesNestedPaths(t *testing.T) {
	base := t.TempDir()
	c := setupFileConnector(t, base)

	writeFile(t, base, "locales/en/messages.json", `{"greeting":"Hello"}`)
	doc := translated(t, c, "locales/en/messages.json", "locales/fr/messages.json", map[string]string{"Hello": "Bonjour"})
	_, err := c.Publish(t.Context(), []platconn.DocumentTranslation{doc}, platconn.PublishOptions{})
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(base, "locales", "fr", "messages.json"))
}

// TestFetchStaysInsideTheConnectorRoot covers the read direction, where the
// same join happens against caller-supplied paths.
func TestFetchStaysInsideTheConnectorRoot(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "checkout")
	require.NoError(t, os.MkdirAll(base, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "secret.html"),
		[]byte("<html><body><p>secret</p></body></html>"), 0o600))

	c := setupFileConnector(t, base)

	_, err := c.Fetch(t.Context(), platconn.FetchOptions{Paths: []string{"../secret.html"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "outside the connector root")
}

// TestPublishReadsNoDocumentOutsideTheRoot covers the document a translation
// is written into: its path is stored content too.
func TestPublishReadsNoDocumentOutsideTheRoot(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "checkout")
	writeFile(t, root, "outside.json", `{"k":"v"}`)
	writeFile(t, base, "en.json", `{"k":"v"}`)
	writeFile(t, base, ".git/en.json", `{"k":"v"}`)
	c := setupFileConnector(t, base)
	doc := translated(t, c, "en.json", "fr.json", map[string]string{"v": "w"})

	for name, source := range map[string]string{
		"an absolute path":      filepath.Join(root, "outside.json"),
		"a path that leads out": "../outside.json",
		"a path inside .git":    ".git/en.json",
		"no path":               "",
	} {
		t.Run(name, func(t *testing.T) {
			doc := doc
			doc.Source = source
			report, err := c.Publish(t.Context(), []platconn.DocumentTranslation{doc}, platconn.PublishOptions{})
			require.NoError(t, err)
			assert.Equal(t, []platconn.LeftOut{{Path: "fr.json", Reason: platconn.LeftOutUnreadable}}, report.LeftOut)
			assert.NoFileExists(t, filepath.Join(base, "fr.json"))
		})
	}
}

// Discovery finds no content in the directory git keeps for itself, where a
// branch named like a page is a file named like one.
func TestListSkipsTheDirectoryOfGit(t *testing.T) {
	base := t.TempDir()
	writeFile(t, base, "docs/page.md", "Hello\n")
	writeFile(t, base, ".git/refs/heads/docs/page.md", "0123456789\n")
	items, err := setupFileConnector(t, base).List(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "docs/page.md", filepath.ToSlash(items[0].Path))
}

// assertNoFilesOutside fails if anything exists under root other than within
// the allowed subtree.
func assertNoFilesOutside(t *testing.T, root, allowed string) {
	t.Helper()
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(allowed, p)
		require.NoError(t, relErr)
		assert.NotContains(t, rel, "..", "file %q was written outside the connector root", p)
		return nil
	})
	require.NoError(t, err)
}

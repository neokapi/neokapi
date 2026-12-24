//go:build unix

package connector

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/core/rootpath"
)

// linkTree makes a connector root holding one real catalog, and beside it an
// outside directory holding a file the connector must never read or write.
func linkTree(t *testing.T) (base, outside, secret string) {
	t.Helper()
	root := t.TempDir()
	base = filepath.Join(root, "checkout")
	outside = filepath.Join(root, "outside")
	require.NoError(t, os.MkdirAll(filepath.Join(base, "locales"), 0o755))
	require.NoError(t, os.MkdirAll(outside, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(base, "locales", "en.json"), []byte(`{"greeting":"Hello"}`), 0o644))
	secret = filepath.Join(outside, "secret.json")
	require.NoError(t, os.WriteFile(secret, []byte(`{"secret":"outside the root"}`), 0o644))
	return base, outside, secret
}

func isEscape(err error) bool {
	var esc *rootpath.EscapeError
	return errors.As(err, &esc)
}

func TestFetchRefusesALinkOutOfTheRoot(t *testing.T) {
	base, _, secret := linkTree(t)
	require.NoError(t, os.Symlink(secret, filepath.Join(base, "locales", "fr.json")))
	c := setupFileConnector(t, base)

	t.Run("discovery skips the link", func(t *testing.T) {
		items, err := c.List(t.Context())
		require.NoError(t, err)
		var paths []string
		for _, it := range items {
			paths = append(paths, filepath.ToSlash(it.Path))
		}
		assert.Equal(t, []string{"locales/en.json"}, paths)

		fetched, err := c.Fetch(t.Context(), platconn.FetchOptions{})
		require.NoError(t, err)
		for _, it := range fetched {
			for _, b := range it.Blocks {
				assert.NotContains(t, b.SourceText(), "outside the root")
			}
		}
	})

	t.Run("a fetch that names the link is refused", func(t *testing.T) {
		_, err := c.Fetch(t.Context(), platconn.FetchOptions{Paths: []string{"locales/fr.json"}})
		require.Error(t, err)
		assert.True(t, isEscape(err), "want an escape error, got %v", err)
		assert.NotContains(t, err.Error(), "secret.json", "the error never names where the link points")
	})

	t.Run("a fetch through a directory link is refused", func(t *testing.T) {
		require.NoError(t, os.Symlink(filepath.Dir(secret), filepath.Join(base, "shared")))
		_, err := c.Fetch(t.Context(), platconn.FetchOptions{Paths: []string{"shared/secret.json"}})
		require.Error(t, err)
		assert.True(t, isEscape(err), "want an escape error, got %v", err)
	})
}

func TestFetchRefusesWhatIsNotARegularFile(t *testing.T) {
	base, _, _ := linkTree(t)
	require.NoError(t, syscall.Mkfifo(filepath.Join(base, "locales", "pipe.json"), 0o600))
	c := setupFileConnector(t, base)

	items, err := c.List(t.Context())
	require.NoError(t, err)
	for _, it := range items {
		assert.NotEqual(t, "pipe.json", it.Name, "a FIFO is not listed")
	}
	_, err = c.Fetch(t.Context(), platconn.FetchOptions{Paths: []string{"locales/pipe.json"}})
	require.ErrorIs(t, err, rootpath.ErrNotRegular)
}

func TestFetchFollowsALinkThatStaysInside(t *testing.T) {
	base, _, _ := linkTree(t)
	require.NoError(t, os.Symlink("en.json", filepath.Join(base, "locales", "en-GB.json")))
	c := setupFileConnector(t, base)
	items, err := c.Fetch(t.Context(), platconn.FetchOptions{Paths: []string{"locales/en-GB.json"}})
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.NotEmpty(t, items[0].Blocks)
}

// publishAt writes the translation of locales/en.json to path.
func publishAt(t *testing.T, c *FileConnector, path string) platconn.PublishReport {
	t.Helper()
	doc := translated(t, c, "locales/en.json", path, map[string]string{"Hello": "Bonjour"})
	report, err := c.Publish(t.Context(), []platconn.DocumentTranslation{doc}, platconn.PublishOptions{})
	require.NoError(t, err)
	return report
}

// A file a repository keeps as a link is left out and said to be one, wherever
// the link leads. The rest of the delivery goes on.
func TestPublishWritesThroughNoLink(t *testing.T) {
	const before = `{"greeting":"Salut"}`
	for _, tc := range []struct {
		name string
		// link is the name of the link in the checkout, and to where it leads.
		link, to string
		path     string
	}{
		{"the file is a link to another file", "fr.json", "real/fr.json", "fr.json"},
		{"the file is a link out of the checkout", "fr.json", "../outside/secret.json", "fr.json"},
		{"the file is a link to nothing", "fr.json", "real/none.json", "fr.json"},
		{"the directory is a link", "fr", "real", "fr/fr.json"},
		{"the directory is a link out of the checkout", "fr", "../outside", "fr/secret.json"},
		{"a new directory beneath a link", "fr", "real", "fr/new/app.json"},
		{"a new directory beneath a link out of the checkout", "fr", "../outside", "fr/new/app.json"},
		{"the directory is a link to what git keeps", "texts", ".git", "texts/fr.json"},
		{"a directory beneath such a link", "texts", ".git", "texts/info/fr.json"},
		{"a new directory beneath such a link", "texts", ".git", "texts/new/fr.json"},
		{"the file is a link to one git keeps", "fr.json", ".git/fr.json", "fr.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, outside, secret := linkTree(t)
			writeFile(t, base, "real/fr.json", before)
			writeFile(t, base, ".git/fr.json", before)
			writeFile(t, base, ".git/info/fr.json", before)
			require.NoError(t, os.Symlink(filepath.FromSlash(tc.to), filepath.Join(base, tc.link)))
			c := setupFileConnector(t, base)
			doc := translated(t, c, "locales/en.json", tc.path, map[string]string{"Hello": "Bonjour"})
			other := doc
			other.Path = "locales/fr.json"
			held := treeOf(t, filepath.Dir(base))

			report, err := c.Publish(t.Context(), []platconn.DocumentTranslation{doc, other}, platconn.PublishOptions{})
			require.NoError(t, err)
			assert.Equal(t, []platconn.LeftOut{{Path: tc.path, Reason: platconn.LeftOutLink}}, report.LeftOut)
			assert.Equal(t, 1, report.Files)

			held["checkout/locales/fr.json"] = `{"greeting":"Bonjour"}`
			assert.Equal(t, held, treeOf(t, filepath.Dir(base)), "nothing else is written, and no link is replaced")
			assert.NoDirExists(t, filepath.Join(outside, "new"))
			assert.FileExists(t, secret)

			// The write refuses the link by itself, for one put there after the
			// delivery was planned.
			to, err := c.resolve(tc.path)
			require.NoError(t, err)
			var link *rootpath.LinkError
			require.ErrorAs(t, c.publishFile(to, []byte("{}")), &link)
			assert.Equal(t, tc.link, link.Link)
			assert.Equal(t, held, treeOf(t, filepath.Dir(base)))
		})
	}
}

// treeOf is every file and link beneath dir with what it holds.
func treeOf(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			to, err := os.Readlink(p)
			tree[filepath.ToSlash(rel)] = "-> " + to
			return err
		}
		if d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(p)
		tree[filepath.ToSlash(rel)] = string(b)
		return err
	}))
	return tree
}

func TestPublishThroughARootThatIsALink(t *testing.T) {
	base, _, _ := linkTree(t)
	via := filepath.Join(t.TempDir(), "via")
	require.NoError(t, os.Symlink(base, via))
	c := setupFileConnector(t, via)
	assert.Equal(t, 1, publishAt(t, c, "locales/de.json").Files)
	assert.FileExists(t, filepath.Join(base, "locales", "de.json"))
}

// What git keeps for itself is no content, by its own name and through a link.
func TestWhatGitKeepsIsNotRead(t *testing.T) {
	const page = `{"greeting":"Kept by git"}`
	for _, tc := range []struct{ name, link, to, path string }{
		{"by its name", "", "", ".git/en.json"},
		{"in capitals", "", "", ".GIT/en.json"},
		{"in capitals below", "", "", "docs/.Git/en.json"},
		{"through a link to the directory", "texts", ".git", "texts/en.json"},
		{"through a link to a file", "en.json", ".git/en.json", "en.json"},
		{"through a link in a directory", "docs/en.json", "../.git/en.json", "docs/en.json"},
		{"through a link to a link", "texts", "again", "texts/en.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, _, _ := linkTree(t)
			writeFile(t, base, ".git/en.json", page)
			writeFile(t, base, "docs/.git/en.json", page)
			require.NoError(t, os.Symlink(".git", filepath.Join(base, "again")))
			if tc.link != "" {
				require.NoError(t, os.Symlink(filepath.FromSlash(tc.to), filepath.Join(base, tc.link)))
			}
			c := setupFileConnector(t, base)

			items, err := c.List(t.Context())
			require.NoError(t, err)
			require.Len(t, items, 1)
			assert.Equal(t, "locales/en.json", filepath.ToSlash(items[0].Path))

			_, err = c.Fetch(t.Context(), platconn.FetchOptions{Paths: []string{tc.path}})
			require.ErrorIs(t, err, errNotContent)

			// As the document a translation is written into.
			doc := translated(t, c, "locales/en.json", "locales/fr.json", map[string]string{"Hello": "Bonjour"})
			doc.Source = tc.path
			report, err := c.Publish(t.Context(), []platconn.DocumentTranslation{doc}, platconn.PublishOptions{})
			require.NoError(t, err)
			assert.Equal(t, []platconn.LeftOut{{Path: "locales/fr.json", Reason: platconn.LeftOutUnreadable}}, report.LeftOut)
			assert.NoFileExists(t, filepath.Join(base, "locales", "fr.json"))
		})
	}
}

// A target that is a hard link to a file outside the root is replaced by a
// rename: the name now holds the delivery, and the outside file its bytes.
func TestPublishNeverWritesThroughAHardLink(t *testing.T) {
	base, _, secret := linkTree(t)
	target := filepath.Join(base, "locales", "fr.json")
	require.NoError(t, os.Link(secret, target))
	c := setupFileConnector(t, base)
	assert.Equal(t, 1, publishAt(t, c, "locales/fr.json").Files)
	b, _ := os.ReadFile(secret)
	assert.JSONEq(t, `{"secret":"outside the root"}`, string(b), "the outside file is untouched")
	ti, err := os.Stat(target)
	require.NoError(t, err)
	si, err := os.Stat(secret)
	require.NoError(t, err)
	assert.False(t, os.SameFile(ti, si), "the name now holds a file of its own")
}

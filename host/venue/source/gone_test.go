package source

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// goneServer holds the file the checkout has, one it does not, and one of a
// pattern no file matches.
func goneServer(t *testing.T) *scopeServer {
	return newScopeServer(t, "proj1", []venue.TreeItem{
		{Path: "locales/en/app.json", ID: "item-app", Keys: []string{"greeting"}, Content: []string{"sha-app-old"}},
		{Path: "locales/en/gone.json", ID: "item-gone", Keys: []string{"farewell"}, Content: []string{"sha-gone"}},
		{Path: "i18n/one.json", ID: "item-one", Keys: []string{"k"}, Content: []string{"sha-one"}},
	})
}

func goneConnector(t *testing.T, srv *scopeServer) *Connector {
	t.Helper()
	conn := scopeConnector(t, srv.Server, "proj1")
	conn.project.Recipe.Collections = append(conn.project.Recipe.Collections, coreproj.Collection{
		Name:    "catalogs",
		Content: []coreproj.ContentItem{{Path: "i18n/*.json", Format: &coreproj.FormatSpec{Name: "json"}}},
	})
	return conn
}

// git runs one git command in dir, away from the developer's configuration.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

// A push reports the file that is gone and the one it left because no file
// matches its pattern. A dry run reports the same and sends nothing.
func TestPushReportsWhatIsGoneAndWhatItKept(t *testing.T) {
	for _, dry := range []bool{false, true} {
		srv := goneServer(t)
		res, err := goneConnector(t, srv).Push(context.Background(), venueconn.PushOptions{DryRun: dry})
		require.NoError(t, err)
		assert.Equal(t, []string{"locales/en/gone.json"}, res.Gone, "dry run %v", dry)
		assert.Equal(t, []string{"i18n/one.json"}, res.Kept, "dry run %v", dry)
		if dry {
			assert.Empty(t, srv.commits)
			continue
		}
		require.Len(t, srv.commits, 1)
		assert.Equal(t, []string{"locales/en/gone.json"}, srv.removals)
		assert.True(t, srv.commits[0].WholeRecipe)
	}
}

// A missing file that git still tracks is absent from this checkout, not
// deleted from the project. A staged deletion is a deletion.
func TestPushKeepsAMissingFileGitStillTracks(t *testing.T) {
	srv := goneServer(t)
	conn := goneConnector(t, srv)
	root := conn.project.Root
	gone := filepath.Join(root, "locales", "en", "gone.json")
	require.NoError(t, os.WriteFile(gone, []byte(`{"farewell":"Bye"}`), 0o644))
	git(t, root, "init", "-q")
	git(t, root, "add", "locales")
	require.NoError(t, os.Remove(gone))

	res, err := conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Empty(t, res.Gone)
	assert.ElementsMatch(t, []string{"i18n/one.json", "locales/en/gone.json"}, res.Kept)
	assert.Empty(t, srv.removals)

	git(t, root, "rm", "-q", "--cached", "locales/en/gone.json")
	res, err = conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"locales/en/gone.json"}, res.Gone)
	assert.Equal(t, []string{"locales/en/gone.json"}, srv.removals)
}

// A push to another stream reports nothing as gone, because only main retires.
func TestPushToAnotherStreamReportsNothingGone(t *testing.T) {
	conn := goneConnector(t, goneServer(t))
	conn.stream = "feature"
	held := venue.Tree{
		"locales/en/app.json":  {Path: "locales/en/app.json", ID: "a", Keys: []string{"greeting"}, Content: []string{"x"}},
		"locales/en/gone.json": {Path: "locales/en/gone.json", ID: "g", Keys: []string{"farewell"}, Content: []string{"y"}},
	}
	local := venue.Tree{"locales/en/app.json": held["locales/en/app.json"]}
	got := conn.absences(t.Context(), venue.Scope{"locales/en/*.json"}, local, &apiclient.TreeResponse{Items: []venue.TreeItem{held["locales/en/app.json"], held["locales/en/gone.json"]}})
	assert.Empty(t, got.gone)
	assert.Empty(t, got.kept)

	conn.preview = true
	got = conn.absences(t.Context(), venue.Scope{"locales/en/*.json"}, local, &apiclient.TreeResponse{Items: []venue.TreeItem{held["locales/en/app.json"], held["locales/en/gone.json"]}})
	assert.Equal(t, []string{"locales/en/gone.json"}, got.gone, "a preview records what the pull request removed")
}

// With no server tree to compare with, the push is authoritative over nothing.
func TestAbsencesWithoutAServerTree(t *testing.T) {
	conn := goneConnector(t, goneServer(t))
	got := conn.absences(t.Context(), venue.Scope{"locales/en/*.json"}, venue.Tree{"locales/en/app.json": {Path: "locales/en/app.json"}}, nil)
	assert.Empty(t, got.scope)
	assert.Empty(t, got.gone)
}

func TestGitTracked(t *testing.T) {
	ctx := t.Context()
	paths := []string{"docs/a.md", "docs/b.md", "vendor/kit/en.json"}

	t.Run("outside a checkout nothing is tracked", func(t *testing.T) {
		got, err := gitTracked(ctx, t.TempDir(), paths)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("a project below the top of the checkout, with a submodule", func(t *testing.T) {
		top := t.TempDir()
		root := filepath.Join(top, "site")
		require.NoError(t, os.MkdirAll(filepath.Join(root, "docs"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "docs", "a.md"), []byte("A"), 0o644))
		git(t, top, "init", "-q")
		git(t, top, "add", "site")
		git(t, top, "update-index", "--add", "--cacheinfo", "160000,1111111111111111111111111111111111111111,site/vendor/kit")

		got, err := gitTracked(ctx, root, paths)
		require.NoError(t, err)
		assert.Equal(t, []string{"docs/a.md", "vendor/kit/en.json"}, got)

		// Checked out, the submodule answers for its own files.
		require.NoError(t, os.MkdirAll(filepath.Join(root, "vendor", "kit", ".git"), 0o755))
		got, err = gitTracked(ctx, root, paths)
		require.NoError(t, err)
		assert.Equal(t, []string{"docs/a.md"}, got)
	})

	t.Run("a checkout git cannot read is an error, and removes nothing", func(t *testing.T) {
		srv := goneServer(t)
		conn := goneConnector(t, srv)
		require.NoError(t, os.WriteFile(filepath.Join(conn.project.Root, ".git"), []byte("gitdir: /nowhere/at/all\n"), 0o644))
		_, err := gitTracked(ctx, conn.project.Root, paths)
		require.Error(t, err)
		res, err := conn.Push(context.Background(), venueconn.PushOptions{})
		require.NoError(t, err)
		assert.Empty(t, res.Gone)
		assert.Empty(t, srv.removals)
	})
}

// A file the server has no item for is fresh, so its blocks travel even when
// another file holds the same text. A moved file keeps its item.
func TestArrivals(t *testing.T) {
	entry := func(path, id string, keys ...string) venue.TreeItem {
		e := venue.TreeItem{Path: path, ID: id, Keys: keys}
		for _, k := range keys {
			e.Content = append(e.Content, "sha-"+k)
		}
		return e
	}
	held := venue.Tree{"a.json": entry("a.json", "item-a", "one", "two", "three")}
	fresh, moved := arrivals(held, venue.Tree{
		"a.json": entry("a.json", "", "one", "two", "three"),
		"b.json": entry("b.json", "", "other"),
	})
	assert.Equal(t, map[string]bool{"b.json": true}, fresh)
	assert.False(t, moved)

	fresh, moved = arrivals(held, venue.Tree{"renamed.json": entry("renamed.json", "", "one", "two", "three")})
	assert.Empty(t, fresh)
	assert.True(t, moved)
}

// A .git that is a link counts as a checkout, wherever it leads.
func TestHoldsGit(t *testing.T) {
	dir, elsewhere := t.TempDir(), t.TempDir()
	assert.False(t, holdsGit(dir))
	assert.False(t, holdsGit(filepath.Join(dir, "missing")))
	for name, target := range map[string]string{"linked": elsewhere, "dangling": filepath.Join(elsewhere, "missing")} {
		sub := filepath.Join(dir, name)
		require.NoError(t, os.Mkdir(sub, 0o755))
		require.NoError(t, os.Symlink(target, filepath.Join(sub, ".git")))
		assert.True(t, holdsGit(sub), name)
	}
}

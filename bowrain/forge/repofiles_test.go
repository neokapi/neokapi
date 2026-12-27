package forge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepoFiles(t *testing.T) {
	file := func(name string) treeFile {
		return treeFile{Path: name, Mode: "100644", Type: "blob", SHA: "b-" + name}
	}
	folder := func(name, sha string) treeFile {
		return treeFile{Path: name, Mode: "040000", Type: "tree", SHA: sha}
	}
	link := func(name, sha string) treeFile {
		return treeFile{Path: name, Mode: linkMode, Type: "blob", SHA: sha}
	}
	trees := map[string][]treeFile{
		"release/1.0": {file("README.md"), folder("app", "t-app"), folder("docs", "t-docs"), link("latest", "to-docs"),
			{Path: "vendor", Mode: "160000", Type: "commit", SHA: "c1"}},
		"t-docs": {file("intro.md"), folder("de", "t-de")},
		"t-de":   {file("intro.de.md"), link("up.md", "to-up")},
		"t-app": {link("chain.md", "to-chain"), link("out.md", "to-out"), link("etc.md", "to-etc"), link("self.md", "to-self"),
			link("gone.md", "to-gone"), link("top", "to-top"), link("long.md", "to-long")},
	}
	blobs := map[string]string{
		"b-intro.md": "An introduction.", "to-docs": "docs", "to-up": "../intro.md", "to-chain": "../latest/de/up.md",
		"to-out": "../../other/x.md", "to-etc": "/etc/x.md", "to-self": "self.md", "to-gone": "../docs/fr/x.md", "to-top": "..",
		"to-long": strings.Repeat("./", maxLinkBytes/2) + "intro.md",
	}
	calls := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls[r.URL.Path]++
		id, blob := strings.CutPrefix(r.URL.Path, "/repos/acme/site/git/blobs/")
		if text, ok := blobs[id]; blob && ok {
			_, _ = w.Write([]byte(text))
			return
		}
		tree, ok := trees[strings.TrimPrefix(r.URL.Path, "/repos/acme/site/git/trees/")]
		switch {
		case strings.HasSuffix(r.URL.Path, "/access_tokens"):
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"ghs_x","expires_at":"2099-01-01T00:00:00Z"}`))
		case ok:
			_ = json.NewEncoder(w).Encode(map[string]any{"tree": tree})
		case strings.HasSuffix(r.URL.Path, "/large"):
			_ = json.NewEncoder(w).Encode(map[string]any{"tree": trees["t-docs"], "truncated": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	_, pemStr := testAppKeyPEM(t)
	app, err := NewGitHubApp("1", pemStr, "sec")
	require.NoError(t, err)
	require.NoError(t, app.SetAPIBase(srv.URL))
	files := app.Files(42, "acme/site", "release/1.0")

	for p, want := range map[string]struct {
		at     string
		exists bool
	}{
		"docs/intro.md":    {"docs/intro.md", true},
		"docs/fr/intro.md": {"docs/fr/intro.md", false},
		"docs/de":          {"docs/de", false},
		"README.md/x":      {"README.md/x", false},
		"vendor/x.md":      {"vendor/x.md", false},
		"latest/intro.md":  {"docs/intro.md", true},
		"latest/new.md":    {"docs/new.md", false},
		"docs/de/up.md":    {"docs/intro.md", true},
		"app/chain.md":     {"docs/intro.md", true},
		"app/gone.md":      {"docs/fr/x.md", false},
		"app/top/docs/new": {"docs/new", false},
	} {
		got, err := files.Find(t.Context(), p)
		require.NoError(t, err, p)
		assert.Equal(t, want.at, got.Path, p)
		assert.Equal(t, want.exists, got.Exists(), p)
	}
	for _, p := range []string{"app/out.md", "app/etc.md", "app/self.md", "app/long.md"} {
		_, err := files.Find(t.Context(), p)
		require.ErrorIs(t, err, ErrLink, p)
	}
	for at, n := range calls {
		if strings.Contains(at, "/git/trees/") {
			assert.Equal(t, 1, n, "%s is listed once", at)
		}
	}

	f, err := files.Find(t.Context(), "app/chain.md")
	require.NoError(t, err)
	text, err := files.Read(t.Context(), f)
	require.NoError(t, err)
	assert.Equal(t, "An introduction.", string(text))
	_, err = files.Read(t.Context(), RepoFile{Path: "docs/new.md"})
	require.Error(t, err)

	_, err = app.Files(42, "acme/site", "gone").Find(t.Context(), "README.md")
	require.True(t, IsNotFound(err), "a branch that does not exist is not a file that does not: %v", err)
	_, err = app.Files(42, "acme/site", "large").Find(t.Context(), "README.md")
	require.ErrorContains(t, err, "more files than GitHub lists")
}

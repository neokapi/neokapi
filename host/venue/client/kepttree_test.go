package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// treeVenue is a server with one tree. It answers a request that has the tag of
// its present tree without items, as HandleSyncTree does.
type treeVenue struct {
	*httptest.Server
	t *testing.T
	// text and state change the tree and its tag. A server without tags, an
	// older one, has older set.
	text, state string
	older       bool
	asked       []treeAsked
}

type treeAsked struct {
	Method    string   `json:"-"`
	Scope     []string `json:"scope"`
	Languages []string `json:"languages"`
	Have      string   `json:"have"`
}

func newTreeVenue(t *testing.T) *treeVenue {
	t.Helper()
	v := &treeVenue{t: t, text: "one", state: "s1"}
	v.Server = httptest.NewServer(http.HandlerFunc(v.serve))
	t.Cleanup(v.Close)
	return v
}

func (v *treeVenue) serve(w http.ResponseWriter, r *http.Request) {
	asked := treeAsked{Method: r.Method}
	if r.Method == http.MethodPost {
		assert.NoError(v.t, json.NewDecoder(r.Body).Decode(&asked))
	}
	v.asked = append(v.asked, asked)
	present := ""
	if !v.older {
		request, err := json.Marshal([]any{r.URL.String(), append([]string{}, asked.Scope...), append([]string{}, asked.Languages...)})
		assert.NoError(v.t, err)
		answer := bodyDigest(append(request, v.text...))
		present = "1." + v.state + "." + answer
		if strings.HasSuffix(asked.Have, "."+answer) {
			_ = json.NewEncoder(w).Encode(map[string]any{"unchanged": true, "tag": present, "ref": v.ref()})
			return
		}
	}
	body := map[string]any{"root_hash": v.text, "items": []any{map[string]any{"path": v.text + ".json"}}, "ref": v.ref(), "languages": asked.Languages}
	if present != "" {
		body["tag"] = present
	}
	_ = json.NewEncoder(w).Encode(body)
}

// ref is another one at each request, as when somebody changes a term.
func (v *treeVenue) ref() map[string]any {
	return map[string]any{"content": len(v.asked)}
}

func (v *treeVenue) last() treeAsked { return v.asked[len(v.asked)-1] }

func (v *treeVenue) client(dir string) *Client {
	c := NewWorkspaceClient(v.URL, "ws", "p1", "tok")
	c.KeepTrees(dir)
	return c
}

func path(tree *TreeResponse) string { return tree.Items[0].Path }

func TestKeptTrees_AreAskedForByTag(t *testing.T) {
	v, dir := newTreeVenue(t), filepath.Join(t.TempDir(), "trees")
	scope, languages := venue.Scope{"*.json"}, []string{"nb"}
	first, err := v.client(dir).TreeLacking(t.Context(), scope, languages)
	require.NoError(t, err)
	assert.Empty(t, v.last().Have)

	kept, err := v.client(dir).TreeLacking(t.Context(), scope, languages)
	require.NoError(t, err)
	assert.Equal(t, treeAsked{Method: http.MethodPost, Scope: scope, Languages: languages, Have: first.Tag}, v.last())
	assert.NotEqual(t, first.Ref, kept.Ref, "the ref is the present one")
	first.Ref, kept.Ref = nil, nil
	assert.Equal(t, first, kept)

	// The same tree in another state: the client keeps the new tag.
	v.state = "s2"
	kept, err = v.client(dir).TreeLacking(t.Context(), scope, languages)
	require.NoError(t, err)
	assert.Equal(t, "one.json", path(kept))
	assert.NotEqual(t, first.Tag, kept.Tag)
	again, err := v.client(dir).TreeLacking(t.Context(), scope, languages)
	require.NoError(t, err)
	assert.Equal(t, kept.Tag, v.last().Have)
	assert.Equal(t, "one.json", path(again))

	v.text = "two"
	changed, err := v.client(dir).TreeLacking(t.Context(), scope, languages)
	require.NoError(t, err)
	assert.Equal(t, "two.json", path(changed))
	_, err = v.client(dir).TreeLacking(t.Context(), scope, languages)
	require.NoError(t, err)
	assert.Equal(t, changed.Tag, v.last().Have)
}

// Each request keeps a tree of its own.
func TestKeptTrees_AreOfOneRequest(t *testing.T) {
	v, dir := newTreeVenue(t), t.TempDir()
	first, err := v.client(dir).Tree(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, http.MethodGet, v.last().Method)
	for name, ask := range map[string]func(c *Client) error{
		"another scope": func(c *Client) error { _, err := c.Tree(t.Context(), venue.Scope{"a/*"}); return err },
		"languages":     func(c *Client) error { _, err := c.TreeLacking(t.Context(), nil, []string{"nb"}); return err },
		"the overlay":   func(c *Client) error { _, err := c.OverlayTree(t.Context(), nil); return err },
	} {
		require.NoError(t, ask(v.client(dir)), name)
		assert.Empty(t, v.last().Have, name)
	}
	for name, c := range map[string]*Client{
		"another stream":    v.client(dir),
		"another project":   NewWorkspaceClient(v.URL, "ws", "p2", "tok"),
		"another workspace": NewWorkspaceClient(v.URL, "other", "p1", "tok"),
	} {
		c.KeepTrees(dir)
		if name == "another stream" {
			c.SetStream("feature")
		}
		_, err := c.Tree(t.Context(), nil)
		require.NoError(t, err)
		assert.Empty(t, v.last().Have, name)
	}

	// Only the last few are kept, and the first request was not among them.
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, files, keptTreeLimit)
	_, err = v.client(dir).Tree(t.Context(), nil)
	require.NoError(t, err)
	assert.Empty(t, v.last().Have)
	assert.NotEmpty(t, first.Tag)
}

// A tree in use stays, though others were fetched after it.
func TestKeptTrees_LeaveOutTheOldest(t *testing.T) {
	v, dir := newTreeVenue(t), t.TempDir()
	ask := func(scope string) {
		_, err := v.client(dir).Tree(t.Context(), venue.Scope{scope})
		require.NoError(t, err)
	}
	ask("in use")
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(files[0], old, old))
	ask("in use")
	used, err := os.Stat(files[0])
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), used.ModTime(), time.Minute)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "note.txt"), nil, 0o600))
	for i := range keptTreeLimit {
		ask(strconv.Itoa(i))
	}
	assert.NoFileExists(t, files[0])
	assert.FileExists(t, filepath.Join(dir, "note.txt"))
}

func TestKeptTrees_DamagedFileIsNoTree(t *testing.T) {
	v, dir := newTreeVenue(t), t.TempDir()
	first, err := v.client(dir).Tree(t.Context(), nil)
	require.NoError(t, err)
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	info, err := os.Stat(files[0])
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	whole, err := os.ReadFile(files[0])
	require.NoError(t, err)

	for name, data := range map[string]string{
		"empty": "", "cut short": string(whole[:len(whole)-9]), "a tag alone": first.Tag, "no tag": strings.SplitN(string(whole), "\n", 2)[1],
		"another tree": strings.Replace(string(whole), "one.json", "two.json", 1),
	} {
		require.NoError(t, os.WriteFile(files[0], []byte(data), 0o600))
		got, err := v.client(dir).Tree(t.Context(), nil)
		require.NoError(t, err, name)
		assert.Empty(t, v.last().Have, name)
		assert.Equal(t, "one.json", path(got), name)
		_, err = v.client(dir).Tree(t.Context(), nil)
		require.NoError(t, err)
		assert.Equal(t, first.Tag, v.last().Have, "%s: the tree is kept again", name)
	}

	// A body this kapi cannot read, from a kapi that could.
	body := `{"items": "in another form"}`
	require.NoError(t, os.WriteFile(files[0], []byte(first.Tag+" "+bodyDigest([]byte(body))+"\n"+body), 0o600))
	got, err := v.client(dir).Tree(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, "one.json", path(got))
	assert.Empty(t, v.last().Have, "the client asks again for the whole tree")
}

// A server without tags sends the whole tree each time, and nothing is kept.
func TestKeptTrees_AnOlderServer(t *testing.T) {
	v, dir := newTreeVenue(t), filepath.Join(t.TempDir(), "trees")
	v.older = true
	for range 2 {
		got, err := v.client(dir).Tree(t.Context(), venue.Scope{"*.json"})
		require.NoError(t, err)
		assert.Equal(t, "one.json", path(got))
		assert.Empty(t, v.last().Have)
	}
	assert.NoDirExists(t, dir)

	// A server that is set back to an older release does not know the tag.
	v.older = false
	_, err := v.client(dir).Tree(t.Context(), venue.Scope{"*.json"})
	require.NoError(t, err)
	v.older, v.text = true, "two"
	got, err := v.client(dir).Tree(t.Context(), venue.Scope{"*.json"})
	require.NoError(t, err)
	assert.NotEmpty(t, v.last().Have)
	assert.Equal(t, "two.json", path(got))
}

func TestKeptTrees_RefreshFetchesTheWholeTree(t *testing.T) {
	v, dir := newTreeVenue(t), t.TempDir()
	_, err := v.client(dir).Tree(t.Context(), nil)
	require.NoError(t, err)
	v.state = "s2"
	c := v.client(dir)
	c.RefreshTrees()
	whole, err := c.Tree(t.Context(), nil)
	require.NoError(t, err)
	assert.Empty(t, v.last().Have)
	_, err = v.client(dir).Tree(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, whole.Tag, v.last().Have, "the tree is kept")

	// A client that keeps nothing.
	c = NewWorkspaceClient(v.URL, "ws", "p1", "tok")
	c.KeepTrees("trees")
	c.RefreshTrees()
	_, err = c.Tree(t.Context(), nil)
	require.NoError(t, err)
	assert.NoDirExists(t, "trees")
}

// A failed request leaves the kept tree, and an answer without a tree to a client
// that has none is an error, for a push would take it for an empty stream.
func TestKeptTrees_AfterAFailure(t *testing.T) {
	v, dir := newTreeVenue(t), t.TempDir()
	first, err := v.client(dir).Tree(t.Context(), nil)
	require.NoError(t, err)
	answer := func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusForbidden) }
	serve := v.Config.Handler
	v.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { answer(w, r) })
	_, err = v.client(dir).Tree(t.Context(), nil)
	require.Error(t, err)
	answer = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"unchanged":true,"tag":"1.a.b"}`))
	}
	_, err = v.client(t.TempDir()).Tree(t.Context(), nil)
	require.ErrorContains(t, err, "sent no tree")
	_, err = NewWorkspaceClient(v.URL, "ws", "p1", "tok").Tree(t.Context(), nil)
	require.ErrorContains(t, err, "sent no tree")

	v.Config.Handler = serve
	_, err = v.client(dir).Tree(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, first.Tag, v.last().Have)
}

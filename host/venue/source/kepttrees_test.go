package source

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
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
		sum := sha256.Sum256(append(request, v.text...))
		answer := hex.EncodeToString(sum[:])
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

func (v *treeVenue) client(dir string) *apiclient.Client {
	c := apiclient.NewWorkspaceClient(v.URL, "ws", "p1", "tok")
	c.KeepTrees(treesIn(dir))
	return c
}

func treesIn(dir string) keptTrees {
	return keptTrees{open: func() (*storage.DB, error) { return storage.Open(filepath.Join(dir, treesFileName)) }}
}

// inTrees runs a statement on the trees kept in dir and returns the number of
// rows it changed.
func inTrees(t *testing.T, dir, statement string, args ...any) int64 {
	t.Helper()
	db, err := treesIn(dir).open()
	require.NoError(t, err)
	defer db.Close()
	res, err := db.ExecContext(t.Context(), statement, args...)
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	return n
}

func onlyPath(tree *apiclient.TreeResponse) string { return tree.Items[0].Path }

func TestKeptTrees_AreAskedForByTag(t *testing.T) {
	v, dir := newTreeVenue(t), t.TempDir()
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
	assert.Equal(t, "one.json", onlyPath(kept))
	assert.NotEqual(t, first.Tag, kept.Tag)
	again, err := v.client(dir).TreeLacking(t.Context(), scope, languages)
	require.NoError(t, err)
	assert.Equal(t, kept.Tag, v.last().Have)
	assert.Equal(t, "one.json", onlyPath(again))

	v.text = "two"
	changed, err := v.client(dir).TreeLacking(t.Context(), scope, languages)
	require.NoError(t, err)
	assert.Equal(t, "two.json", onlyPath(changed))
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
	for name, ask := range map[string]func(c *apiclient.Client) error{
		"another scope": func(c *apiclient.Client) error { _, err := c.Tree(t.Context(), venue.Scope{"a/*"}); return err },
		"languages":     func(c *apiclient.Client) error { _, err := c.TreeLacking(t.Context(), nil, []string{"nb"}); return err },
		"the overlay":   func(c *apiclient.Client) error { _, err := c.OverlayTree(t.Context(), nil); return err },
	} {
		require.NoError(t, ask(v.client(dir)), name)
		assert.Empty(t, v.last().Have, name)
	}
	for name, c := range map[string]*apiclient.Client{
		"another stream":    v.client(dir),
		"another project":   apiclient.NewWorkspaceClient(v.URL, "ws", "p2", "tok"),
		"another workspace": apiclient.NewWorkspaceClient(v.URL, "other", "p1", "tok"),
	} {
		c.KeepTrees(treesIn(dir))
		if name == "another stream" {
			c.SetStream("feature")
		}
		_, err := c.Tree(t.Context(), nil)
		require.NoError(t, err)
		assert.Empty(t, v.last().Have, name)
	}

	// Only the last few are kept, and the first request was not among them.
	assert.EqualValues(t, keptTreeLimit, inTrees(t, dir, `UPDATE trees SET used = used`))
	_, err = v.client(dir).Tree(t.Context(), nil)
	require.NoError(t, err)
	assert.Empty(t, v.last().Have)
	assert.NotEmpty(t, first.Tag)
}

// A tree in use stays, though others were fetched after it.
func TestKeptTrees_LeaveOutTheOldest(t *testing.T) {
	v, dir := newTreeVenue(t), t.TempDir()
	kept := func(scope string) bool {
		_, err := v.client(dir).Tree(t.Context(), venue.Scope{scope})
		require.NoError(t, err)
		return v.last().Have != ""
	}
	assert.False(t, kept("in use"))
	for i := range keptTreeLimit * 2 {
		assert.False(t, kept(strconv.Itoa(i)))
		assert.True(t, kept("in use"), i)
	}
	for i := range keptTreeLimit {
		assert.False(t, kept("other "+strconv.Itoa(i)))
	}
	assert.False(t, kept("in use"))
}

func TestKeptTrees_DamagedDatabaseIsNoTree(t *testing.T) {
	v, dir := newTreeVenue(t), t.TempDir()
	first, err := v.client(dir).Tree(t.Context(), nil)
	require.NoError(t, err)

	// A body this kapi cannot read, from a kapi that could: the client asks
	// again for the whole tree and keeps it.
	for _, body := range []string{`{"items": "in another form"}`, ""} {
		require.EqualValues(t, 1, inTrees(t, dir, `UPDATE trees SET body = ?`, []byte(body)))
		got, err := v.client(dir).Tree(t.Context(), nil)
		require.NoError(t, err)
		assert.Equal(t, "one.json", onlyPath(got))
		assert.Empty(t, v.last().Have)
		_, err = v.client(dir).Tree(t.Context(), nil)
		require.NoError(t, err)
		assert.Equal(t, first.Tag, v.last().Have)
	}

	damaged := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(damaged, treesFileName), []byte(strings.Repeat("no database ", 1000)), 0o600))
	for name, dir := range map[string]string{"damaged": damaged, "no such folder": filepath.Join(damaged, "none")} {
		for range 2 {
			got, err := v.client(dir).Tree(t.Context(), nil)
			require.NoError(t, err, name)
			assert.Empty(t, v.last().Have, name)
			assert.Equal(t, "one.json", onlyPath(got), name)
		}
	}
}

// Another push of the checkout keeps another tree while this one waits for its
// answer. The new tag of the older tree is not stored for that one.
func TestKeptTrees_AnotherPushInBetween(t *testing.T) {
	v, dir := newTreeVenue(t), t.TempDir()
	_, err := v.client(dir).Tree(t.Context(), nil)
	require.NoError(t, err)
	v.state = "s2"
	serve := v.Config.Handler
	v.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inTrees(t, dir, `UPDATE trees SET tag = '1.s3.other', body = replace(CAST(body AS TEXT), 'one.json', 'two.json')`)
		serve.ServeHTTP(w, r)
	})
	got, err := v.client(dir).Tree(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, "one.json", onlyPath(got))
	assert.EqualValues(t, 1, inTrees(t, dir, `UPDATE trees SET used = used WHERE tag = '1.s3.other'`))
}

// A server without tags sends the whole tree each time, and nothing is kept.
func TestKeptTrees_AnOlderServer(t *testing.T) {
	v, dir := newTreeVenue(t), t.TempDir()
	v.older = true
	for range 2 {
		got, err := v.client(dir).Tree(t.Context(), venue.Scope{"*.json"})
		require.NoError(t, err)
		assert.Equal(t, "one.json", onlyPath(got))
		assert.Empty(t, v.last().Have)
	}
	assert.Zero(t, inTrees(t, dir, `UPDATE trees SET used = used`))

	// A server that is set back to an older release does not know the tag.
	v.older = false
	_, err := v.client(dir).Tree(t.Context(), venue.Scope{"*.json"})
	require.NoError(t, err)
	v.older, v.text = true, "two"
	got, err := v.client(dir).Tree(t.Context(), venue.Scope{"*.json"})
	require.NoError(t, err)
	assert.NotEmpty(t, v.last().Have)
	assert.Equal(t, "two.json", onlyPath(got))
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
	c = apiclient.NewWorkspaceClient(v.URL, "ws", "p1", "tok")
	c.RefreshTrees()
	_, err = c.Tree(t.Context(), nil)
	require.NoError(t, err)
	assert.Empty(t, v.last().Have)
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
	_, err = apiclient.NewWorkspaceClient(v.URL, "ws", "p1", "tok").Tree(t.Context(), nil)
	require.ErrorContains(t, err, "sent no tree")

	v.Config.Handler = serve
	_, err = v.client(dir).Tree(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, first.Tag, v.last().Have)
}

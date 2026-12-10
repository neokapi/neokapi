package forge

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeGitData serves the GitHub git data API one CommitFiles call reads and
// writes, and records what it was sent.
type fakeGitData struct {
	compare  string // status of base against the tracked branch
	treeSHA  string // the tree the new tree call answers
	refFound bool
	tree     []map[string]any
	blobs    []string
	parents  []string
	refCalls []string
}

func (f *fakeGitData) server(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/site/compare/main...aaaa":
			_, _ = w.Write([]byte(`{"status": "` + f.compare + `"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/site/git/commits/aaaa":
			_, _ = w.Write([]byte(`{"tree": {"sha": "basetree"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/site/git/blobs":
			raw, _ := base64.StdEncoding.DecodeString(body["content"].(string))
			f.blobs = append(f.blobs, string(raw))
			_, _ = w.Write([]byte(`{"sha": "blob` + string(rune('0'+len(f.blobs))) + `"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/site/git/trees":
			assert.Equal(t, "basetree", body["base_tree"])
			for _, e := range body["tree"].([]any) {
				f.tree = append(f.tree, e.(map[string]any))
			}
			_, _ = w.Write([]byte(`{"sha": "` + f.treeSHA + `"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/site/git/commits":
			for _, p := range body["parents"].([]any) {
				f.parents = append(f.parents, p.(string))
			}
			_, _ = w.Write([]byte(`{"sha": "newcommit"}`))
		case r.URL.Path == "/repos/acme/site/git/refs/heads/bowrain/translations" && r.Method == http.MethodPatch:
			f.refCalls = append(f.refCalls, "patch")
			assert.Equal(t, true, body["force"])
			if !f.refFound {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"message": "Reference does not exist"}`))
				return
			}
			_, _ = w.Write([]byte(`{}`))
		case r.URL.Path == "/repos/acme/site/git/refs" && r.Method == http.MethodPost:
			f.refCalls = append(f.refCalls, "create")
			assert.Equal(t, "refs/heads/bowrain/translations", body["ref"])
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func commitReq() CommitRequest {
	return CommitRequest{
		Repo: Repo{Host: "github.com", Path: "acme/site"}, BaseSHA: "aaaa",
		TrackedBranch: "main", HeadBranch: "bowrain/translations", Message: "Converge",
		Files: []FileChange{
			{Path: "i18n/nb.json", Content: []byte(`{"a":"b"}`)},
			{Path: "bin/run", Content: []byte("#!/bin/sh"), Mode: "100755"},
			{Path: "old.json", Delete: true},
		},
	}
}

// The files become blobs in a tree over the base commit's tree, committed
// with the base as the only parent, and the head branch is created when it
// does not exist yet. A removed file is a tree entry with a null sha.
func TestCommitFiles(t *testing.T) {
	f := &fakeGitData{compare: "behind", treeSHA: "newtree"}
	srv := f.server(t)
	defer srv.Close()
	c := &githubClient{token: "tok", http: srv.Client(), baseURL: srv.URL}

	sha, err := c.CommitFiles(t.Context(), commitReq())
	require.NoError(t, err)
	assert.Equal(t, "newcommit", sha)
	assert.Equal(t, []string{`{"a":"b"}`, "#!/bin/sh"}, f.blobs)
	assert.Equal(t, []string{"aaaa"}, f.parents, "the changes sit on the commit they were made against")
	assert.Equal(t, []string{"patch", "create"}, f.refCalls)
	require.Len(t, f.tree, 3)
	assert.Equal(t, "100755", f.tree[1]["mode"])
	assert.Contains(t, f.tree[2], "sha")
	assert.Nil(t, f.tree[2]["sha"], "a removal is a null sha")
}

// Files that leave the base tree unchanged commit nothing and move no branch.
func TestCommitFiles_Unchanged(t *testing.T) {
	f := &fakeGitData{compare: "identical", treeSHA: "basetree"}
	srv := f.server(t)
	defer srv.Close()
	c := &githubClient{token: "tok", http: srv.Client(), baseURL: srv.URL}

	sha, err := c.CommitFiles(t.Context(), commitReq())
	require.NoError(t, err)
	assert.Empty(t, sha)
	assert.Empty(t, f.parents)
	assert.Empty(t, f.refCalls)
}

// A base commit the tracked branch does not hold is refused before anything
// is written.
func TestCommitFiles_BaseNotOnBranch(t *testing.T) {
	for _, status := range []string{"ahead", "diverged"} {
		f := &fakeGitData{compare: status}
		srv := f.server(t)
		c := &githubClient{token: "tok", http: srv.Client(), baseURL: srv.URL}
		_, err := c.CommitFiles(t.Context(), commitReq())
		require.ErrorIs(t, err, ErrBaseNotOnBranch, status)
		assert.Empty(t, f.blobs, status)
		srv.Close()
	}
}

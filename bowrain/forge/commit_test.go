package forge

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeGitData serves the GitHub git data API one CommitFiles call reads and
// writes, and records what it was sent.
type fakeGitData struct {
	compare  string   // status of base against the tracked branch
	treeSHAs []string // what each tree call answers, in order; "newtree" past the end
	refFound bool

	mu         sync.Mutex
	trees      [][]map[string]any // the entries of each tree call
	bases      []string           // the base_tree of each tree call
	blobs      []string
	parents    []string
	refCalls   []string
	inFlight   atomic.Int32
	maxFlight  atomic.Int32
	overlap    sync.Once
	overlapped chan struct{}
}

func (f *fakeGitData) entries() []map[string]any {
	var all []map[string]any
	for _, t := range f.trees {
		all = append(all, t...)
	}
	return all
}

func (f *fakeGitData) server(t *testing.T) *httptest.Server {
	f.overlapped = make(chan struct{})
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
			n := f.inFlight.Add(1)
			for m := f.maxFlight.Load(); n > m && !f.maxFlight.CompareAndSwap(m, n); m = f.maxFlight.Load() {
			}
			// Hold each blob request until a second one is in flight, so
			// the test sees whether they overlap. A client writing blobs one
			// at a time never opens the gate and fails on the timeout.
			if n >= 2 {
				f.overlap.Do(func() { close(f.overlapped) })
			}
			select {
			case <-f.overlapped:
			case <-time.After(5 * time.Second):
				t.Error("blob requests never overlapped")
			}
			f.inFlight.Add(-1)
			raw, _ := base64.StdEncoding.DecodeString(body["content"].(string))
			f.mu.Lock()
			f.blobs = append(f.blobs, string(raw))
			sha := fmt.Sprintf("blob%d", len(f.blobs))
			f.mu.Unlock()
			_, _ = w.Write([]byte(`{"sha": "` + sha + `"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/site/git/trees":
			var entries []map[string]any
			for _, e := range body["tree"].([]any) {
				entries = append(entries, e.(map[string]any))
			}
			f.mu.Lock()
			f.bases = append(f.bases, body["base_tree"].(string))
			f.trees = append(f.trees, entries)
			sha := "newtree"
			if n := len(f.trees); n <= len(f.treeSHAs) {
				sha = f.treeSHAs[n-1]
			}
			f.mu.Unlock()
			_, _ = w.Write([]byte(`{"sha": "` + sha + `"}`))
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

// Text files travel inside one tree request over the base commit's tree,
// with no blob request each. The tree is committed with the base as the
// only parent, and the head branch is created when it does not exist yet. A
// removed file is a tree entry with a null sha.
func TestCommitFiles(t *testing.T) {
	f := &fakeGitData{compare: "behind"}
	srv := f.server(t)
	defer srv.Close()
	c := &githubClient{token: "tok", http: srv.Client(), baseURL: srv.URL}

	sha, err := c.CommitFiles(t.Context(), commitReq())
	require.NoError(t, err)
	assert.Equal(t, "newcommit", sha)
	assert.Empty(t, f.blobs, "text files are written inline")
	assert.Equal(t, []string{"basetree"}, f.bases)
	assert.Equal(t, []string{"aaaa"}, f.parents, "the changes sit on the commit they were made against")
	assert.Equal(t, []string{"patch", "create"}, f.refCalls)
	tree := f.entries()
	require.Len(t, tree, 3)
	assert.Equal(t, `{"a":"b"}`, tree[0]["content"])
	assert.NotContains(t, tree[0], "sha")
	assert.Equal(t, "100755", tree[1]["mode"])
	assert.Equal(t, "#!/bin/sh", tree[1]["content"])
	assert.Contains(t, tree[2], "sha")
	assert.Nil(t, tree[2]["sha"], "a removal is a null sha")
	assert.NotContains(t, tree[2], "content")
}

// A binary file, or one too large to send inline, is written as a blob
// first, a few at a time, and its tree entry names the blob.
func TestCommitFiles_BlobsForBinaryAndLargeFiles(t *testing.T) {
	f := &fakeGitData{compare: "behind"}
	srv := f.server(t)
	defer srv.Close()
	c := &githubClient{token: "tok", http: srv.Client(), baseURL: srv.URL}

	req := commitReq()
	req.Files = []FileChange{{Path: "logo.png", Content: []byte{0x89, 'P', 'N', 'G', 0xff, 0xfe}}}
	for i := range 2 * blobWorkers {
		req.Files = append(req.Files, FileChange{
			Path: fmt.Sprintf("big/%d.json", i), Content: bytes.Repeat([]byte("x"), inlineFileMax+1),
		})
	}
	_, err := c.CommitFiles(t.Context(), req)
	require.NoError(t, err)
	assert.Len(t, f.blobs, len(req.Files))
	assert.LessOrEqual(t, f.maxFlight.Load(), int32(blobWorkers), "no more than blobWorkers blob requests at once")
	assert.Greater(t, f.maxFlight.Load(), int32(1), "blobs are written concurrently")
	for _, e := range f.entries() {
		assert.True(t, strings.HasPrefix(e["sha"].(string), "blob"), e["path"])
		assert.NotContains(t, e, "content")
	}
}

// Inline content past treeBatchBytes is sent as a chain of trees, each over
// the one before, and progress reaches every file.
func TestCommitFiles_ChainsTreesAndReportsProgress(t *testing.T) {
	f := &fakeGitData{compare: "behind", treeSHAs: []string{"tree1", "tree2", "tree3"}}
	srv := f.server(t)
	defer srv.Close()
	c := &githubClient{token: "tok", http: srv.Client(), baseURL: srv.URL}

	req := commitReq()
	req.Files = nil
	for i := range 9 { // 4 + 4 + 1 files of inlineFileMax
		req.Files = append(req.Files, FileChange{
			Path: fmt.Sprintf("i18n/%d.json", i), Content: bytes.Repeat([]byte("y"), inlineFileMax),
		})
	}
	var seen []int
	req.Progress = func(written, total int) {
		assert.Equal(t, len(req.Files), total)
		seen = append(seen, written)
	}
	_, err := c.CommitFiles(t.Context(), req)
	require.NoError(t, err)
	assert.Empty(t, f.blobs)
	assert.Equal(t, []string{"basetree", "tree1", "tree2"}, f.bases, "each tree is built over the last")
	for _, entries := range f.trees {
		size := 0
		for _, e := range entries {
			size += len(e["content"].(string))
		}
		assert.LessOrEqual(t, size, treeBatchBytes)
	}
	assert.Len(t, f.entries(), len(req.Files))
	require.NotEmpty(t, seen)
	assert.Equal(t, len(req.Files), seen[len(seen)-1])
}

// Files that leave the base tree unchanged commit nothing and move no branch.
func TestCommitFiles_Unchanged(t *testing.T) {
	f := &fakeGitData{compare: "identical", treeSHAs: []string{"basetree"}}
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
		assert.Empty(t, f.trees, status)
		srv.Close()
	}
}

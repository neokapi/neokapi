package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreobserve "github.com/neokapi/neokapi/core/observe"
)

// A request for a tree is traced step by step. A trace leaves the workspace, so
// a step has one of these fixed names, and what it holds is a number.
func TestSyncTree_IsTracedByStep(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	store := func(texts ...string) {
		blocks := make([]*model.Block, len(texts))
		for i, text := range texts {
			blocks[i] = model.NewBlock(text, text)
		}
		require.NoError(t, srv.ContentStore.StoreBlocksForItem(t.Context(), pid, "main", "secret-name.json", blocks))
	}
	store("One", "Two")

	ask := func(body string) *spanRecorder {
		rec := &spanRecorder{}
		coreobserve.Register(rec)
		defer coreobserve.Register(nil)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+pid+"/sync/main/tree", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return rec
	}

	rec := ask(`{"scope":["secret-*"],"languages":["fr","de"]}`)
	var steps []string
	for _, sp := range rec.spans {
		steps = append(steps, sp.name)
		assert.True(t, sp.ended, "%s is ended", sp.name)
		for k, v := range sp.attrs {
			assert.Regexp(t, `^[0-9]+$`, v, "%s of %s is a number", k, sp.name)
		}
	}
	assert.Equal(t, []string{
		"sync tree: read state", "sync tree: load", "sync tree: mark missing translations", "sync tree: mark decided",
		"sync tree: read ref", "sync ref: content", "sync ref: context", "sync ref: decisions", "sync ref: terms",
		"sync tree: fingerprint", "sync answer: encode", "sync answer: compress", "sync answer: send",
	}, steps)
	assert.Equal(t, map[string]string{"files": "1", "texts": "2"}, rec.byName("sync tree: load")[0].attrs)
	assert.Equal(t, "sync tree: read ref", rec.byName("sync ref: decisions")[0].parent)
	assert.Equal(t, rec.byName("sync answer: compress")[0].attrs["bytes"], rec.byName("sync answer: send")[0].attrs["bytes"])

	fingerprint := func(rec *spanRecorder) map[string]string { return rec.byName("sync tree: fingerprint")[0].attrs }
	const never, same, changed = "never", "same", "changed"
	want := map[string]map[string]string{
		never:   {"asked_before": "0", "unchanged": "0", "kept": "0"},
		same:    {"asked_before": "1", "unchanged": "1", "kept": "0"},
		changed: {"asked_before": "1", "unchanged": "0", "kept": "0"},
	}
	assert.Equal(t, want[never], fingerprint(rec))
	assert.Equal(t, want[same], fingerprint(ask(`{"scope":["secret-*"],"languages":["fr","de"]}`)))
	assert.Equal(t, want[never], fingerprint(ask(`{"scope":["secret-*"],"languages":["fr"]}`)), "another set of languages is another tree")
	assert.Equal(t, want[never], fingerprint(ask(`{"languages":["fr","de"]}`)), "another scope is another tree")
	store("One", "Three")
	assert.Equal(t, want[changed], fingerprint(ask(`{"scope":["secret-*"],"languages":["fr","de"]}`)))
	assert.Equal(t, want[same], fingerprint(ask(`{"scope":["secret-*"],"languages":["fr","de"]}`)))
}

func TestTreesAsked_IsBounded(t *testing.T) {
	var asked treesAsked
	for i := range treesAskedLimit + 1 {
		before, _ := asked.note(treeAsked("p", string(rune('a'+i)), "", nil, nil), "tag")
		assert.False(t, before)
	}
	assert.Len(t, asked.tags, 1)
}

package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/storage/compression"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/core/workspace/workspacetest"
	"github.com/neokapi/neokapi/host/venue/client"
)

// treeProject is a project with a file of n texts on a running server.
func treeProject(t *testing.T, n int) (srv *Server, at, token, pid string) {
	t.Helper()
	srv, token = newTestServer(t)
	pid = createProject(t, srv, token)
	blocks := make([]*model.Block, n)
	for i := range blocks {
		blocks[i] = model.NewBlock("b"+strconv.Itoa(i), "Text number "+strconv.Itoa(i))
	}
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(t.Context(), pid, "main", "a.json", blocks))
	ts := httptest.NewServer(srv.GetEcho())
	t.Cleanup(ts.Close)
	return srv, ts.URL, token, pid
}

// sentAnswer is an answer as the server sent it, before anything unpacks it.
type sentAnswer struct {
	status int
	header http.Header
	length int64
	body   []byte
}

// askAccepting sends a request with encoding as its Accept-Encoding header. An
// empty encoding sends no such header.
func askAccepting(t *testing.T, address, token, encoding string) sentAnswer {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	if encoding != "" {
		req.Header.Set("Accept-Encoding", encoding)
	}
	asSent := &http.Transport{DisableCompression: true}
	defer asSent.CloseIdleConnections()
	resp, err := asSent.RoundTrip(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return sentAnswer{status: resp.StatusCode, header: resp.Header, length: resp.ContentLength, body: body}
}

func gunzip(t *testing.T, data []byte) []byte {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(data))
	require.NoError(t, err)
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	return out
}

func TestSyncTree_IsCompressedAsTheRequestAcceptsIt(t *testing.T) {
	_, at, token, pid := treeProject(t, 200)
	address := at + "/api/v1/projects/" + pid + "/sync/main/tree"
	plain := askAccepting(t, address, token, "")
	require.Equal(t, http.StatusOK, plain.status)
	var tree treeJSON
	require.NoError(t, json.Unmarshal(plain.body, &tree))
	require.Len(t, tree.Items[0].Keys, 200)

	unzstd := func(t *testing.T, data []byte) []byte {
		out, err := compression.NewPool(nil).Decompress(data)
		require.NoError(t, err)
		return out
	}
	asIs := func(_ *testing.T, data []byte) []byte { return data }
	for accepts, answer := range map[string]struct {
		encoding string
		read     func(*testing.T, []byte) []byte
	}{
		"":                          {"", asIs},
		"identity":                  {"", asIs},
		"br, deflate":               {"", asIs},
		"*":                         {"", asIs},
		"gzip;q=0":                  {"", asIs},
		"zstd;q=0.0, br":            {"", asIs},
		"gzip":                      {"gzip", gunzip},
		"GZIP":                      {"gzip", gunzip},
		"br;q=1.0, gzip; q=0.5":     {"gzip", gunzip},
		"zstd;q=0, gzip":            {"gzip", gunzip},
		"zstd, gzip":                {"zstd", unzstd},
		"gzip, deflate, br, zstd":   {"zstd", unzstd},
		"gzip;q=0.8, zstd ; q=0.01": {"zstd", unzstd},
	} {
		t.Run("accepts "+accepts, func(t *testing.T) {
			got := askAccepting(t, address, token, accepts)
			assert.Equal(t, http.StatusOK, got.status)
			assert.Equal(t, answer.encoding, got.header.Get("Content-Encoding"))
			assert.Contains(t, got.header.Values("Vary"), "Accept-Encoding")
			assert.Equal(t, int64(len(got.body)), got.length, "the header has the length of what is sent")
			assert.JSONEq(t, string(plain.body), string(answer.read(t, got.body)))
			if answer.encoding != "" {
				assert.Less(t, len(got.body), len(plain.body)*2/3)
			}
		})
	}
}

// The client of kapi reads a compressed tree through Go's transport. Wherever
// the answer ends early, the client returns an error or the whole tree, and
// never a tree with less in it.
func TestSyncTree_AnAnswerThatEndsEarlyIsNoShorterTree(t *testing.T) {
	_, at, token, pid := treeProject(t, 200)
	target, err := url.Parse(at)
	require.NoError(t, err)

	var length int64
	through := func(t *testing.T, change func(*http.Response)) *client.Client {
		proxy := httputil.NewSingleHostReverseProxy(target)
		proxy.ErrorLog = log.New(io.Discard, "", 0)
		proxy.ModifyResponse = func(resp *http.Response) error {
			if resp.Header.Get("Content-Encoding") != "gzip" {
				return errors.New("Go's transport asks for gzip and unpacks it")
			}
			length = resp.ContentLength
			change(resp)
			return nil
		}
		ts := httptest.NewServer(proxy)
		t.Cleanup(ts.Close)
		return client.NewWorkspaceClient(ts.URL, "test", pid, token)
	}
	whole, err := through(t, func(*http.Response) {}).Tree(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, whole.Items, 1)
	require.Len(t, whole.Items[0].Keys, 200)
	require.Positive(t, length)

	t.Run("the connection breaks", func(t *testing.T) {
		tree, err := through(t, func(resp *http.Response) {
			resp.Body = io.NopCloser(io.MultiReader(io.LimitReader(resp.Body, length/2), iotest.ErrReader(errors.New("broken"))))
		}).Tree(t.Context(), nil)
		require.Error(t, err)
		assert.Nil(t, tree)
	})

	// Without the length in the header, only the content shows that something
	// is missing.
	var end int64
	c := through(t, func(resp *http.Response) {
		resp.Body = io.NopCloser(io.LimitReader(resp.Body, end))
		resp.ContentLength = -1
		resp.Header.Del("Content-Length")
	})
	ends := []int64{0, 1, 9, 10, 11}
	for part := int64(1); part < 20; part++ {
		ends = append(ends, length*part/20)
	}
	for missing := int64(24); missing > 0; missing-- {
		ends = append(ends, length-missing)
	}
	failed := 0
	for _, end = range ends {
		tree, err := c.Tree(t.Context(), nil)
		if err != nil {
			failed++
			assert.Nil(t, tree, "%d of %d bytes", end, length)
			continue
		}
		assert.Equal(t, whole, tree, "%d of %d bytes", end, length)
	}
	assert.GreaterOrEqual(t, failed, 24, "an answer without a part of the tree is an error")
}

// The read of context objects is written while the server reads them, one frame
// after another, so it is sent as it is.
func TestReadContextObjects_IsNotCompressed(t *testing.T) {
	cs := newContextObjectSQLiteStore(t)
	pid := seedContextObjectProject(t, cs)
	at := contextObjectSQLiteServer(t, cs, "member-a", platauth.PermViewContent|contextObjectWritePermission)
	id := fmt.Sprintf("%024d", 1)
	name := workspace.SegmentName("w1", id)
	data := workspacetest.Segment("prj", id, strings.Repeat("x", 4096))
	require.NoError(t, contextRemote(t, at, "ws", pid, "unused").Put(t.Context(), workspace.Object{Name: name, Data: data}))

	got := askAccepting(t, at+"/api/v1/ws/"+pid+"/context/objects/read?names="+url.QueryEscape(name), "unused", "zstd, gzip")
	require.Equal(t, http.StatusOK, got.status)
	assert.Equal(t, client.ContextObjectStreamType, got.header.Get("Content-Type"))
	assert.Empty(t, got.header.Get("Content-Encoding"))
	assert.Contains(t, string(got.body), string(data), "the frame has the object as it is stored")
}

// heldTrees is a client.TreeKeeper in memory.
type heldTrees map[string]client.KeptTree

func (h heldTrees) Load(_ context.Context, request string) (client.KeptTree, error) {
	return h[request], nil
}

func (h heldTrees) Save(_ context.Context, request string, t client.KeptTree) error {
	h[request] = t
	return nil
}

func (h heldTrees) Retag(_ context.Context, request, had, tag string) error {
	if t := h[request]; t.Tag == had {
		t.Tag = tag
		h[request] = t
	}
	return nil
}

// The client of kapi keeps a tree and asks the server for it by its tag. It
// returns the tree a client without a kept one gets, before and after a change.
func TestSyncTree_TheClientKeepsATree(t *testing.T) {
	srv, at, token, pid := treeProject(t, 50)
	target, err := url.Parse(at)
	require.NoError(t, err)
	var length int64
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.ModifyResponse = func(resp *http.Response) error { length = resp.ContentLength; return nil }
	ts := httptest.NewServer(proxy)
	t.Cleanup(ts.Close)
	held := heldTrees{}
	fetch := func(held heldTrees) (*client.TreeResponse, int64) {
		t.Helper()
		c := client.NewWorkspaceClient(ts.URL, "test", pid, token)
		c.KeepTrees(held)
		tree, err := c.TreeLacking(t.Context(), nil, []string{"fr"})
		require.NoError(t, err)
		require.Len(t, tree.Items, 1)
		return tree, length
	}

	first, whole := fetch(held)
	kept, short := fetch(held)
	assert.Equal(t, first, kept)
	assert.Less(t, short, whole/4, "the answer has no items")

	require.NoError(t, srv.ContentStore.StoreBlocksForItem(t.Context(), pid, "main", "a.json", []*model.Block{model.NewBlock("b7", "Another text")}))
	changed, length := fetch(held)
	assert.Greater(t, length, whole/2)
	assert.NotEqual(t, first.Items, changed.Items)
	anew, _ := fetch(heldTrees{})
	assert.Equal(t, anew, changed)
	kept, short = fetch(held)
	assert.Equal(t, anew, kept)
	assert.Less(t, short, whole/4)
}

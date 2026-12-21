package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/venue"
)

// These responses are built from maps. Each is asked for repeatedly and must
// come back byte for byte the same, in its documented order: an answer that
// reorders itself defeats response caching and makes two identical answers
// diff as changed.

func TestInfoResponseIsStable(t *testing.T) {
	e := newListOrderTestServer(t).GetEcho()

	var first string
	for i := range 20 {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/info", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		if i == 0 {
			first = rec.Body.String()
			var info InfoResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &info))
			require.Greater(t, len(info.ConnectorTypes), 1, "the server registers more than one connector type")
			for j := 1; j < len(info.ConnectorTypes); j++ {
				assert.Less(t, info.ConnectorTypes[j-1].Name, info.ConnectorTypes[j].Name, "connector types are sorted by name")
			}
			continue
		}
		assert.Equal(t, first, rec.Body.String())
	}
}

// A pull lists the media of the items it returns by item name, the same on
// every call.
func TestSyncPullMediaIsStable(t *testing.T) {
	srv, token := newTestServer(t)
	e := srv.GetEcho()
	pid := createProject(t, srv, token)
	items := []string{"f.json", "b.json", "e.json", "a.json", "d.json", "c.json"}
	var blocks []pushBlockItem
	for i, item := range items {
		blocks = append(blocks, pushBlockItem{ID: "b" + item, Text: "Text " + strconv.Itoa(i), ItemName: item})
	}
	pushBlocks(t, srv, e, "Bearer "+token, pid, blocks)
	for _, item := range items {
		require.NoError(t, srv.ContentStore.StoreAsset(t.Context(), pid, "main", &venue.Asset{
			ID: "asset-" + item, ProjectID: pid, ItemName: item, SourceID: "img", BlobKey: "blob-" + item, MimeType: "image/png", Filename: "img.png",
		}))
	}

	var first string
	for i := range 20 {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+pid+"/sync/main/pull?cursor=0", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		if i == 0 {
			first = rec.Body.String()
			var resp struct {
				Media []struct {
					ItemName string `json:"item_name"`
				} `json:"media"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
			var got []string
			for _, m := range resp.Media {
				got = append(got, m.ItemName)
			}
			assert.Equal(t, []string{"a.json", "b.json", "c.json", "d.json", "e.json", "f.json"}, got)
			continue
		}
		assert.Equal(t, first, rec.Body.String())
	}
}

// The platform-config audit record names the changed keys in sorted order.
func TestJoinKeysIsSorted(t *testing.T) {
	m := map[string]json.RawMessage{"zeta": nil, "alpha": nil, "mu": nil, "beta": nil, "omega": nil}
	for range 20 {
		assert.Equal(t, "alpha,beta,mu,omega,zeta", joinKeys(m))
	}
}

func newListOrderTestServer(t *testing.T) *Server {
	t.Helper()
	cfg := DefaultConfig()
	cfg.JWTSecret = "secret"
	srv := shutdownOnCleanup(t, NewServer(cfg))
	initTestStores(t, srv)
	return srv
}

package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A push's scope can list hundreds of excluded files, which as a query string
// passes the CDN's URL limit, so the scope travels in a POST body.
func TestTreeSendsTheScopeInTheBody(t *testing.T) {
	scope := venue.Scope{"docs/**/*.md"}
	for i := range 500 {
		scope = append(scope, "!docs/assets/image-"+strings.Repeat("x", 20)+string(rune('a'+i%26))+".png")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/v1/ws/p1/sync/main/tree", r.URL.Path)
		assert.Empty(t, r.URL.RawQuery)
		var body struct {
			Scope []string `json:"scope"`
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, []string(scope), body.Scope)
		_, _ = w.Write([]byte(`{"root_hash":"r","items":[]}`))
	}))
	defer srv.Close()

	tree, err := NewWorkspaceClient(srv.URL, "ws", "p1", "tok").Tree(t.Context(), scope)
	require.NoError(t, err)
	assert.Equal(t, "r", tree.RootHash)
}

// A server that predates the POST route gets the scope as a query string.
func TestTreeFallsBackToAQueryOnAnOlderServer(t *testing.T) {
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		assert.Equal(t, []string{"docs/**"}, r.URL.Query()["scope"])
		_, _ = w.Write([]byte(`{"root_hash":"r","items":[]}`))
	}))
	defer srv.Close()

	_, err := NewWorkspaceClient(srv.URL, "ws", "p1", "tok").Tree(t.Context(), venue.Scope{"docs/**"})
	require.NoError(t, err)
	assert.Equal(t, []string{http.MethodPost, http.MethodGet}, methods)
}

// With no scope there is nothing to carry, and the fetch stays a plain GET.
func TestTreeWithoutAScopeIsAGet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Empty(t, r.URL.RawQuery)
		_, _ = w.Write([]byte(`{"root_hash":"r","items":[]}`))
	}))
	defer srv.Close()

	_, err := NewWorkspaceClient(srv.URL, "ws", "p1", "tok").Tree(t.Context(), nil)
	require.NoError(t, err)
}

// A preview asks for the overlay reading, in the POST, its query fallback and
// the plain GET alike, so an overlay no preview has created yet reads as main.
func TestOverlayTreeAsksForTheOverlayReading(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.Method+" "+r.URL.Query().Get("overlay")+" "+strings.Join(r.URL.Query()["scope"], ","))
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_, _ = w.Write([]byte(`{"root_hash":"r","items":[]}`))
	}))
	defer srv.Close()

	c := NewWorkspaceClient(srv.URL, "ws", "p1", "tok")
	_, err := c.OverlayTree(t.Context(), venue.Scope{"docs/**"})
	require.NoError(t, err)
	_, err = c.OverlayTree(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"POST 1 ", "GET 1 docs/**", "GET 1 "}, queries)
}

// A producer that asks about languages gets the gaps and the languages the
// venue takes nothing for. A server that answers no such question names no
// language, and the caller takes it for no answer.
func TestTreeLackingAsksAboutLanguages(t *testing.T) {
	for name, answer := range map[string]string{
		"a venue that answers": `{"root_hash":"r","items":[{"path":"a.json","keys":["x","y"],"content":["1","2"],"lacks":{"nb":[1,1]}}],"languages":["nb","fr"],"refused_languages":["fr"]}`,
		"an older one":         `{"root_hash":"r","items":[{"path":"a.json","keys":["x","y"],"content":["1","2"]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				var body map[string][]string
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				assert.Equal(t, map[string][]string{"scope": {}, "languages": {"nb", "fr"}}, body)
				_, _ = w.Write([]byte(answer))
			}))
			defer srv.Close()
			got, err := NewWorkspaceClient(srv.URL, "ws", "p1", "tok").TreeLacking(t.Context(), nil, []string{"nb", "fr"})
			require.NoError(t, err)
			if name == "an older one" {
				assert.Empty(t, got.Languages)
				return
			}
			assert.Equal(t, []string{"nb", "fr"}, got.Languages)
			assert.Equal(t, []string{"fr"}, got.RefusedLanguages)
			lacking := got.Tree().Lacking()
			assert.False(t, lacking("a.json", "x", "nb"))
			assert.True(t, lacking("a.json", "y", "nb"))
		})
	}
}

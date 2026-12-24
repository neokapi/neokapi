package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// A workspace named like the first part of one of our own addresses could not
// be reached: the page or the endpoint of that name would answer. So no new
// workspace takes such a word. The server's routes and the web app's route table
// are the authority, and a route added to either has to be reserved.
func TestNoWorkspaceTakesAnAddressOfOurs(t *testing.T) {
	srv, _ := newTestServer(t)
	words := map[string]string{}
	add := func(address, from string) {
		word, _, _ := strings.Cut(strings.TrimPrefix(address, "/"), "/")
		if platauth.ValidateSlug(word) == nil {
			words[word] = from
		}
	}
	for _, r := range srv.GetEcho().Router().Routes() {
		add(r.Path, "the server's "+r.Path)
		if rest, ok := strings.CutPrefix(r.Path, "/api/v1/"); ok {
			add(rest, "the server's "+r.Path)
		}
	}

	table := filepath.Join("..", "packages", "app", "src", "routes", "index.tsx")
	src, err := os.ReadFile(table)
	require.NoError(t, err, "the web app's route table moved; point this test at it")
	pages := regexp.MustCompile(`getParentRoute: \(\) => (?:rootRoute|authLayout),\s+path: "([^"]+)"`).FindAllStringSubmatch(string(src), -1)
	require.Greater(t, len(pages), 5, "the web app's route table reads differently; adapt the pattern")
	for _, page := range pages {
		add(page[1], "the web app's /"+page[1])
	}

	require.Contains(t, words, "account")
	require.Contains(t, words, "settings")
	for word, from := range words {
		assert.True(t, platauth.IsReservedWorkspaceSlug(word), "%s begins with %q, which a workspace can take", from, word)
	}
}

func TestCreateWorkspaceRefusesAReservedSlug(t *testing.T) {
	srv, token := newTestServer(t)
	code, body := postJSON(t, srv.GetEcho(), token, "/api/v1/workspaces", `{"name":"Settings","slug":"settings"}`)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body["error"], "reserved")

	code, _ = postJSON(t, srv.GetEcho(), token, "/api/v1/workspaces", `{"name":"Harbour","slug":"harbour"}`)
	assert.Equal(t, http.StatusCreated, code)
	code, body = postJSON(t, srv.GetEcho(), token, "/api/v1/workspaces", `{"name":"Harbour","slug":"harbour"}`)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body["error"], "not available")
}

// A workspace that has a word the web app reserves keeps its API. The word of an
// endpoint is answered as before.
func TestAWorkspaceKeepsTheSlugItHas(t *testing.T) {
	srv, token := newTestServer(t)
	claims, err := platauth.ValidateToken(token, srv.Config.JWTSecret)
	require.NoError(t, err)
	ctx := t.Context()
	w := &platauth.Workspace{Name: "Welcome", Slug: "welcome"}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, w))
	require.NoError(t, srv.AuthStore.AddMember(ctx, w.ID, claims.Subject, platauth.RoleOwner))

	for path, want := range map[string]int{
		"/api/v1/welcome/projects": http.StatusOK,
		"/api/v1/formats/projects": http.StatusNotFound,
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		assert.Equal(t, want, rec.Code, path)
	}
}

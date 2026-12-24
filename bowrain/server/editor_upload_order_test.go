package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// servedBlockNames is the name of each block the blocks route serves for an
// item, in the order it serves them.
func servedBlockNames(t *testing.T, srv *Server, token, pid, name string) []string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/test/"+pid+"/blocks/main?item="+name, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.GetEcho().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var blocks []BlockInfoResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &blocks))
	names := make([]string, 0, len(blocks))
	for _, b := range blocks {
		names = append(names, b.Name)
	}
	return names
}

// An uploaded file's blocks are served in the order the file reads, as a
// pushed file's are, and an upload of the file in another order moves them.
func TestEditorUpload_ServesBlocksInTheFilesOrder(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	const name = "strings.json"
	upload := func(data string) {
		_, _, err := editorAddFiles(t.Context(), srv.ContentStore, srv.FormatRegistry, pid, "main", map[string][]byte{name: []byte(data)})
		require.NoError(t, err)
	}

	upload(`{"welcome": "Welcome back", "credits": "Your credits reset", "save": "Save changes", "discard": "Discard the draft"}`)
	assert.Equal(t, []string{"welcome", "credits", "save", "discard"}, servedBlockNames(t, srv, token, pid, name))

	upload(`{"discard": "Discard the draft", "save": "Save changes", "welcome": "Welcome back", "credits": "Your credits reset"}`)
	assert.Equal(t, []string{"discard", "save", "welcome", "credits"}, servedBlockNames(t, srv, token, pid, name))
}

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// postCheckFile posts the item check the editor sends, as a caller in the
// project's workspace, and returns the response after the error handler.
func postCheckFile(t *testing.T, srv *Server, pid, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/acme/"+pid+"/actions/main/qa-check", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	c := originCtx(echo.New(), r, rec, pid, [2]string{"ref", "main"})
	c.Set("workspace_id", "ws-1")
	if err := srv.HandleCheckFile(c); err != nil {
		srv.httpErrorHandler(c, err)
	}
	return rec
}

// An item the stream does not hold answers 404 with one JSON error object;
// an item it holds is checked.
func TestHandleCheckFile_AnUnknownItemIsNotFound(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText("Hello")
	b.SetTargetText("fr", "Bonjour")
	pid, _ := seedReviewProject(t, cs, []*model.Block{b})

	rec := postCheckFile(t, srv, pid, `{"item":"no-such-file.txt","locale":"fr"}`)
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	dec := json.NewDecoder(rec.Body)
	var body map[string]any
	require.NoError(t, dec.Decode(&body))
	assert.Equal(t, "item not found", body["error"])
	assert.False(t, dec.More(), "the body is the refusal alone")

	rec = postCheckFile(t, srv, pid, `{"item":"greetings.txt","locale":"fr"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var results []FileCheckResultResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &results))
	assert.Len(t, results, 1)
}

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

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
)

// A merge body that will not parse must be refused, not read as
// "dry_run: false".
//
// The bind error used to be discarded, which left DryRun at its zero value and
// turned a request for a preview into a real merge. The caller got 200 and a
// result that looked like the preview they asked for, and the stream had
// already been merged.
//
// Echo binds an empty body without error, so a caller who sends no body at all
// still gets today's behaviour — a real merge, explicitly requested by
// omission. Only a body that was sent and could not be understood is refused.
func TestMergeStreamRefusesAnUnparseableBody(t *testing.T) {
	srv, token := newTestServer(t)
	e := srv.GetEcho()

	projectID := createTestProject(t, e, token, "Merge Guard")

	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{
			name: "trailing comma",
			body: `{"dry_run": true,}`,
			want: http.StatusBadRequest,
		},
		{
			name: "dry_run is not a bool",
			body: `{"dry_run": "yes"}`,
			want: http.StatusBadRequest,
		},
		{
			name: "well formed preview request",
			body: `{"dry_run": true}`,
			want: http.StatusOK,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost,
				"/api/v1/test/"+projectID+"/streams/main/merge", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			if tc.want == http.StatusBadRequest {
				assert.Equal(t, http.StatusBadRequest, rec.Code,
					"a body that cannot be parsed must not be read as a real merge")
				return
			}
			// The merge itself may legitimately refuse main-into-parent; what
			// matters is that a parseable body is not rejected as malformed.
			assert.NotEqual(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		})
	}
}

// A merge the stream cannot take is refused with its reason, not answered as a
// failure of the server.
func TestMergeStream_SaysWhyItCannotMerge(t *testing.T) {
	srv, token := newTestServer(t)
	e := srv.GetEcho()
	projectID := createTestProject(t, e, token, "Merge Reason")

	req := httptest.NewRequest(http.MethodPost, "/api/v1/test/"+projectID+"/streams/main/merge", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "has no parent to merge into")
}

// A preview holds only the files its change alters, so as the content of main it
// would delete every other one. The route and the tool say so.
func TestMergeStream_RefusesAPreview(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	ctx := t.Context()
	require.NoError(t, w.srv.ContentStore.(platstore.StreamBranchStore).CreateStream(ctx,
		&platstore.Stream{ProjectID: w.alpha, Name: "preview", Parent: "main", Kind: platstore.StreamKindOverlay}))
	texts := func() int {
		blocks, err := w.srv.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: w.alpha, Stream: "main"})
		require.NoError(t, err)
		return len(blocks)
	}
	before := texts()
	require.NotZero(t, before)
	const why = `"preview" is a preview and cannot be merged: push the change itself to "main"`

	rec := w.do(t, http.MethodPost, "/api/v1/policy/"+w.alpha+"/streams/preview/merge", w.owner(), `{}`)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	var said ErrorResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &said))
	assert.Equal(t, why, said.Error)

	ms, err := w.srv.newMCPServer()
	require.NoError(t, err)
	e := echo.New()
	e.Use(observe.RequestIDMiddleware())
	ms.RegisterRoutes(e)
	none := &storeFault{}
	opened, _ := mcpAsk(ctx, t, e, none, w.owner(), "", "initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "merge", "version": "1"},
	}, 0)
	got, _ := mcpAsk(ctx, t, e, none, w.owner(), opened.session, "tools/call",
		map[string]any{"name": "merge_stream", "arguments": map[string]any{"project_id": w.alpha, "stream_name": "preview"}}, 0)
	assert.True(t, got.failed, got.body)
	assert.Contains(t, got.text, why)
	assert.Equal(t, before, texts())
}

// createTestProject creates a project through the real router and returns its
// id, so a test exercising another endpoint has something to address.
func createTestProject(t *testing.T, e http.Handler, token, name string) string {
	t.Helper()
	body := `{"name":"` + name + `","default_source_language":"en"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/test/projects", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var created struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	require.NotEmpty(t, created.ID)
	return created.ID
}

// A text of main that gets another access after the stream was created refuses
// the merge. What the stream copied is the server's own: no answer shows it, and
// no request sets it.
func TestMergeStream_RefusesOverAChangedAccess(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	streams := "/api/v1/policy/" + w.alpha + "/streams"
	rec := w.do(t, http.MethodPost, streams, w.owner(), `{"name":"draft","properties":{"branched_at":"{}"}}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	rec = w.do(t, http.MethodPost, streams, w.owner(), `{"name":"draft"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "snapshot")
	rec = w.do(t, http.MethodPatch, streams+"/draft", w.owner(), `{"properties":{"branched_at":"{}"}}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	rec = w.do(t, http.MethodGet, streams+"/draft", w.owner(), "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "snapshot")

	rec = w.do(t, http.MethodPost, streams+"/draft/merge", w.owner(), `{"dry_run":true}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	blocks, err := w.srv.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: w.alpha, Stream: "main"})
	require.NoError(t, err)
	rec = w.do(t, http.MethodPut, "/api/v1/policy/"+w.alpha+"/blocks/main/"+blocks[0].ID+"/access", w.owner(), `{"access":"restricted"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = w.do(t, http.MethodPost, streams+"/draft/merge", w.owner(), `{}`)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "has moved since")
}

// A stream has no visibility of its own: whoever can open the project sees each
// of its streams. A request that sends the field is answered as for any field
// the server does not know, and no answer names it.
func TestStreams_HaveNoVisibility(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	streams := "/api/v1/test/" + pid + "/streams"
	for _, field := range []string{"visibility", "no_such_field"} {
		created := serve(t, srv, http.MethodPost, streams, token, map[string]any{"name": field, "parent": "main", field: "private"})
		require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
		changed := serve(t, srv, http.MethodPatch, streams+"/"+field, token, map[string]any{"description": "work", field: "shared"})
		require.Equal(t, http.StatusOK, changed.Code, changed.Body.String())
		for _, answer := range []string{created.Body.String(), changed.Body.String()} {
			assert.NotContains(t, answer, "private")
			assert.NotContains(t, answer, "shared")
		}
	}
	listed := serve(t, srv, http.MethodGet, streams, token, nil)
	require.Equal(t, http.StatusOK, listed.Code)
	assert.NotContains(t, listed.Body.String(), `"visibility":`)
	assert.NotContains(t, listed.Body.String(), "shared_with")
}

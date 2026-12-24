package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// commitOnStream posts a push commit to the handler on a stream, with the path
// and caller set as the router sets them.
func commitOnStream(t *testing.T, s *Server, projectID, stream string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	_, rec, err := handleCommit(t, s, projectID, stream, body)
	if err != nil {
		require.ErrorIs(t, err, errAccessDenied)
	}
	return rec
}

// handleCommit is commitOnStream with the error the handler left to the server's
// error handler, and the context to render it in.
func handleCommit(t *testing.T, s *Server, projectID, stream string, body map[string]any) (*echo.Context, *httptest.ResponseRecorder, error) {
	t.Helper()
	payload, err := json.Marshal(body)
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(payload))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := s.GetEcho().NewContext(r, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "test"}, {Name: "id", Value: projectID}, {Name: "ref", Value: stream}})
	c.Set("workspace_id", "test-ws")
	c.Set("user_id", "test-user")
	p, _ := s.resolvePrincipal(t.Context(), principal.Request{UserID: "test-user", ProjectID: projectID, WorkspaceID: "test-ws"})
	perms := platauth.PermManageFiles | platauth.PermViewContent
	p.Project, p.Workspace = perms, p.Workspace&perms
	setPrincipal(c, p)
	return c, rec, s.HandleSyncPushCommit(c)
}

// gh is a GitHub pull request's origin, as a commit body carries it.
func gh(n string) map[string]any {
	return map[string]any{"kind": venue.OriginGitHubPullRequest, "ref": "neokapi/demo#" + n}
}

// A preview push (#4487) carries content only, into an overlay stream it
// names, with the overlay's origin: the commit refuses one with no origin, an
// origin its kind does not take, main, or anything that writes the project.
// A stream keeps its kind and its origin, so a preview never lands in a
// branch stream or in another origin's overlay, and a push that is no preview
// never lands in an overlay. What it accepts reaches the worker marked as a
// preview, with its origin. An overlay's name implies no forge: a stream
// named "pr/<n>" that is not an overlay takes an ordinary push.
func TestSyncPushCommit_PreviewLandsOnlyInAnOverlay(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	branches, ok := srv.ContentStore.(platstore.StreamBranchStore)
	require.True(t, ok, "the test server's store makes streams")
	require.NoError(t, branches.CreateStream(t.Context(), &platstore.Stream{ProjectID: pid, Name: "pr/6", Parent: "main"}))
	overlay7 := &platstore.Stream{ProjectID: pid, Name: "pr/7", Parent: "main", Kind: platstore.StreamKindOverlay}
	overlay7.SetOrigin(venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "neokapi/demo#7"})
	require.NoError(t, branches.CreateStream(t.Context(), overlay7))
	named := &platstore.Stream{ProjectID: pid, Name: "try-terms", Parent: "main", Kind: platstore.StreamKindOverlay}
	named.SetOrigin(venue.OverlayOrigin{Kind: venue.OriginPreview})
	require.NoError(t, branches.CreateStream(t.Context(), named))

	for _, tc := range []struct {
		name   string
		stream string
		body   map[string]any
		code   int
		says   string
		// refusal is the stable code the body carries in "code".
		refusal string
	}{
		{
			// What a kapi-bowrain from before origins sends: the number alone.
			name: "a preview naming no origin", stream: "pr/8",
			body: map[string]any{"preview": true, "pull_request": 8}, code: http.StatusBadRequest, says: "predates overlay origins", refusal: apiclient.PushPreviewTargetCode,
		},
		{
			name: "a preview whose reference lacks its repository", stream: "pr/8",
			body: map[string]any{"preview": true, "origin": map[string]any{"kind": venue.OriginGitHubPullRequest, "ref": "#8"}},
			code: http.StatusBadRequest, says: "owner/repo#", refusal: apiclient.PushPreviewTargetCode,
		},
		{
			name: "a preview of an unknown origin", stream: "pr/8",
			body: map[string]any{"preview": true, "origin": map[string]any{"kind": "bitbucket", "ref": "a/b#8"}},
			code: http.StatusBadRequest, says: "bitbucket", refusal: apiclient.PushPreviewTargetCode,
		},
		{
			name: "a preview to main", stream: "main",
			body: map[string]any{"preview": true, "origin": gh("8")}, code: http.StatusBadRequest, says: "never in main", refusal: apiclient.PushPreviewTargetCode,
		},
		{
			name: "a preview to another origin's overlay", stream: "pr/7",
			body: map[string]any{"preview": true, "origin": gh("8")}, code: http.StatusConflict, says: "neokapi/demo#7", refusal: apiclient.PushPreviewTargetCode,
		},
		{
			name: "a pull request's preview to a named overlay", stream: "try-terms",
			body: map[string]any{"preview": true, "origin": gh("8")}, code: http.StatusConflict, says: "overlay of preview", refusal: apiclient.PushPreviewTargetCode,
		},
		{
			name: "a preview carrying decisions", stream: "pr/8",
			body: map[string]any{"preview": true, "origin": gh("8"), "decisions": []venue.UnitDecision{{ItemName: "a.json", Unit: "k"}}},
			code: http.StatusBadRequest, says: "content only", refusal: apiclient.PushPreviewContentOnlyCode,
		},
		{
			name: "a preview carrying terminology edits", stream: "pr/8",
			body: map[string]any{"preview": true, "origin": gh("8"), "terms": map[string]any{"creates": []any{map[string]any{"domain": "ui"}}}},
			code: http.StatusBadRequest, says: "terminology", refusal: apiclient.PushPreviewContentOnlyCode,
		},
		{
			name: "a preview to a branch stream", stream: "pr/6",
			body: map[string]any{"preview": true, "origin": gh("6")}, code: http.StatusConflict, says: "branch stream", refusal: apiclient.PushPreviewTargetCode,
		},
		{
			name: "a push that is no preview to a pull request's overlay", stream: "pr/7",
			body: map[string]any{"connector_id": "kapi"}, code: http.StatusConflict, says: "--preview", refusal: apiclient.PushOverlayNeedsPreviewCode,
		},
		{
			name: "a push that is no preview to a named overlay", stream: "try-terms",
			body: map[string]any{"connector_id": "kapi"}, code: http.StatusConflict, says: "--preview", refusal: apiclient.PushOverlayNeedsPreviewCode,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := commitOnStream(t, srv, pid, tc.stream, tc.body)
			assert.Equal(t, tc.code, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), tc.says)
			assert.Equal(t, tc.refusal, pushRefusalCode(t, rec.Body.Bytes()))
			assert.NotContains(t, rec.Body.String(), "push_id", "a refused push queues nothing")
		})
	}

	t.Run("a preview to a new overlay reaches the worker as one", func(t *testing.T) {
		rec := commitOnStream(t, srv, pid, "pr/9", map[string]any{"preview": true, "origin": gh("9"), "head": "abc1234"})
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		m := queuedManifest(t, srv, rec)
		assert.True(t, m.Preview)
		assert.Equal(t, "abc1234", m.Head, "the head the content was built from reaches the worker")
		require.NotNil(t, m.Origin)
		assert.Equal(t, venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "neokapi/demo#9"}, *m.Origin)
		assert.Equal(t, "pr/9", m.Stream)
	})

	t.Run("a named preview to a new overlay is accepted", func(t *testing.T) {
		rec := commitOnStream(t, srv, pid, "try-voice", map[string]any{"preview": true, "origin": map[string]any{"kind": venue.OriginPreview}})
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	})

	t.Run("a preview to its own overlay is accepted", func(t *testing.T) {
		rec := commitOnStream(t, srv, pid, "pr/7", map[string]any{"preview": true, "origin": gh("7")})
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	})

	t.Run("an ordinary push to a new stream named pr/<n> is accepted", func(t *testing.T) {
		rec := commitOnStream(t, srv, pid, "pr/10", map[string]any{"connector_id": "kapi"})
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	})
}

// An overlay's origin is the server's to set: the stream API refuses an
// overlay_ property on a create or an update, so no edit can make a forge's
// lookup miss its overlay or find another.
func TestStreamAPI_RefusesOverlayProperties(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	branches, ok := srv.ContentStore.(platstore.StreamBranchStore)
	require.True(t, ok)
	overlay := &platstore.Stream{ProjectID: pid, Name: "try-terms", Parent: "main", Kind: platstore.StreamKindOverlay}
	overlay.SetOrigin(venue.OverlayOrigin{Kind: venue.OriginPreview})
	require.NoError(t, branches.CreateStream(t.Context(), overlay))

	send := func(method, path string, body map[string]any) *httptest.ResponseRecorder {
		payload, err := json.Marshal(body)
		require.NoError(t, err)
		r := httptest.NewRequest(method, "/api/v1/test/"+pid+path, bytes.NewReader(payload))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, r)
		return rec
	}

	rec := send(http.MethodPatch, "/streams/try-terms", map[string]any{"properties": map[string]string{platstore.StreamPropertyOriginKind: venue.OriginGitHubPullRequest, platstore.StreamPropertyOriginRef: "neokapi/demo#8"}})
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	rec = send(http.MethodPost, "/streams", map[string]any{"name": "x", "properties": map[string]string{platstore.StreamPropertyOriginKind: venue.OriginPreview}})
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	got, err := srv.ContentStore.GetStream(t.Context(), pid, "try-terms")
	require.NoError(t, err)
	assert.Equal(t, venue.OverlayOrigin{Kind: venue.OriginPreview}, got.Origin())

	// Other properties still update.
	rec = send(http.MethodPatch, "/streams/try-terms", map[string]any{"properties": map[string]string{"note": "kept"}})
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// The push's init refuses what its commit would, before anything is uploaded:
// an ordinary push to an overlay, and a preview into another origin's overlay.
func TestSyncPushInit_RefusesByKindAndOrigin(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	branches, ok := srv.ContentStore.(platstore.StreamBranchStore)
	require.True(t, ok)
	overlay := &platstore.Stream{ProjectID: pid, Name: "pr/7", Parent: "main", Kind: platstore.StreamKindOverlay}
	overlay.SetOrigin(venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "neokapi/demo#7"})
	require.NoError(t, branches.CreateStream(t.Context(), overlay))

	initOn := func(body map[string]any) *httptest.ResponseRecorder {
		payload, err := json.Marshal(body)
		require.NoError(t, err)
		r := httptest.NewRequest(http.MethodPost, "/api/v1/test/"+pid+"/sync/pr%2F7/push/init", bytes.NewReader(payload))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, r)
		return rec
	}

	rec := initOn(map[string]any{"item_hashes": map[string]string{}})
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "--preview")
	assert.Equal(t, apiclient.PushOverlayNeedsPreviewCode, pushRefusalCode(t, rec.Body.Bytes()))

	rec = initOn(map[string]any{"preview": true, "origin": gh("8")})
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "neokapi/demo#7")
	assert.Equal(t, apiclient.PushPreviewTargetCode, pushRefusalCode(t, rec.Body.Bytes()))

	rec = initOn(map[string]any{"preview": true, "origin": gh("7")})
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// pushRefusalCode reads the stable code a refused push carries in "code".
func pushRefusalCode(t *testing.T, body []byte) string {
	t.Helper()
	var refused struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(body, &refused), string(body))
	return refused.Code
}

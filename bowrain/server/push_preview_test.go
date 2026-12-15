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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// commitOnStream posts a push commit to the handler on a stream, with the path
// and caller set as the router sets them.
func commitOnStream(t *testing.T, s *Server, projectID, stream string, body map[string]any) *httptest.ResponseRecorder {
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
	if err := s.HandleSyncPushCommit(c); err != nil {
		require.ErrorIs(t, err, errAccessDenied)
	}
	return rec
}

// A preview push (#4487) carries content only, into its pull request's
// overlay, "pr/<n>": the commit refuses one that names no pull request or
// another stream, or that carries anything that writes the project. A stream
// keeps its kind, so a preview never lands in a branch stream, and a push that
// is no preview never lands in an overlay or in a stream named like one. What
// it accepts reaches the worker marked as a preview, with its pull request.
func TestSyncPushCommit_PreviewLandsOnlyInAnOverlay(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	branches, ok := srv.ContentStore.(platstore.StreamBranchStore)
	require.True(t, ok, "the test server's store makes streams")
	// A branch stream with an overlay's name, made before such names were
	// kept for overlays.
	require.NoError(t, branches.CreateStream(t.Context(), &platstore.Stream{ProjectID: pid, Name: "pr/6", Parent: "main"}))
	require.NoError(t, branches.CreateStream(t.Context(), &platstore.Stream{
		ProjectID: pid, Name: "pr/7", Parent: "main", Kind: platstore.StreamKindOverlay,
	}))

	for _, tc := range []struct {
		name   string
		stream string
		body   map[string]any
		code   int
		says   string
	}{
		{
			name: "a preview naming no pull request", stream: "pr/8",
			body: map[string]any{"preview": true}, code: http.StatusBadRequest, says: "names none",
		},
		{
			name: "a preview to main", stream: "main",
			body: map[string]any{"preview": true, "pull_request": 8}, code: http.StatusBadRequest, says: `pr/8\"`,
		},
		{
			name: "a preview to another pull request's overlay", stream: "pr/7",
			body: map[string]any{"preview": true, "pull_request": 8}, code: http.StatusBadRequest, says: `pr/8\"`,
		},
		{
			name: "a preview carrying decisions", stream: "pr/8",
			body: map[string]any{"preview": true, "pull_request": 8, "decisions": []venue.UnitDecision{{ItemName: "a.json", Unit: "k"}}},
			code: http.StatusBadRequest, says: "content only",
		},
		{
			name: "a preview carrying terminology edits", stream: "pr/8",
			body: map[string]any{"preview": true, "pull_request": 8, "terms": map[string]any{"creates": []any{map[string]any{"domain": "ui"}}}},
			code: http.StatusBadRequest, says: "terminology",
		},
		{
			name: "a preview to a branch stream", stream: "pr/6",
			body: map[string]any{"preview": true, "pull_request": 6}, code: http.StatusConflict, says: "branch stream",
		},
		{
			name: "a push that is no preview to an overlay", stream: "pr/7",
			body: map[string]any{"connector_id": "kapi"}, code: http.StatusConflict, says: "--preview",
		},
		{
			name: "a push that is no preview to a new stream named like an overlay", stream: "pr/10",
			body: map[string]any{"connector_id": "kapi"}, code: http.StatusConflict, says: "--preview",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := commitOnStream(t, srv, pid, tc.stream, tc.body)
			assert.Equal(t, tc.code, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), tc.says)
			assert.NotContains(t, rec.Body.String(), "push_id", "a refused push queues nothing")
		})
	}

	t.Run("a preview to a new overlay reaches the worker as one", func(t *testing.T) {
		rec := commitOnStream(t, srv, pid, "pr/9", map[string]any{"preview": true, "pull_request": 9})
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		m := queuedManifest(t, srv, rec)
		assert.True(t, m.Preview)
		assert.Equal(t, 9, m.PullRequest)
		assert.Equal(t, "pr/9", m.Stream)
	})

	t.Run("a preview to its overlay is accepted", func(t *testing.T) {
		rec := commitOnStream(t, srv, pid, "pr/7", map[string]any{"preview": true, "pull_request": 7})
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	})
}

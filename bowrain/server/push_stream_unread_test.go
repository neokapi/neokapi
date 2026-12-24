package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// streamUnread is a content store whose streams cannot be read while unread is
// set.
type streamUnread struct {
	*bstore.PostgresStore
	unread bool
}

func (s *streamUnread) GetStream(ctx context.Context, projectID, name string) (*platstore.Stream, error) {
	if s.unread {
		return nil, errors.New("database: connection refused")
	}
	return s.PostgresStore.GetStream(ctx, projectID, name)
}

// A push is judged by what its stream holds: the content model of the kapi that
// wrote it, and the kind of the stream. While the stream cannot be read the
// push gets a 503 and nothing is queued. The next try gets the answer the push
// would have had.
func TestSyncPush_WaitsForTheStreamToBeRead(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	cs := &streamUnread{PostgresStore: srv.ContentStore.(*bstore.PostgresStore)}
	srv.ContentStore = cs
	// main holds content of this content model.
	pushBlocks(t, srv, srv.GetEcho(), "Bearer "+token, pid, []pushBlockItem{{ID: "b1", Text: "Hello", ItemName: "en.json"}})
	require.NoError(t, cs.CreateStream(t.Context(), &platstore.Stream{ProjectID: pid, Name: "feature", Parent: "main"}))
	overlay := &platstore.Stream{ProjectID: pid, Name: "pr/7", Parent: "main", Kind: platstore.StreamKindOverlay}
	overlay.SetOrigin(venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "neokapi/demo#7"})
	require.NoError(t, cs.CreateStream(t.Context(), overlay))

	send := func(stream, step string, body map[string]any) *httptest.ResponseRecorder {
		if step == "commit" { // the route takes a few pushes a minute
			c, rec, err := handleCommit(t, srv, pid, stream, body)
			if err != nil {
				srv.httpErrorHandler(c, err)
			}
			return rec
		}
		payload, err := json.Marshal(body)
		require.NoError(t, err)
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
			"/api/v1/test/"+pid+"/sync/"+url.PathEscape(stream)+"/push/init", bytes.NewReader(payload))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, r)
		return rec
	}
	model := func(epoch int) map[string]any {
		return map[string]any{"item_hashes": map[string]string{}, "content_model_epoch": epoch}
	}

	for _, tc := range []struct {
		name, stream, step string
		body               map[string]any
		// then is the answer once the stream can be read.
		then    int
		refusal string
	}{
		{"an older content model", "main", "init", model(venue.ContentModelEpoch - 1), http.StatusConflict, apiclient.PushContentModelNewerCode},
		{"the same content model", "main", "init", model(venue.ContentModelEpoch), http.StatusOK, ""},
		{"an ordinary push to an overlay", "pr/7", "init", model(venue.ContentModelEpoch), http.StatusConflict, apiclient.PushOverlayNeedsPreviewCode},
		{"its commit", "pr/7", "commit", map[string]any{"connector_id": "kapi"}, http.StatusConflict, apiclient.PushOverlayNeedsPreviewCode},
		{"a preview to a branch", "feature", "init", map[string]any{"preview": true, "origin": gh("8")}, http.StatusConflict, apiclient.PushPreviewTargetCode},
		{"its commit", "feature", "commit", map[string]any{"preview": true, "origin": gh("8")}, http.StatusConflict, apiclient.PushPreviewTargetCode},
		{"a preview to its overlay", "pr/7", "commit", map[string]any{"preview": true, "origin": gh("7")}, http.StatusAccepted, ""},
		{"an ordinary push to a new stream", "later", "commit", map[string]any{"connector_id": "kapi"}, http.StatusAccepted, ""},
	} {
		t.Run(tc.name+", "+tc.step, func(t *testing.T) {
			cs.unread = true
			rec := send(tc.stream, tc.step, tc.body)
			assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), "The stream could not be read just now. This is temporary, so try again.")
			assert.NotContains(t, rec.Body.String(), "push_id", "nothing is queued")

			cs.unread = false
			rec = send(tc.stream, tc.step, tc.body)
			assert.Equal(t, tc.then, rec.Code, rec.Body.String())
			if tc.refusal != "" {
				assert.Equal(t, tc.refusal, pushRefusalCode(t, rec.Body.Bytes()))
			}
		})
	}
}

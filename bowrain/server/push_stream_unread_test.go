package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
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

// ReadStreamTree reads the stream of a tree as GetStream does.
func (s *streamUnread) ReadStreamTree(ctx context.Context, read func(platstore.StreamTreeReads) error) error {
	return s.PostgresStore.ReadStreamTree(ctx, func(at platstore.StreamTreeReads) error { return read(treeOfUnread{at, s}) })
}

type treeOfUnread struct {
	platstore.StreamTreeReads
	store *streamUnread
}

func (r treeOfUnread) GetStream(ctx context.Context, projectID, name string) (*platstore.Stream, error) {
	return r.store.GetStream(ctx, projectID, name)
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

// The requests below answer from the streams beneath the one they name, or for
// an overlay only. While the stream cannot be read each asks for another try.
func TestAReadWaitsForTheStreamToBeRead(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	cs := &streamUnread{PostgresStore: srv.ContentStore.(*bstore.PostgresStore)}
	srv.ContentStore = cs
	require.NoError(t, cs.StoreBlocksForItem(t.Context(), pid, "main", "en.json", []*model.Block{model.NewBlock("b1", "Hello")}))
	require.NoError(t, cs.CreateStream(t.Context(), &platstore.Stream{ProjectID: pid, Name: "feature", Parent: "main"}))
	overlay := &platstore.Stream{ProjectID: pid, Name: "try-x", Parent: "main", Kind: platstore.StreamKindOverlay}
	overlay.SetOrigin(venue.OverlayOrigin{Kind: venue.OriginPreview})
	require.NoError(t, cs.CreateStream(t.Context(), overlay))

	send := func(method, target, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), method, "/api/v1/test"+target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, r)
		return rec
	}
	for _, tc := range []struct {
		name, method, target, body string
		// holds is part of the answer once the stream can be read.
		holds string
	}{
		{"an overlay's tree", http.MethodGet, "/" + pid + "/sync/try-x/tree", "", "en.json"},
		{"the tree of an overlay to come", http.MethodGet, "/" + pid + "/sync/try-y/tree?overlay=1", "", "en.json"},
		{"the entries a stream sees", http.MethodGet, "/translation-memory?project_id=" + pid + "&stream=feature", "", `"entries"`},
		{"the concepts a stream sees", http.MethodGet, "/concepts?project_id=" + pid + "&stream=feature", "", `"concepts"`},
		{"drafting in an overlay", http.MethodPut, "/" + pid + "/streams/try-x/drafting", `{"on":true}`, `"drafting":true`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cs.unread = true
			rec := send(tc.method, tc.target, tc.body)
			assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), "The stream could not be read just now. This is temporary, so try again.")

			cs.unread = false
			rec = send(tc.method, tc.target, tc.body)
			assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), tc.holds)
		})
	}
	assert.Equal(t, http.StatusNotFound, send(http.MethodPut, "/"+pid+"/streams/no-such/drafting", `{"on":true}`).Code)
}

// The gates of a stream that cannot be read are announced nowhere: whether the
// stream is an overlay decides where they go. The next derivation announces
// them.
func TestShipGates_WaitForTheStreamToBeRead(t *testing.T) {
	e := newPRImpactEnv(t, "")
	e.greenPR(7, "head7777")
	e.deliver(t, "opened", 7, "head7777", "acme/site")
	e.s.prImpact.wait()
	makeOverlay(t, e, "proj1", "pr/7", venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/site#7"})
	proj, err := e.cs.GetProject(t.Context(), "proj1")
	require.NoError(t, err)
	stats := &platstore.TranslationDashboardStats{LocaleStats: []platstore.LocaleTranslationStats{{
		Locale: "fr", TotalBlocks: 1, ShipGates: []platstore.ShipGateResult{{Gate: "translated", Required: 100}},
	}}}

	cs := &streamUnread{PostgresStore: e.cs, unread: true}
	e.s.ContentStore = cs
	e.s.announceShipGates(t.Context(), proj, "pr/7", stats)
	e.s.announceShipGatesForProject(t.Context(), "proj1", "pr/7")
	assert.Empty(t, overlayChecks(e))
	e.s.ContentStore = e.cs
	assert.Zero(t, shipGateFailureRows(t, e.s, "proj1"), "an overlay's gate is not recorded as a branch's")

	e.s.announceShipGates(t.Context(), proj, "pr/7", stats)
	assert.Len(t, overlayChecks(e), 1)
	assert.Zero(t, shipGateFailureRows(t, e.s, "proj1"))
}

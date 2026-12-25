package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// epochInit posts a push-init to one stream stating a content-model
// generation, and returns the raw response so the refusal's status and message
// can be read.
func epochInit(t *testing.T, srv *Server, authHeader, projectID, stream string, epoch int, force bool) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"item_hashes":           map[string]string{},
		"content_model_epoch":   epoch,
		"allow_model_downgrade": force,
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/projects/"+projectID+"/sync/"+stream+"/push/init", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", authHeader)
	rec := httptest.NewRecorder()
	srv.GetEcho().ServeHTTP(rec, req)
	return rec
}

// The content-model epoch, from the client's side of the wire.
//
// One server and one project across the cases: standing a server up runs the
// whole migration set into a fresh schema, and this package pays that for every
// test function.
func TestSyncPushInit_ContentModelEpoch(t *testing.T) {
	srv, token := newTestServer(t)
	authHeader := "Bearer " + token
	pid := createProject(t, srv, token)

	// Nobody has pushed to the project, so there is nothing to downgrade, and a
	// push that negotiated and stopped there changes nothing about that: closing a
	// stream on the strength of content that never arrived would lock out
	// producers who could still write it correctly.
	t.Run("an empty project refuses nobody", func(t *testing.T) {
		require.Equal(t, http.StatusOK,
			epochInit(t, srv, authHeader, pid, "main", venue.ContentModelEpoch, false).Code)
		for _, stream := range []string{"main", "fresh"} {
			assert.Equal(t, http.StatusOK,
				epochInit(t, srv, authHeader, pid, stream, venue.ContentModelEpoch-1, false).Code, stream)
		}
	})

	// An applied push marks `main`, and from here it is the stream that holds
	// content from this generation.
	pushBlocks(t, srv, srv.GetEcho(), authHeader, pid, []pushBlockItem{
		{ID: "b1", Text: "Hello", ItemName: "en.json"},
	})

	// A push from a kapi whose content model is older than the stream's is
	// refused before it uploads anything: applying it would flatten structure a
	// richer kapi wrote, and nothing on the server can recover that.
	t.Run("an older content model is refused", func(t *testing.T) {
		require.Equal(t, http.StatusOK,
			epochInit(t, srv, authHeader, pid, "main", venue.ContentModelEpoch, false).Code,
			"the generation the stream holds is not a downgrade")

		rec := epochInit(t, srv, authHeader, pid, "main", venue.ContentModelEpoch-1, false)
		assert.Equal(t, http.StatusConflict, rec.Code)
		assert.Contains(t, rec.Body.String(), "newer kapi")
		assert.Equal(t, apiclient.PushContentModelNewerCode, pushRefusalCode(t, rec.Body.Bytes()))
		assert.Contains(t, rec.Body.String(), "push --force",
			"a refusal has to say how to proceed deliberately")
	})

	// `kapi push --force` is the deliberate downgrade: it says the flattening
	// is what you meant.
	t.Run("force carries past the refusal", func(t *testing.T) {
		assert.Equal(t, http.StatusOK,
			epochInit(t, srv, authHeader, pid, "main", venue.ContentModelEpoch-1, true).Code)
	})

	// A new stream starts from main's content, so its first push is judged by
	// what main holds.
	t.Run("a new stream is judged by main", func(t *testing.T) {
		assert.Equal(t, http.StatusOK, epochInit(t, srv, authHeader, pid, "fresh", venue.ContentModelEpoch, false).Code)
		rec := epochInit(t, srv, authHeader, pid, "fresh", venue.ContentModelEpoch-1, false)
		assert.Equal(t, http.StatusConflict, rec.Code)
		assert.Equal(t, apiclient.PushContentModelNewerCode, pushRefusalCode(t, rec.Body.Bytes()))
	})
}

// A project that `kapi init` made, before anybody signed in, is guarded like one
// made in the app: its first push marks its main stream, and so does the first
// push after an upgrade to a project whose main stream has no row.
func TestSyncPushInit_ContentModelEpochOfAClaimedProject(t *testing.T) {
	srv, token := newTestServer(t)
	authHeader := "Bearer " + token
	pid, claim := anonymousProject(t, srv, "")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/projects/claim", strings.NewReader(`{"claim_token":"`+claim+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", authHeader)
	rec := httptest.NewRecorder()
	srv.GetEcho().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	cs := srv.ContentStore.(*bstore.PostgresStore)
	_, err := cs.GetStream(t.Context(), pid, "main")
	require.NoError(t, err)

	for n, withRow := range []bool{true, false} {
		if !withRow {
			_, err := cs.SQLDB().ExecContext(t.Context(), `DELETE FROM streams WHERE project_id = $1`, pid)
			require.NoError(t, err)
		}
		pushBlocks(t, srv, srv.GetEcho(), authHeader, pid, []pushBlockItem{{ID: "b1", Text: fmt.Sprint("Hello ", n), ItemName: "en.json"}})
		assert.Equal(t, http.StatusConflict, epochInit(t, srv, authHeader, pid, "main", venue.ContentModelEpoch-1, false).Code, "row: %v", withRow)
		assert.Equal(t, http.StatusOK, epochInit(t, srv, authHeader, pid, "main", venue.ContentModelEpoch, false).Code, "row: %v", withRow)
	}
}

// A file the server reads itself holds what the server's own content model
// reads, so a push from an older kapi is refused after an upload too.
func TestSyncPushInit_ContentModelEpochOfAnUpload(t *testing.T) {
	srv, token := newTestServer(t)
	authHeader := "Bearer " + token
	pid := createProject(t, srv, token)

	uploadOnce(t, srv, pid, "en.json", []byte(`{"greeting":"Hello"}`))

	rec := epochInit(t, srv, authHeader, pid, "main", venue.ContentModelEpoch-1, false)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, apiclient.PushContentModelNewerCode, pushRefusalCode(t, rec.Body.Bytes()))
	assert.Equal(t, http.StatusOK, epochInit(t, srv, authHeader, pid, "main", venue.ContentModelEpoch, false).Code)
}

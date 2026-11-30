package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// committedManifest commits a push whose body is payload, as a caller with the
// resolved permissions and languages given, and returns the manifest the
// worker will read for it.
func committedManifest(t *testing.T, s *Server, projectID string, perms platauth.Permission, languages []string, payload map[string]any) map[string]json.RawMessage {
	t.Helper()
	body, err := json.Marshal(payload)
	require.NoError(t, err)

	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := s.GetEcho().NewContext(r, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "test"}, {Name: "id", Value: projectID}, {Name: "ref", Value: "main"}})
	c.Set("workspace_id", "test-ws")
	c.Set("user_id", "test-user")
	c.Set("project_permissions", perms)
	if len(languages) > 0 {
		c.Set("project_languages", languages)
	}
	require.NoError(t, s.HandleSyncPushCommit(c))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())

	var resp struct {
		PushID string `json:"push_id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	job, err := s.JobStore.GetJob(t.Context(), resp.PushID)
	require.NoError(t, err)
	blob, err := s.BlobStore.Download(t.Context(), job.Model)
	require.NoError(t, err)
	defer blob.Close()
	raw, err := io.ReadAll(blob)
	require.NoError(t, err)
	var manifest map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &manifest))
	return manifest
}

// The manifest the worker reads says what the committing request could review,
// as the request's own access resolution answered it, so a request narrowed by
// an API token's scopes is known to the worker as narrowed. The handler writes
// it and the pusher's id, whatever the client's body says.
func TestSyncPushCommit_RecordsWhatTheRequestCouldReview(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)

	reach := func(t *testing.T, manifest map[string]json.RawMessage) jobs.PushReviewReach {
		t.Helper()
		var r jobs.PushReviewReach
		require.Contains(t, manifest, "actor_review")
		require.NoError(t, json.Unmarshal(manifest["actor_review"], &r))
		return r
	}

	t.Run("a request without review permission", func(t *testing.T) {
		manifest := committedManifest(t, srv, pid,
			platauth.PermManageFiles|platauth.PermTranslate|platauth.PermViewContent, nil,
			map[string]any{
				// What a client may try to say about itself.
				"actor_id":     "somebody-with-review",
				"actor_review": map[string]any{"review": true},
			})
		assert.Equal(t, jobs.PushReviewReach{Review: false}, reach(t, manifest))
		assert.JSONEq(t, `"test-user"`, string(manifest["actor_id"]))
	})

	t.Run("a request that may review one language", func(t *testing.T) {
		manifest := committedManifest(t, srv, pid,
			platauth.PermManageFiles|platauth.PermReview|platauth.PermViewContent, []string{"fr"},
			map[string]any{})
		assert.Equal(t, jobs.PushReviewReach{Review: true, Languages: []string{"fr"}}, reach(t, manifest))
	})

	t.Run("a request that may review every language", func(t *testing.T) {
		manifest := committedManifest(t, srv, pid,
			platauth.PermManageFiles|platauth.PermReview|platauth.PermViewContent, nil,
			map[string]any{})
		assert.Equal(t, jobs.PushReviewReach{Review: true}, reach(t, manifest))
	})
}

// Through the server's own routes and middleware: a push made with an API
// token reaches the worker under the id of the member who issued the token,
// and with what the token's scopes left of the member's review permission. A
// token scoped to contribute pushes for a member who holds review, and the
// manifest says the request could review nothing.
func TestSyncPushCommit_AnAPITokenReachesTheWorkerWithItsScopes(t *testing.T) {
	srv, _ := newTestServer(t)
	ctx := t.Context()
	p := &platstore.Project{
		Name: "scoped", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, srv.ContentStore.CreateProject(ctx, p))

	commit := func(t *testing.T, scope string) (actor string, reach jobs.PushReviewReach) {
		t.Helper()
		raw, err := json.Marshal([]string{scope})
		require.NoError(t, err)
		_, plaintext, err := srv.Services.Auth.CreateAPIToken(ctx, service.APITokenSpec{
			UserID: "test-user", WorkspaceID: "test-ws", Name: scope, ScopesJSON: string(raw),
		})
		require.NoError(t, err)

		rec := serve(t, srv, http.MethodPost, "/api/v1/projects/"+p.ID+"/sync/main/push/commit", plaintext, map[string]any{})
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		var resp struct {
			PushID string `json:"push_id"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		job, err := srv.JobStore.GetJob(ctx, resp.PushID)
		require.NoError(t, err)
		blob, err := srv.BlobStore.Download(ctx, job.Model)
		require.NoError(t, err)
		defer blob.Close()
		var manifest struct {
			ActorID     string                `json:"actor_id"`
			ActorTool   string                `json:"actor_tool"`
			ActorReview *jobs.PushReviewReach `json:"actor_review"`
		}
		require.NoError(t, json.NewDecoder(blob).Decode(&manifest))
		require.NotNil(t, manifest.ActorReview)
		assert.Empty(t, manifest.ActorTool, "a plain token is no tool")
		return manifest.ActorID, *manifest.ActorReview
	}

	actor, reach := commit(t, "*")
	assert.Equal(t, "test-user", actor)
	assert.True(t, reach.Review, "the member holds review, and a full-access token leaves it")

	actor, reach = commit(t, "contribute")
	assert.Equal(t, "test-user", actor, "the worker is told the member, as for the member's own sign-in")
	assert.False(t, reach.Review, "and that this request could not review")
}

// The pre-check counts a source approval the pusher may not make as sent for
// review, once per unit, as the worker does, so a producer that acts on the
// pre-check keeps its approval record. A refused approval of a translation
// keeps the reason it had.
func TestSyncPushCommit_VerdictPrecheckSendsASourceApprovalForReview(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token) // source language: en
	// The proposal store the server opens on PostgreSQL in production.
	srv.SourceProposalStore = bstore.NewSourceProposalStore(srv.ContentStore.(*bstore.PostgresStore).SQLDB())

	source := venue.UnitDecision{
		ItemName: "en.json", Unit: "b1", Variant: "en",
		Status: string(model.SourceStatusEstablished), ReviewState: venue.ReviewStateApproved,
		Updated: "2026-11-28T10:00:00Z",
	}
	french := venue.UnitDecision{
		ItemName: "en.json", Unit: "b1", Variant: "fr",
		Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
		Updated: "2026-11-28T10:00:00Z",
	}
	again := source
	again.Updated = "2026-11-28T10:05:00Z"
	rec := commitWithDecisions(t, srv, pid,
		platauth.PermManageFiles|platauth.PermTranslate|platauth.PermViewContent, nil,
		[]venue.UnitDecision{source, again, french})

	report := commitGovernance(t, rec)
	assert.Equal(t, []venue.ProposedApprovals{{Locale: "en", Count: 1}}, report.Proposed,
		"two records of one unit are one approval sent for review")
	assert.Equal(t, []venue.DecisionRefusal{
		{Locale: "fr", Kind: venue.VerdictApproval, Reason: venue.RefusedNoReviewPermission, Count: 1},
	}, report.Refusals)

	// A server that records no proposals refuses it, by its own reason.
	srv.SourceProposalStore = nil
	rec = commitWithDecisions(t, srv, pid,
		platauth.PermManageFiles|platauth.PermTranslate|platauth.PermViewContent, nil,
		[]venue.UnitDecision{source})
	report = commitGovernance(t, rec)
	assert.Empty(t, report.Proposed)
	assert.Equal(t, []venue.DecisionRefusal{
		{Locale: "en", Kind: venue.VerdictApproval, Reason: venue.RefusedSourceApproval, Count: 1},
	}, report.Refusals)
}

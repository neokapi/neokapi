package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// callCountingConnector hands out one file and counts how it is used.
type callCountingConnector struct {
	recordingConnector
	fetches, publishes, lists, probes, checks int
}

func (r *callCountingConnector) Fetch(context.Context, platconn.FetchOptions) ([]*platconn.ContentItem, error) {
	r.fetches++
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText("Fetched")
	return []*platconn.ContentItem{{Path: "fetched.txt", Format: "txt", Blocks: []*model.Block{b}}}, nil
}

func (r *callCountingConnector) Publish(context.Context, []*platconn.ContentItem, platconn.PublishOptions) error {
	r.publishes++
	return nil
}

// The fetch and publish routes of a connector act on a project of its
// workspace on which the caller may manage connectors. Any other project gets
// one refusal, and the connector is not used.
func TestConnectorRoutes_JudgeTheProjectTheyName(t *testing.T) {
	srv, _, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	ctx := t.Context()

	admin := &platauth.User{Email: "conn-admin@example.com", Name: "Admin"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, admin))
	require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, admin.ID, platauth.RoleAdmin))
	jwt, err := platauth.GenerateToken(admin, srv.Config.JWTSecret, time.Hour)
	require.NoError(t, err)

	// The caller administers the other workspace as well: the connector's own
	// workspace is what the project has to be in.
	other := &platauth.Workspace{Name: "Other", Slug: "other-ws"}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, other))
	require.NoError(t, srv.AuthStore.AddMember(ctx, other.ID, admin.ID, platauth.RoleAdmin))
	elsewhere := mustCreateProject(t, srv, "Elsewhere", other.ID).ID

	withheld := mustCreateProject(t, srv, "Withheld", wsID).ID
	require.NoError(t, srv.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: wsID, ProjectID: withheld, SubjectType: platauth.DenySubjectUser, SubjectID: admin.ID,
		DeniedPerms: platauth.PermManageConnectors, Reason: "withheld on this project",
	}))

	conn := &callCountingConnector{id: "c1"}
	srv.ConnectorReg.Register("counting", venueconn.CategoryCMS, func(map[string]string) (platconn.IntegrationConnector, error) {
		return conn, nil
	})
	_, err = srv.Services.Connector.AddConnector(wsID, "counting", map[string]string{"id": "c1"})
	require.NoError(t, err)

	callOn := func(t *testing.T, connID, verb, project string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/"+wsSlug+"/connectors/"+connID+"/"+verb,
			strings.NewReader(`{"project_id":"`+project+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+jwt)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)

		dec := json.NewDecoder(rec.Body)
		var body map[string]any
		require.NoError(t, dec.Decode(&body))
		require.ErrorIs(t, dec.Decode(&body), io.EOF, "the answer is one document")
		return rec.Code
	}
	call := func(t *testing.T, verb, project string) int {
		t.Helper()
		return callOn(t, "c1", verb, project)
	}
	files := func(t *testing.T, project string) int {
		t.Helper()
		blocks, err := srv.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: project})
		require.NoError(t, err)
		return len(blocks)
	}

	for _, tc := range []struct {
		name, project string
		want          int
	}{
		{"a project of another workspace", elsewhere, http.StatusNotFound},
		{"a project that does not exist", "no-such-project", http.StatusNotFound},
		{"a project the caller lacks the permission on", withheld, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, verb := range []string{"fetch", "publish"} {
				assert.Equal(t, tc.want, call(t, verb, tc.project), verb)
			}
			assert.Zero(t, conn.fetches)
			assert.Zero(t, conn.publishes)
			assert.Zero(t, files(t, tc.project))
		})
	}
	t.Run("a connector that does not exist", func(t *testing.T) {
		for _, verb := range []string{"fetch", "publish"} {
			assert.Equal(t, http.StatusNotFound, callOn(t, "no-such-connector", verb, pid), verb)
		}
	})
	t.Run("a project of the workspace", func(t *testing.T) {
		assert.Equal(t, http.StatusOK, call(t, "fetch", pid))
		assert.Equal(t, http.StatusOK, call(t, "publish", pid))
		assert.Equal(t, 1, conn.fetches)
		assert.Equal(t, 1, conn.publishes)
		assert.Equal(t, 1, files(t, pid))
	})
}

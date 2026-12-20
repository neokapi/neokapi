package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// commitWithParts posts a push commit carrying body to the handler, with the
// path and caller set as the router sets them.
func commitWithParts(t *testing.T, s *Server, projectID string, perms platauth.Permission, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return commitWithPartsAs(t, s, projectID, "test-user", perms, body)
}

// commitWithPartsAs is commitWithParts signed in as user.
func commitWithPartsAs(t *testing.T, s *Server, projectID, user string, perms platauth.Permission, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(body)
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(payload))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := s.GetEcho().NewContext(r, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "test"}, {Name: "id", Value: projectID}, {Name: "ref", Value: "main"}})
	c.Set("workspace_id", "test-ws")
	c.Set("user_id", user)
	// perms stands for the user's grant on this project; in the workspace
	// the user holds what their workspace role gives, no more than perms.
	p, _ := s.resolvePrincipal(t.Context(), principal.Request{UserID: user, ProjectID: projectID, WorkspaceID: "test-ws"})
	p.Project, p.Workspace = perms, p.Workspace&perms
	setPrincipal(c, p)
	// A denial writes its 403 and returns the sentinel the router swallows.
	if err := s.HandleSyncPushCommit(c); err != nil {
		require.ErrorIs(t, err, errAccessDenied)
	}
	return rec
}

// queuedManifest reads the manifest the commit handed the worker.
func queuedManifest(t *testing.T, s *Server, rec *httptest.ResponseRecorder) pushManifestWhole {
	t.Helper()
	var resp struct {
		PushID string `json:"push_id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	list, err := s.JobStore.ListJobsByPushID(t.Context(), resp.PushID)
	require.NoError(t, err)
	require.Len(t, list, 1)
	r, err := s.BlobStore.Download(t.Context(), list[0].Model)
	require.NoError(t, err)
	defer r.Close()
	raw, err := io.ReadAll(r)
	require.NoError(t, err)
	var m pushManifestWhole
	require.NoError(t, json.Unmarshal(raw, &m))
	return m
}

// The commit checks the terminology and context ledger parts before it accepts
// a push: a part it can already refuse refuses the whole push, with nothing
// queued. What it accepts goes to the worker with the attribution and the
// binding it decided, never the client's.
func TestSyncPushCommit_PartsPrecheck(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)

	manager := platauth.PermManageFiles | platauth.PermManageTerms | platauth.PermViewContent
	ordinary := &apiclient.TermsEdits{Creates: []apiclient.CreateConceptParams{{
		Domain: "ui", Terms: []apiclient.TermInfo{{Text: "Sign up", Locale: "en", Status: "approved"}},
	}}}
	governed := &apiclient.TermsEdits{Creates: []apiclient.CreateConceptParams{{
		Domain: "ui", Terms: []apiclient.TermInfo{{Text: "Click here", Locale: "en", Status: "forbidden"}},
	}}}

	// A workspace member whose grant on this project carries manage_terms.
	require.NoError(t, srv.AuthStore.CreateUser(t.Context(), &platauth.User{ID: "member", Email: "m@example.com", Name: "M"}))
	require.NoError(t, srv.AuthStore.AddMember(t.Context(), "test-ws", "member", platauth.RoleMember))

	for _, tc := range []struct {
		name  string
		user  string
		perms platauth.Permission
		body  map[string]any
		code  int
	}{
		{
			name:  "a project grant does not reach the workspace's terms",
			user:  "member",
			perms: manager,
			body:  map[string]any{"terms": ordinary},
			code:  http.StatusForbidden,
		},
		{
			name:  "terminology edits need manage_terms",
			perms: platauth.PermManageFiles | platauth.PermViewContent,
			body:  map[string]any{"terms": ordinary},
			code:  http.StatusForbidden,
		},
		{
			name:  "a governed edit on the direct path is refused",
			perms: manager,
			body:  map[string]any{"terms": governed},
			code:  http.StatusConflict,
		},
		{
			name:  "a proposal under an origin the server sets is refused",
			perms: manager,
			body: map[string]any{"terms": &apiclient.TermsEdits{Proposal: &apiclient.TermsProposal{
				Name: "kapi push", Origin: knowledge.PushOrigin(pid, "someone-else", ""),
				Ops: []apiclient.ChangeSetOpInput{{Op: "concept.delete", Payload: json.RawMessage(`{"concept_id":"c-one"}`)}},
			}}},
			code: http.StatusBadRequest,
		},
		{
			name:  "a ledger object outside the context layout is refused",
			perms: manager | platauth.PermManageVoice,
			body:  map[string]any{"context_objects": []apiclient.ContextObjectWire{{Name: "notes.txt", Data: []byte("x")}}},
			code:  http.StatusBadRequest,
		},
		{
			name:  "a segment that holds no operations of a project is refused",
			perms: manager | platauth.PermManageVoice,
			body: map[string]any{"context_objects": []apiclient.ContextObjectWire{{
				Name: workspace.SegmentName("w1", "000000000000000000000001"), Data: []byte("not a segment\n"),
			}}},
			code: http.StatusBadRequest,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user := tc.user
			if user == "" {
				user = "test-user"
			}
			rec := commitWithPartsAs(t, srv, pid, user, tc.perms, tc.body)
			assert.Equal(t, tc.code, rec.Code, rec.Body.String())
			assert.NotContains(t, rec.Body.String(), "push_id", "a refused part queues nothing")
		})
	}

	t.Run("accepted terms reach the worker attributed to the caller", func(t *testing.T) {
		rec := commitWithParts(t, srv, pid, manager, map[string]any{
			"terms":        ordinary,
			"terms_author": "someone-else",
			"context_key":  "prj_forged",
		})
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		m := queuedManifest(t, srv, rec)
		assert.Equal(t, "test-user", m.TermsAuthor, "the author is the signed-in caller")
		assert.Empty(t, m.ContextKey, "a binding is the handler's to decide")
		var edits apiclient.TermsEdits
		require.NoError(t, json.Unmarshal(m.Terms, &edits))
		require.Len(t, edits.Creates, 1)
	})
}

// A member who may push content and may not write the project's context is
// refused with a code that names the context, and nothing is queued.
func TestPushCommitNamesARefusedContextPart(t *testing.T) {
	s, token := newTestServer(t)
	pid := createProject(t, s, token)
	name := workspace.SegmentName("w1", "000000000000000000000001")
	objects := []apiclient.ContextObjectWire{{Name: name, Data: []byte("{}")}}
	for what, body := range map[string]map[string]any{
		"context alone":       {"context_objects": objects},
		"context and content": {"context_objects": objects, "tree": map[string]any{"items": map[string]any{"a.json": map[string]any{}}}},
	} {
		t.Run(what, func(t *testing.T) {
			rec := commitWithParts(t, s, pid, platauth.PermViewContent|platauth.PermManageFiles, body)
			require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			var refused ErrorResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &refused))
			assert.Equal(t, apiclient.ContextNoWriteCode, refused.Code, rec.Body.String())
		})
	}
}

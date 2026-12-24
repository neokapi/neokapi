package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errNoAnswer is a store that does not answer. No answer to a client holds it.
var errNoAnswer = errors.New("the database does not answer")

// policyUnread is an auth store whose separation-of-duties policy cannot be
// read while unread is set.
type policyUnread struct {
	auth.AuthStore
	unread bool
}

func (s *policyUnread) GetSoDMode(ctx context.Context, wsID string) (platauth.SoDMode, error) {
	if s.unread {
		return "", errNoAnswer
	}
	return s.AuthStore.GetSoDMode(ctx, wsID)
}

// An approval waits until the separation-of-duties policy can be read: one
// block's, a selection's, a pass over the stream and a publication answer 503
// and approve nothing.
func TestAnApprovalWaitsForThePolicyToBeRead(t *testing.T) {
	s, wsID, owner := newRecheckHarness(t)
	require.NoError(t, s.AuthStore.SetSoDMode(t.Context(), wsID, platauth.SoDBlock))
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{pendingFrBlock("b1", "Hello", "Bonjour")})
	bid := ids["Hello"]
	store := &policyUnread{AuthStore: s.AuthStore, unread: true}
	s.AuthStore = store

	person := changeCaller{user: owner, perms: platauth.PermAll, ws: wsID}
	routes := map[string]func() *httptest.ResponseRecorder{
		"a block": func() *httptest.ResponseRecorder {
			return callReviewBlockGoverned(t, s, wsID, projID, bid, approveBody("fr"), platauth.PermAll, owner)
		},
		"a selection": func() *httptest.ResponseRecorder {
			return failedReadCall(t, s, s.HandleBulkReviewBlocks, person, projID, http.MethodPost,
				`{"block_ids":["`+bid+`"],"target_locale":"fr","approve":true}`)
		},
		"a pass": func() *httptest.ResponseRecorder {
			return failedReadCall(t, s, s.HandleApprovePassing, person, projID, http.MethodPost, `{"locales":["fr"]}`)
		},
		"a publication": func() *httptest.ResponseRecorder {
			return failedReadCall(t, s, s.HandleSetBlockAccess, person, projID, http.MethodPut,
				`{"access":"published","locale":"fr"}`, [2]string{"bid", bid})
		},
	}
	for name, call := range routes {
		rec := call()
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "%s: %s", name, rec.Body)
		assert.NotContains(t, rec.Body.String(), errNoAnswer.Error(), name)
		assert.Equal(t, model.TargetStatusDraft, targetStatus(t, s, projID, bid, "fr"), name)
	}

	store.unread = false
	rec := routes["a block"]()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body)
	assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, s, projID, bid, "fr"))
}

// failedReadCall calls a project handler on main and renders the error it
// returns, as the server does.
func failedReadCall(t *testing.T, s *Server, h echo.HandlerFunc, who changeCaller, projectID, method, body string, params ...[2]string) *httptest.ResponseRecorder {
	t.Helper()
	e := echo.New()
	e.HTTPErrorHandler = s.httpErrorHandler
	req := httptest.NewRequestWithContext(t.Context(), method, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	names, values := []string{"ws", "id", "ref"}, []string{"test", projectID, "main"}
	for _, p := range params {
		names, values = append(names, p[0]), append(values, p[1])
	}
	c.SetPathValues(pathValuesOf(names, values))
	c.Set("workspace_id", who.ws)
	c.Set("user_id", who.user)
	setCallerPermissions(c, who.perms)
	if err := h(c); err != nil {
		s.httpErrorHandler(c, err)
	}
	return rec
}

// projectUnread is a content store whose projects cannot be read while unread
// is set.
type projectUnread struct {
	*bstore.PostgresStore
	unread bool
}

func (s *projectUnread) GetProject(ctx context.Context, id string) (*platstore.Project, error) {
	if s.unread {
		return nil, errNoAnswer
	}
	return s.PostgresStore.GetProject(ctx, id)
}

// A request for a project that cannot be read answers 503 with one body, for
// its member and for a member of another workspace, whether or not the project
// exists. So the answer tells nobody which it is.
func TestProjectAccess_WaitsForTheProjectToBeRead(t *testing.T) {
	s, member := newTestServer(t)
	outsider := addWorkspaceWithOwner(t, s, "other-ws", "other", "other-user", "other@example.com")
	cs := &projectUnread{PostgresStore: s.ContentStore.(*bstore.PostgresStore)}
	s.ContentStore = cs
	require.NoError(t, cs.CreateProject(t.Context(), &platstore.Project{ID: "p-there", Name: "There", DefaultSourceLanguage: "en", WorkspaceID: "test-ws"}))
	get := func(token, target string) (int, string) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/"+target, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, req)
		body := map[string]any{}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body)
		delete(body, "reference") // names the request
		said, err := json.Marshal(body)
		require.NoError(t, err)
		return rec.Code, string(said)
	}

	code, _ := get(member, "test/p-there")
	assert.Equal(t, http.StatusOK, code)
	for _, target := range []string{"other/p-there", "other/p-absent"} {
		code, _ = get(outsider, target)
		assert.Equal(t, http.StatusNotFound, code, target)
	}

	cs.unread = true
	_, want := get(member, "test/p-there")
	for _, tc := range []struct{ token, target string }{
		{member, "test/p-there"}, {member, "test/p-absent"}, {outsider, "other/p-there"}, {outsider, "other/p-absent"},
	} {
		code, said := get(tc.token, tc.target)
		assert.Equal(t, http.StatusServiceUnavailable, code, tc.target)
		assert.Equal(t, want, said, tc.target)
	}
	for _, known := range []string{"p-there", "There", "test-ws", errNoAnswer.Error()} {
		assert.NotContains(t, want, known)
	}
}

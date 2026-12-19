package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// A workspace's event stream carries that workspace's events only: what
// another workspace's members do, with or without a project, stays there.
func TestWorkspaceEvents_CarryOnlyTheWorkspacesOwn(t *testing.T) {
	srv, ownerJWT, wsSlug, _, _ := newProjectMembersTestServer(t)
	ctx := t.Context()
	owner, err := srv.AuthStore.GetUserByEmail(ctx, "pm-admin@example.com")
	require.NoError(t, err)

	// A second workspace with an owner of its own.
	other := &platauth.User{Email: "other-owner@example.com", Name: "Other"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, other))
	otherWS := &platauth.Workspace{Name: "Other", Slug: "other-ws"}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, otherWS))
	require.NoError(t, srv.AuthStore.AddMember(ctx, otherWS.ID, other.ID, platauth.RoleOwner))
	otherJWT, err := platauth.GenerateToken(other, srv.Config.JWTSecret, time.Hour)
	require.NoError(t, err)

	streamCtx, cancel := context.WithCancel(ctx)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/"+wsSlug+"/events", nil).WithContext(streamCtx)
	req.Header.Set("Authorization", "Bearer "+ownerJWT)
	rec := newSyncRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.GetEcho().ServeHTTP(rec, req)
	}()
	defer func() { cancel(); <-done }()
	require.Eventually(t, func() bool { return strings.Contains(rec.body(), ": connected") },
		2*time.Second, 10*time.Millisecond)

	post := func(jwt, path, body string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+jwt)
		w := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(w, r)
		require.Less(t, w.Code, 300, "%s: %s", path, w.Body.String())
	}
	// The other workspace acts first: a workspace event and a project event.
	post(otherJWT, otherWS.Slug+"/invites", `{"role":"member","ttl_days":1}`)
	post(otherJWT, otherWS.Slug+"/projects", `{"name":"Theirs","default_source_language":"en"}`)
	// Then this workspace: its event arrives after the other's would have.
	post(ownerJWT, wsSlug+"/invites", `{"role":"member","ttl_days":1}`)

	require.Eventually(t, func() bool { return strings.Contains(rec.body(), `"type":"invite.created"`) },
		2*time.Second, 10*time.Millisecond)
	body := rec.body()
	assert.Equal(t, 1, strings.Count(body, `"type":"invite.created"`), "only this workspace's invitation")
	assert.Contains(t, body, `"actor":"`+owner.ID+`"`)
	assert.NotContains(t, body, other.ID, "nothing the other workspace's owner did")
	assert.NotContains(t, body, `"type":"project.created"`)
}

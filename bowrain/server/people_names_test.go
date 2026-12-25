package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// An account with no name is listed under its handle, or with an empty name,
// and never under its id, in every list a client reads people from.
func TestNamelessMember_IsNeverListedUnderTheID(t *testing.T) {
	srv, token, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	ctx := t.Context()

	add := func(u *platauth.User) *platauth.User {
		t.Helper()
		require.NoError(t, srv.AuthStore.CreateUser(ctx, u))
		require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, u.ID, platauth.RoleAdmin))
		return u
	}
	handled := add(&platauth.User{Email: "sam.k@example.com"})
	home := &platauth.Workspace{Name: "sam", Slug: "sam", Type: platauth.WorkspaceTypePersonal}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, home))
	require.NoError(t, srv.AuthStore.AddMember(ctx, home.ID, handled.ID, platauth.RoleOwner))
	bare := add(&platauth.User{})
	require.NoError(t, srv.AuthStore.AddProjectMember(ctx, &platauth.ProjectMembership{
		ProjectID: pid, UserID: bare.ID, WorkspaceID: wsID, RoleID: roleIDNamed(t, srv, wsID, "project-admin"),
	}))

	type person struct {
		ID   string  `json:"id"`
		Name *string `json:"name"`
	}
	type member struct {
		UserID string `json:"user_id"`
		User   person `json:"user"`
	}
	read := func(path string, into any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), into))
	}
	want := func(names map[string]*string, id, name string) {
		t.Helper()
		require.Contains(t, names, id)
		require.NotNil(t, names[id], "the name is always sent, so a client can test it")
		assert.Equal(t, name, *names[id])
	}

	membersAt := func(path string) map[string]*string {
		t.Helper()
		var members []member
		read(path, &members)
		names := map[string]*string{}
		for _, m := range members {
			names[m.UserID] = m.User.Name
		}
		return names
	}
	ofWorkspace := membersAt("/api/v1/" + wsSlug + "/members")
	want(ofWorkspace, handled.ID, "sam")
	want(ofWorkspace, bare.ID, "")
	want(membersAt("/api/v1/"+wsSlug+"/"+pid+"/members"), bare.ID, "")

	var deciders []person
	read("/api/v1/"+wsSlug+"/"+pid+"/rules/main/assignees", &deciders)
	names := map[string]*string{}
	for _, d := range deciders {
		names[d.ID] = d.Name
	}
	want(names, handled.ID, "sam")
	want(names, bare.ID, "")

	assert.Equal(t, "Someone", srv.personInProse(ctx, bare.ID))
	assert.Equal(t, "Someone", srv.personInProse(ctx, ""))
	assert.Equal(t, bare.ID, srv.ledgerName(ctx, bare.ID), "the log tells two members with no name apart")
	assert.Equal(t, "sam", srv.ledgerName(ctx, handled.ID))
}

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/service"
	"github.com/neokapi/neokapi/core/id"
)

// A translation job is queued for a project of the request's workspace, on
// which the caller may translate into the job's language. Any other request is
// refused and queues nothing.
func TestCreateTranslationJob_JudgesTheJobsProject(t *testing.T) {
	srv, ownerJWT, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	ctx := t.Context()

	other := &platauth.Workspace{Name: "Other", Slug: "other-ws"}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, other))
	elsewhere := mustCreateProject(t, srv, "Elsewhere", other.ID).ID

	withheld := mustCreateProject(t, srv, "Withheld", wsID).ID
	owner, err := srv.AuthStore.GetUserByEmail(ctx, "pm-admin@example.com")
	require.NoError(t, err)
	require.NoError(t, srv.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: wsID, ProjectID: withheld, SubjectType: platauth.DenySubjectUser, SubjectID: owner.ID,
		DeniedPerms: platauth.PermTranslate, Reason: "withheld on this project",
	}, nil))

	viewer := &platauth.User{Email: "job-viewer@example.com", Name: "Viewer"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, viewer))
	require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, viewer.ID, platauth.RoleViewer))
	viewerJWT, err := platauth.GenerateToken(viewer, srv.Config.JWTSecret, time.Hour)
	require.NoError(t, err)

	// A translator into German on the workspace's own project.
	translator := &platauth.User{Email: "job-translator@example.com", Name: "Translator"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, translator))
	require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, translator.ID, platauth.RoleViewer))
	grantProjectRole(t, srv, wsID, pid, translator.ID, "translator", []string{"de"})
	translatorJWT, err := platauth.GenerateToken(translator, srv.Config.JWTSecret, time.Hour)
	require.NoError(t, err)

	queueIn := func(t *testing.T, jwt, project, locale string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/"+wsSlug+"/jobs/translate",
			strings.NewReader(`{"project_id":"`+project+`","item_name":"a.json","target_locale":"`+locale+`","provider_config_id":"cfg-1"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+jwt)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		return rec.Code
	}
	queue := func(t *testing.T, jwt, project string) int {
		t.Helper()
		return queueIn(t, jwt, project, "fr")
	}
	queued := func(t *testing.T) int {
		t.Helper()
		jobs, err := srv.JobStore.ListJobs(ctx, wsID, nil, 100)
		require.NoError(t, err)
		return len(jobs)
	}

	for _, tc := range []struct {
		name, jwt, project string
		want               int
	}{
		{"a project of another workspace", ownerJWT, elsewhere, http.StatusNotFound},
		{"a project that does not exist", ownerJWT, "no-such-project", http.StatusNotFound},
		{"a project the caller may not translate", ownerJWT, withheld, http.StatusForbidden},
		{"a caller who may not translate", viewerJWT, pid, http.StatusForbidden},
		{"a language the caller may not translate into", translatorJWT, pid, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, queue(t, tc.jwt, tc.project))
			assert.Zero(t, queued(t))
		})
	}
	t.Run("a project of the workspace", func(t *testing.T) {
		assert.Equal(t, http.StatusAccepted, queue(t, ownerJWT, pid))
		assert.Equal(t, 1, queued(t))
		assert.Equal(t, http.StatusAccepted, queueIn(t, translatorJWT, pid, "de"))
		assert.Equal(t, 2, queued(t))
	})
}

// A job is read by those who may view its project's content, and stopped by
// those who may start one there.
func TestJob_JudgesTheJobsProject(t *testing.T) {
	srv, ownerJWT, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	ctx := t.Context()
	withheld := mustCreateProject(t, srv, "Withheld", wsID).ID
	viewer := &platauth.User{Email: "job-viewer@example.com", Name: "Viewer"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, viewer))
	require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, viewer.ID, platauth.RoleViewer))
	require.NoError(t, srv.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: wsID, ProjectID: withheld, SubjectType: platauth.DenySubjectUser, SubjectID: viewer.ID,
		DeniedPerms: platauth.PermViewContent,
	}, nil))
	viewerJWT, err := platauth.GenerateToken(viewer, srv.Config.JWTSecret, time.Hour)
	require.NoError(t, err)

	route := func(project string) string {
		job := &jobs.TranslationJob{
			ID: id.New(), WorkspaceID: wsID, WorkspaceSlug: wsSlug, ProjectID: project, ItemName: "en.json",
			TargetLocale: "fr", Status: jobs.StatusQueued,
		}
		require.NoError(t, srv.JobStore.CreateJob(ctx, job))
		return "/api/v1/" + wsSlug + "/jobs/" + job.ID
	}
	seen, hidden := route(pid), route(withheld)
	assert.Equal(t, http.StatusOK, do(t, srv, http.MethodGet, seen, viewerJWT, ""))
	assert.Equal(t, http.StatusNotFound, do(t, srv, http.MethodGet, hidden, viewerJWT, ""))
	assert.Equal(t, http.StatusOK, do(t, srv, http.MethodGet, hidden, ownerJWT, ""))
	assert.Equal(t, http.StatusForbidden, do(t, srv, http.MethodDelete, seen, viewerJWT, ""))

	// A token bound to one project reads and stops the jobs of that project, as
	// far as its scope goes, and finds no other.
	token := func(scope string) string {
		owner, err := srv.AuthStore.GetUserByEmail(ctx, "pm-admin@example.com")
		require.NoError(t, err)
		tok, _, err := srv.Services.Auth.CreateAPIToken(ctx, service.APITokenSpec{
			UserID: owner.ID, WorkspaceID: wsID, Name: scope, ScopesJSON: `["project:` + pid + `:` + scope + `"]`,
		})
		require.NoError(t, err)
		jwt, err := platauth.GenerateExchangedToken(owner, tok, srv.Config.JWTSecret, time.Hour)
		require.NoError(t, err)
		return jwt
	}
	reads, translates := token("read"), token("translate")
	assert.Equal(t, http.StatusOK, do(t, srv, http.MethodGet, seen, reads, ""))
	assert.Equal(t, http.StatusForbidden, do(t, srv, http.MethodDelete, seen, reads, ""))
	assert.Equal(t, http.StatusNotFound, do(t, srv, http.MethodGet, hidden, reads, ""))
	assert.Equal(t, http.StatusNotFound, do(t, srv, http.MethodDelete, hidden, translates, ""))
	assert.Equal(t, http.StatusNoContent, do(t, srv, http.MethodDelete, seen, translates, ""))
	assert.Equal(t, http.StatusNoContent, do(t, srv, http.MethodDelete, seen, ownerJWT, ""))
}

// The project route queues a job for its own project, for a caller who may
// translate there into the job's language.
func TestCreateProjectTranslationJob_NeedsTheTranslatePermission(t *testing.T) {
	srv, ownerJWT, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	ctx := t.Context()

	member := func(email string, languages []string) string {
		u := &platauth.User{Email: email, Name: email}
		require.NoError(t, srv.AuthStore.CreateUser(ctx, u))
		require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, u.ID, platauth.RoleViewer))
		if languages != nil {
			grantProjectRole(t, srv, wsID, pid, u.ID, "translator", languages)
		}
		jwt, err := platauth.GenerateToken(u, srv.Config.JWTSecret, time.Hour)
		require.NoError(t, err)
		return jwt
	}
	viewerJWT := member("sync-viewer@example.com", nil)
	translatorJWT := member("sync-translator@example.com", []string{"de"})

	queue := func(t *testing.T, jwt, locale string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/"+wsSlug+"/"+pid+"/sync/main/translate",
			strings.NewReader(`{"item_name":"a.json","target_locale":"`+locale+`","provider_config_id":"cfg-1"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+jwt)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		return rec.Code
	}
	queued := func(t *testing.T) int {
		t.Helper()
		jobs, err := srv.JobStore.ListJobs(ctx, wsID, nil, 100)
		require.NoError(t, err)
		return len(jobs)
	}

	assert.Equal(t, http.StatusForbidden, queue(t, viewerJWT, "fr"), "a caller who may not translate")
	assert.Equal(t, http.StatusForbidden, queue(t, translatorJWT, "fr"), "a language the caller may not translate into")
	assert.Zero(t, queued(t))

	assert.Equal(t, http.StatusAccepted, queue(t, translatorJWT, "de"))
	assert.Equal(t, http.StatusAccepted, queue(t, ownerJWT, "fr"))
	assert.Equal(t, 2, queued(t))
}

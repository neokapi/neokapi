package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	bvoice "github.com/neokapi/neokapi/bowrain/voice"
)

// openReads are the reads that answer a member whatever permissions they hold,
// with the reason. What each answers names nothing the member may not view. A
// read of a project's or the workspace's content, settings or usage never
// belongs here.
var openReads = map[string]string{
	"/api/v1/:ws/projects":          "lists the projects the caller may view",
	"/api/v1/:ws/archived-projects": "lists the projects the caller may view",
	"/api/v1/:ws/context/queue":     "counts in the projects the caller may view",
	"/api/v1/:ws/review/queue":      "lists what the caller may decide in the projects they may view",
	"/api/v1/:ws/tasks":             "lists the tasks of the projects the caller may view",
	"/api/v1/:ws/tasks/counts":      "counts the tasks of the projects the caller may view",
	"/api/v1/:ws/activities":        "lists the activity of the projects the caller may view",
	"/api/v1/:ws/feed":              "lists the feed of the projects the caller may view",
	"/api/v1/:ws/drafting":          "lists the stopped drafting of the projects the caller may view",
	"/api/v1/:ws/jobs":              "lists the jobs of the projects the caller may view",
	"/api/v1/:ws/events":            "sends the events of the projects the caller may view",
	"/api/v1/:ws/loop-rollup":       "sums the projects the caller may view",
	"/api/v1/:ws/voice/rollup":      "sums the projects the caller may view",

	"/api/v1/:ws/:id/permissions":          "the caller's own permissions",
	"/api/v1/:ws/permissions":              "the caller's own permissions",
	"/api/v1/:ws/tokens":                   "the caller's own API tokens",
	"/api/v1/:ws/notifications":            "the caller's own notifications",
	"/api/v1/:ws/notification-preferences": "the caller's own preferences",
	"/api/v1/:ws/digest-settings":          "the caller's own preferences",

	"/api/v1/projects/:id/ship.json": "public once the project publishes it, and not found until then",
}

// TestReads_AskForAPermission asks every GET route of a workspace and of a
// project as a member who holds no permission, and with an owner's API token
// that is bound to another project. Neither reads anything but what openReads
// lists. Where the :id of a route is not a project's, as in /jobs/:id, the
// token asks with its own project's id. A new route fails here until its
// handler asks for a permission.
func TestReads_AskForAPermission(t *testing.T) {
	pw := newPolicyWorkspace(t)
	db := pw.srv.ContentStore.(*bstore.PostgresStore).DB()
	pw.srv.TaskStore = bstore.NewTaskStore(db.DB)
	pw.srv.AutomationRunStore = bstore.NewAutomationRunStore(db.DB)
	project, tokens := pw.newProject(t), pw.newProject(t)
	task := &bstore.Task{WorkspaceID: pw.wsID, ProjectID: project, Type: "review", Title: "Review the guide"}
	require.NoError(t, pw.srv.TaskStore.Create(t.Context(), task))

	job := &jobs.TranslationJob{ID: "job", WorkspaceID: pw.wsID, WorkspaceSlug: pw.slug, ProjectID: project, ItemName: "guide.md", TargetLocale: "nb", Status: jobs.StatusQueued}
	require.NoError(t, pw.srv.JobStore.CreateJob(t.Context(), job))
	// The reads of a thing that has an id of its own and is judged by the
	// project it belongs to. To a caller who may not view that project it does
	// not exist.
	things := map[string]string{"/api/v1/:ws/tasks/:taskId": task.ID, "/api/v1/:ws/jobs/:id": job.ID}

	nobody := pw.byRole[platauth.RoleMember]
	require.NoError(t, pw.srv.AuthStore.SetWorkspaceRoleOverride(t.Context(), pw.wsID, platauth.RoleMember, 0))
	bound := pw.mintToken(t, "bound", `["project:`+tokens+`:*"]`)

	routed := map[string]bool{}
	for _, r := range pw.srv.GetEcho().Router().Routes() {
		ofProject := strings.HasPrefix(r.Path, "/api/v1/projects/:id/")
		if r.Method != http.MethodGet || (!ofProject && !strings.HasPrefix(r.Path, "/api/v1/:ws")) {
			continue
		}
		routed[r.Path] = true
		path := func(id string) string {
			return strings.NewReplacer(
				":ws", pw.slug, ":id", id, ":ref", "main", ":stream", "main",
			).Replace(r.Path) + "?locale=nb&item=guide.md&ids=c1"
		}
		before, _, _ := strings.Cut(r.Path, "/:id")
		namesProject := before == "/api/v1/:ws" || strings.HasSuffix(before, "/projects")
		t.Run(r.Path, func(t *testing.T) {
			if thing, ok := things[r.Path]; ok {
				at := func(id string) string {
					return strings.NewReplacer(":ws", pw.slug, ":id", id, ":taskId", id).Replace(r.Path)
				}
				for _, bearer := range []string{nobody, bound} {
					gone, there := pw.read(t, at(noSuchThing), bearer), pw.read(t, at(thing), bearer)
					assert.Equal(t, http.StatusNotFound, there.Code, there.Body.String())
					assertAnsweredAlike(t, gone, noSuchThing, there, thing)
				}
				return
			}
			asNobody, asBound := pw.read(t, path(project), nobody), pw.read(t, path(project), bound)
			if !namesProject {
				asBound = pw.read(t, path(tokens), bound)
			}
			if why, open := openReads[r.Path]; open {
				assert.NotEqual(t, http.StatusForbidden, asNobody.Code, "listed as open: %s", why)
				assert.NotContains(t, asNobody.Body.String(), project)
				assert.NotContains(t, asBound.Body.String(), project)
				return
			}
			assert.Equal(t, http.StatusForbidden, asNobody.Code, asNobody.Body.String())
			// To a bound token another project does not exist.
			assert.Contains(t, []int{http.StatusForbidden, http.StatusNotFound}, asBound.Code, asBound.Body.String())
		})
	}
	require.NotEmpty(t, routed)
	for path := range openReads {
		assert.True(t, routed[path], "openReads lists %s, which the server no longer routes", path)
	}
}

// A read that spans the workspace's projects answers for the ones whose
// content the caller may view: here one, by a membership of that project.
func TestReads_WorkspaceListsNameTheProjectsInView(t *testing.T) {
	pw := newPolicyWorkspace(t)
	mine, theirs := pw.newProject(t), pw.newProject(t)
	member := pw.byRole[platauth.RoleMember]
	require.NoError(t, pw.srv.AuthStore.SetWorkspaceRoleOverride(t.Context(), pw.wsID, platauth.RoleMember, 0))
	rec := pw.do(t, http.MethodPost, "/api/v1/"+pw.slug+"/"+mine+"/members", pw.byRole[platauth.RoleOwner],
		`{"user_id":"user-member","role_id":"`+pw.roleID(t, "observer")+`"}`)
	require.Less(t, rec.Code, 300, rec.Body.String())

	vs, err := bvoice.NewPostgresVoiceStore(pw.srv.ContentStore.(*bstore.PostgresStore).DB())
	require.NoError(t, err)
	pw.srv.VoiceStore = vs
	for _, id := range []string{mine, theirs} {
		pw.srv.dashboardCache.Store(dashboardCacheKey(pw.wsID, id, "main"), &dashboardCacheEntry{
			stats: &store.TranslationDashboardStats{}, expiresAt: time.Now().Add(time.Minute),
		})
	}

	projects := func(path string) string {
		rec := pw.read(t, "/api/v1/"+pw.slug+path, member)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return rec.Body.String()
	}
	for _, path := range []string{"/projects", "/context/queue", "/voice/rollup", "/loop-rollup"} {
		assert.Contains(t, projects(path), mine, path)
		assert.NotContains(t, projects(path), theirs, path)
	}

	for _, id := range []string{mine, theirs} {
		rec := pw.do(t, http.MethodDelete, "/api/v1/"+pw.slug+"/"+id, pw.byRole[platauth.RoleOwner], "")
		require.Less(t, rec.Code, 300, rec.Body.String())
	}
	assert.Contains(t, projects("/archived-projects"), mine)
	assert.NotContains(t, projects("/archived-projects"), theirs)
}

func (pw *policyWorkspace) newProject(t *testing.T) string {
	t.Helper()
	rec := pw.do(t, http.MethodPost, "/api/v1/"+pw.slug+"/projects", pw.byRole[platauth.RoleOwner], policyProjectBody)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var p struct{ ID string }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &p))
	return p.ID
}

func (pw *policyWorkspace) roleID(t *testing.T, name string) string {
	t.Helper()
	roles, err := pw.srv.AuthStore.ListRoleTemplates(t.Context(), pw.wsID)
	require.NoError(t, err)
	for _, r := range roles {
		if r.Name == name {
			return r.ID
		}
	}
	t.Fatalf("no role %q", name)
	return ""
}

// read makes a GET request. A stream of events answers until its reader leaves,
// so this one leaves once the stream is open, and after five seconds whatever
// happens.
func (pw *policyWorkspace) read(t *testing.T, path, bearer string) *httptest.ResponseRecorder {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	rec := httptest.NewRecorder()
	pw.srv.GetEcho().ServeHTTP(streamLeaver{rec, cancel}, req)
	return rec
}

// streamLeaver calls leave when an event stream sends its first bytes.
type streamLeaver struct {
	*httptest.ResponseRecorder
	leave func()
}

func (w streamLeaver) Flush() {
	w.ResponseRecorder.Flush()
	if strings.HasPrefix(w.Header().Get("Content-Type"), "text/event-stream") {
		w.leave()
	}
}

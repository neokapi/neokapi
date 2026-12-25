package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// shutOut withholds everything on the project feeds from the member.
func (e *thingsEnv) shutOut(t *testing.T) {
	t.Helper()
	require.NoError(t, e.srv.AuthStore.CreateDenyRule(t.Context(), &platauth.DenyRule{
		WorkspaceID: e.wsID, ProjectID: e.feeds, SubjectType: platauth.DenySubjectUser,
		SubjectID: e.userID(t, "member"), DeniedPerms: platauth.PermAll,
	}, nil))
}

// ofTheGuide adds two callers who may view the guide and nothing else in the
// workspace: "guest", whose role holds no permission and who belongs to that one
// project, and "token", an owner's API token bound to it.
func (e *thingsEnv) ofTheGuide(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, e.srv.AuthStore.SetWorkspaceRoleOverride(ctx, e.wsID, platauth.RoleViewer, 0))
	rec := e.ask(t, "owner", http.MethodPost, "/"+e.pid+"/members",
		`{"user_id":"`+e.userID(t, "viewer")+`","role_id":"`+roleIDNamed(t, e.srv, e.wsID, "observer")+`"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	e.jwts["guest"] = e.jwts["viewer"]
	_, token, err := e.srv.Services.Auth.CreateAPIToken(ctx, service.APITokenSpec{
		UserID: e.userID(t, "owner"), WorkspaceID: e.wsID, Name: "guide", ScopesJSON: `["project:` + e.pid + `:*"]`,
	})
	require.NoError(t, err)
	e.jwts["token"] = token
}

// The lists of a workspace hold the entries of the projects the caller may
// view, and the ones that name no project for a caller who may view the
// workspace. A page, a cursor and a count are of those entries and no other.
func TestLists_HoldTheProjectsInView(t *testing.T) {
	env := newThingsEnv(t)
	env.shutOut(t)
	env.ofTheGuide(t)
	ctx, srv := t.Context(), env.srv
	archived := mustCreateProject(t, srv, "Archived", env.wsID).ID
	require.NoError(t, srv.ContentStore.ArchiveProject(ctx, archived))

	// newThingsEnv made one of each in feeds. More of feeds lie among these, so a
	// page that is cut before it is filtered comes up short.
	for title, project := range map[string]string{"Of the guide": env.pid, "Of the workspace": "", "Of an archived project": archived, "Of a deleted project": "gone"} {
		require.NoError(t, srv.TaskStore.Create(ctx, &bstore.Task{WorkspaceID: env.wsID, ProjectID: project, Type: "review", Title: title}))
		require.NoError(t, srv.ActivityStore.Create(ctx, &bstore.Activity{WorkspaceID: env.wsID, ProjectID: project, Type: "push", Summary: title}))
	}
	for _, id := range []string{"1", "2"} {
		require.NoError(t, srv.TaskStore.Create(ctx, &bstore.Task{WorkspaceID: env.wsID, ProjectID: env.feeds, Type: "review", Title: "Of the feeds " + id}))
		require.NoError(t, srv.ActivityStore.Create(ctx, &bstore.Activity{WorkspaceID: env.wsID, ProjectID: env.feeds, Type: "push", Summary: "Of the feeds " + id}))
	}
	for id, project := range map[string]string{"job-guide": env.pid, "job-gone": "gone"} {
		require.NoError(t, srv.JobStore.CreateJob(ctx, &jobs.TranslationJob{
			ID: id, WorkspaceID: env.wsID, WorkspaceSlug: env.ws, ProjectID: project, ItemName: "en.json", TargetLocale: "fr", Status: jobs.StatusQueued,
		}))
	}
	_, err := srv.ConnectorConfigStore.Upsert(ctx, &bstore.ConnectorConfig{
		ID: "orphan", WorkspaceID: env.wsID, Type: "counting", Config: map[string]string{"id": "orphan", "project_id": "gone"},
	})
	require.NoError(t, err)
	for _, who := range []string{"member", "owner", "guest"} {
		require.NoError(t, srv.ActivityStore.SetActivitySeenAt(ctx, env.userID(t, who), env.wsID, time.Now().Add(-time.Hour)))
	}

	get := func(t *testing.T, who, path string, into any) string {
		t.Helper()
		rec := env.ask(t, who, http.MethodGet, path, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), into))
		return rec.Body.String()
	}
	// pages reads a list one entry at a time and returns what names each.
	pages := func(t *testing.T, who, path, entries, name string) []string {
		t.Helper()
		var out []string
		for cursor, more := "", true; more; {
			var page map[string]json.RawMessage
			body := get(t, who, path+"?limit=1&cursor="+url.QueryEscape(cursor), &page)
			if who != "owner" {
				assert.NotContains(t, body, env.feeds)
			}
			var rows []map[string]any
			require.NoError(t, json.Unmarshal(page[entries], &rows))
			require.Len(t, rows, 1, "a page is full while there are entries")
			out = append(out, rows[0][name].(string))
			cursor = strings.Trim(string(page["next_cursor"]), `"`)
			more = cursor != ""
		}
		slices.Sort(out)
		return out
	}
	inView := []string{"Of an archived project", "Of the guide", "Of the workspace"}
	all := []string{"Of an archived project", "Of the feeds 1", "Of the feeds 2", "Of the guide", "Of the workspace"}
	guide := []string{"Of the guide"}
	many := map[string]int{"member": 3, "owner": 6, "guest": 1, "token": 1}

	t.Run("tasks", func(t *testing.T) {
		assert.Equal(t, inView, pages(t, "member", "/tasks", "tasks", "title"))
		assert.Equal(t, append(slices.Clone(all), "Review the feed"), pages(t, "owner", "/tasks", "tasks", "title"))
		assert.Equal(t, guide, pages(t, "guest", "/tasks", "tasks", "title"))
		assert.Equal(t, guide, pages(t, "token", "/tasks", "tasks", "title"))
		for who, want := range many {
			var counts bstore.TaskCounts
			get(t, who, "/tasks/counts", &counts)
			assert.Equal(t, want, counts.Total, who)
			assert.Equal(t, want, counts.ByStatus["open"], who)
		}
	})
	t.Run("activity", func(t *testing.T) {
		assert.Equal(t, inView, pages(t, "member", "/activities", "activities", "summary"))
		assert.Equal(t, append(slices.Clone(all), "Pushed"), pages(t, "owner", "/activities", "activities", "summary"))
		assert.Equal(t, guide, pages(t, "guest", "/activities", "activities", "summary"))
		assert.Equal(t, guide, pages(t, "token", "/activities", "activities", "summary"))
		for who, want := range many {
			var list ActivityListResponse
			get(t, who, "/activities", &list)
			require.NotNil(t, list.NewCount)
			assert.Equal(t, want, *list.NewCount, who)
		}
	})
	ids := func(t *testing.T, who, path string) []string {
		t.Helper()
		var rows []map[string]any
		get(t, who, path, &rows)
		var out []string
		for _, r := range rows {
			out = append(out, r["id"].(string))
		}
		slices.Sort(out)
		return out
	}
	t.Run("jobs", func(t *testing.T) {
		for _, who := range []string{"member", "guest", "token"} {
			assert.Equal(t, []string{"job-guide"}, ids(t, who, "/jobs"), who)
		}
		assert.Equal(t, []string{"job-feeds", "job-guide"}, ids(t, "owner", "/jobs"))
	})
	t.Run("nothing in view", func(t *testing.T) {
		require.NoError(t, srv.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
			WorkspaceID: env.wsID, SubjectType: platauth.DenySubjectUser,
			SubjectID: env.userID(t, "admin"), DeniedPerms: platauth.PermViewContent,
		}, nil))
		for path, want := range map[string]string{
			"/tasks":        `{"tasks":[]}`,
			"/tasks/counts": `{"total":0,"by_status":{"open":0,"in_progress":0,"completed":0,"cancelled":0}}`,
			"/activities":   `{"activities":[],"new_count":0}`,
			"/jobs":         `[]`,
		} {
			rec := env.ask(t, "admin", http.MethodGet, path, "")
			assert.Equal(t, http.StatusOK, rec.Code, path)
			assert.JSONEq(t, want, rec.Body.String(), path)
		}
	})
	t.Run("connectors", func(t *testing.T) {
		assert.Equal(t, []string{"orphan", "shared"}, ids(t, "member", "/connectors"))
		assert.Equal(t, []string{"bound", "orphan", "shared"}, ids(t, "owner", "/connectors"))
		srv.ConnectorConfigStore = nil // the live connectors answer
		assert.Equal(t, []string{"shared"}, ids(t, "member", "/connectors"))
		assert.Equal(t, []string{"bound", "shared"}, ids(t, "owner", "/connectors"))
	})
}

// A concept limited to a project counts for the members who may view that
// project.
func TestConceptCounts_AreOfTheProjectsInView(t *testing.T) {
	env := newThingsEnv(t)
	env.shutOut(t)
	for who, want := range map[string]float64{"member": 1, "owner": 2} {
		read := func(path string) map[string]any {
			rec := env.ask(t, who, http.MethodGet, path, "")
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var out map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
			return out
		}
		assert.Equal(t, want, read("/concepts/count")["count"], who)
		counts := read("/concepts/status-counts")
		assert.Equal(t, want, counts["total"], who)
		assert.Equal(t, want, counts["by_status"].(map[string]any)["preferred"], who)
		assert.Equal(t, want, read("/concepts/locale-coverage")["total"], who)
	}
}

// Work is given to a member who may view the project it belongs to. Every other
// id gets one answer, whether or not somebody has it.
func TestTasks_AreGivenToMembersInView(t *testing.T) {
	env := newThingsEnv(t)
	env.shutOut(t)
	outsider, shutOut, admin := env.userID(t, "outsider"), env.userID(t, "member"), env.userID(t, "admin")
	give := func(id string) map[string]*httptest.ResponseRecorder {
		return map[string]*httptest.ResponseRecorder{
			"create": env.ask(t, "owner", http.MethodPost, "/tasks", `{"project_id":"`+env.feeds+`","type":"review","title":"Another","assignee_id":"`+id+`"}`),
			"update": env.ask(t, "owner", http.MethodPatch, "/tasks/"+env.task, `{"assignee_id":"`+id+`"}`),
			"assign": env.ask(t, "owner", http.MethodPost, "/tasks/"+env.task+"/assign", `{"assignee_id":"`+id+`"}`),
		}
	}
	unknown := give("nobody-has-this-id")
	for _, id := range []string{outsider, shutOut} {
		for route, rec := range give(id) {
			assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, "%s: %s", route, rec.Body.String())
			assert.Equal(t, unknown[route].Body.String(), rec.Body.String(), route)
		}
	}
	held, err := env.srv.TaskStore.List(t.Context(), bstore.TaskQuery{WorkspaceID: env.wsID})
	require.NoError(t, err)
	require.Len(t, held.Tasks, 1, "a refused task is not made")
	assert.Empty(t, held.Tasks[0].AssigneeID)

	for route, rec := range give(admin) {
		assert.Less(t, rec.Code, 300, "%s: %s", route, rec.Body.String())
	}
	rec := env.ask(t, "owner", http.MethodPatch, "/tasks/"+env.task, `{"assignee_id":""}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	task, err := env.srv.TaskStore.Get(t.Context(), env.wsID, env.task)
	require.NoError(t, err)
	assert.Empty(t, task.AssigneeID, "a task can be given back")

	// A task of no project is the workspace's: whoever may view the workspace
	// takes it, the member shut out of one project too.
	env.ofTheGuide(t)
	of := &bstore.Task{WorkspaceID: env.wsID, Type: "review_terms", Title: "Review a change"}
	require.NoError(t, env.srv.TaskStore.Create(t.Context(), of))
	for id, want := range map[string]int{shutOut: http.StatusOK, admin: http.StatusOK, env.userID(t, "guest"): http.StatusUnprocessableEntity, outsider: http.StatusUnprocessableEntity} {
		for _, rec := range []*httptest.ResponseRecorder{
			env.ask(t, "owner", http.MethodPatch, "/tasks/"+of.ID, `{"assignee_id":"`+id+`"}`),
			env.ask(t, "owner", http.MethodPost, "/tasks/"+of.ID+"/assign", `{"assignee_id":"`+id+`"}`),
		} {
			assert.Equal(t, want, rec.Code, rec.Body.String())
			if want != http.StatusOK {
				assert.JSONEq(t, `{"error":"the assignee is not a member who may view this workspace"}`, rec.Body.String())
			}
		}
	}
}

// A history entry names its author by user id and name when a member made the
// change, a tool by its own name, and nobody by an email address.
func TestBlockHistory_NamesNobodyByAddress(t *testing.T) {
	env := newThingsEnv(t)
	admin := env.userID(t, "admin")
	_, err := env.srv.ContentStore.(*bstore.PostgresStore).SQLDB().ExecContext(t.Context(),
		`INSERT INTO block_history (project_id, stream, block_id, locale, change_type, text, author)
		 SELECT $1, 'main', 'b1', 'fr', 'decision', '', a FROM unnest($2::text[]) WITH ORDINALITY AS r(a, n) ORDER BY n DESC`,
		env.pid, []string{admin, "admin@example.com", "outsider@example.com", "stranger@example.com", "tool/nightly-sync", "system"})
	require.NoError(t, err)

	rec := env.ask(t, "owner", http.MethodGet, "/"+env.pid+"/blocks/main/b1/history?locale=fr", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "@")
	var entries []struct{ Author, AuthorName string }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &entries))
	assert.Equal(t, []struct{ Author, AuthorName string }{
		{admin, "admin"}, {"", "admin"}, {"", ""}, {"", ""}, {"tool/nightly-sync", ""}, {"system", ""},
	}, entries)
}

// The workspace's event stream sends the events of the projects its reader may
// view and, to a reader who may view the workspace, those of the workspace.
func TestWorkspaceEvents_SendTheProjectsInView(t *testing.T) {
	env := newThingsEnv(t)
	env.shutOut(t)
	env.ofTheGuide(t)
	open := func(who string) *syncRecorder {
		ctx, cancel := context.WithCancel(t.Context())
		req := httptest.NewRequest(http.MethodGet, "/api/v1/"+env.ws+"/events", nil).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer "+env.jwts[who])
		rec, done := newSyncRecorder(), make(chan struct{})
		go func() {
			defer close(done)
			env.srv.GetEcho().ServeHTTP(rec, req)
		}()
		t.Cleanup(func() { cancel(); <-done })
		require.Eventually(t, func() bool { return strings.Contains(rec.body(), ": connected") }, 5*time.Second, 10*time.Millisecond)
		return rec
	}
	member, owner, guest, token := open("member"), open("owner"), open("guest"), open("token")

	// The relay hands an event to every open stream at once and each stream
	// sends in order. So a stream that has an event has passed over the ones
	// before it.
	arrives := func(rec *syncRecorder, item string) {
		t.Helper()
		require.Eventually(t, func() bool { return strings.Contains(rec.body(), item) }, 5*time.Second, 10*time.Millisecond, "%s: %s", item, rec.body())
	}
	env.srv.EventBus.Publish(platev.Event{Type: "item.updated", WorkspaceID: env.wsID, ProjectID: env.feeds, Data: map[string]string{"item_name": "unpublished.json"}})
	arrives(owner, "unpublished.json")
	env.srv.EventBus.Publish(platev.Event{Type: "item.updated", WorkspaceID: env.wsID, ProjectID: env.pid, Data: map[string]string{"item_name": "guide.json"}})
	arrives(owner, "guide.json")
	env.srv.EventBus.Publish(platev.Event{Type: "member.added", WorkspaceID: env.wsID})
	arrives(member, "member.added")
	env.srv.EventBus.Publish(platev.Event{Type: "item.updated", WorkspaceID: env.wsID, ProjectID: env.pid, Data: map[string]string{"item_name": "last.json"}})
	for _, rec := range []*syncRecorder{member, guest, token} {
		arrives(rec, "last.json")
		assert.Contains(t, rec.body(), "guide.json")
		assert.NotContains(t, rec.body(), "unpublished.json")
		assert.NotContains(t, rec.body(), env.feeds)
	}
	assert.NotContains(t, guest.body(), "member.added", "an event of the workspace")
	assert.NotContains(t, token.body(), "member.added", "an event of the workspace")
}

// Someone who loses a project, or the workspace, while a stream is open gets no
// event of it once the answer kept for them runs out.
func TestEventFilter_AsksAgain(t *testing.T) {
	env := newThingsEnv(t)
	now := time.Now()
	filter := newEventFilter(env.srv, caller{userID: env.userID(t, "member")})
	filter.now = func() time.Time { return now }
	feeds, workspace := platev.Event{ProjectID: env.feeds}, platev.Event{WorkspaceID: env.wsID}
	assert.True(t, filter.allows(t.Context(), feeds))

	env.shutOut(t)
	now = now.Add(eventAccessTTL)
	assert.False(t, filter.allows(t.Context(), feeds))
	assert.True(t, filter.allows(t.Context(), workspace))

	require.NoError(t, env.srv.AuthStore.RemoveMember(t.Context(), env.wsID, env.userID(t, "member"), platauth.WorkspaceRoles))
	now = now.Add(eventAccessTTL)
	assert.False(t, filter.allows(t.Context(), workspace))
}

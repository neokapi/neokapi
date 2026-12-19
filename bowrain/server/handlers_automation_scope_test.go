package server

import (
	"net/http"
	"testing"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// automationScopeFixture is two workspaces, each with one project, with the
// automation and task stores on the server's own database.
type automationScopeFixture struct {
	s          *Server
	ownerToken string // owner of "test" (test-ws), which holds proj-a
	otherToken string // owner of "other" (other-ws), which holds proj-b
}

func newAutomationScopeFixture(t *testing.T) *automationScopeFixture {
	t.Helper()
	s, ownerToken := newTestServer(t)
	otherToken := addWorkspaceWithOwner(t, s, "other-ws", "other", "other-user", "other@example.com")
	pg, ok := s.ContentStore.(*bstore.PostgresStore)
	require.True(t, ok, "the test server's content store is PostgreSQL")
	db := pg.SQLDB()
	s.AutomationRuleStore = event.NewRuleStore(db)
	s.AutomationRunStore = bstore.NewAutomationRunStore(db)
	s.runManager = s.newRunManager()
	s.TaskStore = bstore.NewTaskStore(db)

	for _, p := range []*platstore.Project{
		{ID: "proj-a", Name: "A", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: "test-ws"},
		{ID: "proj-b", Name: "B", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: "other-ws"},
	} {
		require.NoError(t, s.ContentStore.CreateProject(t.Context(), p))
	}
	return &automationScopeFixture{s: s, ownerToken: ownerToken, otherToken: otherToken}
}

func (f *automationScopeFixture) rule(t *testing.T, projectID, id string, builtin bool) {
	t.Helper()
	require.NoError(t, f.s.AutomationRuleStore.CreateRule(t.Context(), &event.StoredRule{
		ID: id, ProjectID: projectID, Name: "Rule " + id, Trigger: platev.EventPushCompleted,
		Actions: []event.AutomationAction{{Type: "notify"}}, Enabled: true, Builtin: builtin,
	}))
}

func (f *automationScopeFixture) rules(t *testing.T, projectID string) map[string]event.StoredRule {
	t.Helper()
	list, err := f.s.AutomationRuleStore.ListRules(t.Context(), projectID)
	require.NoError(t, err)
	out := map[string]event.StoredRule{}
	for _, r := range list {
		out[r.ID] = r
	}
	return out
}

// run creates a running automation run with one running step and one log line.
func (f *automationScopeFixture) run(t *testing.T, projectID, runID string) *bstore.AutomationStep {
	t.Helper()
	ctx := t.Context()
	store := f.s.AutomationRunStore
	require.NoError(t, store.CreateRun(ctx, &bstore.AutomationRun{
		ID: runID, ProjectID: projectID, TriggerType: string(platev.EventPushCompleted), Status: bstore.RunStatusRunning,
	}))
	step := &bstore.AutomationStep{RunID: runID, RuleID: "r", RuleName: "r", ActionType: "notify", Status: bstore.StepStatusRunning}
	require.NoError(t, store.CreateStep(ctx, step))
	require.NoError(t, store.AppendLogs(ctx, []bstore.AutomationLog{{StepID: step.ID, RunID: runID, Level: "info", Message: "secret log line"}}))
	return step
}

func (f *automationScopeFixture) runStatus(t *testing.T, projectID, runID string) bstore.RunStatus {
	t.Helper()
	runs, err := f.s.AutomationRunStore.ListRuns(t.Context(), projectID, "", 50, 0)
	require.NoError(t, err)
	for _, r := range runs {
		if r.ID == runID {
			return r.Status
		}
	}
	t.Fatalf("run %s not in project %s", runID, projectID)
	return ""
}

// TestAutomation_RulesAndRunsOutsideTheRouteProject: rule and run routes
// answer only for a rule or run of the project the path names, so an owner of
// another workspace addressing an id through their own project gets a 404 and
// changes nothing.
func TestAutomation_RulesAndRunsOutsideTheRouteProject(t *testing.T) {
	f := newAutomationScopeFixture(t)
	s := f.s
	f.rule(t, "proj-a", "rule-a", false)
	step := f.run(t, "proj-a", "run-a")
	base := "/api/v1/other/proj-b/automations/"
	ruleBody := `{"name":"Renamed","trigger":"connector.push.completed","actions":[{"type":"notify"}],"enabled":false}`

	for _, tc := range []struct{ name, method, path, body string }{
		{"update rule", http.MethodPut, "rule-a", ruleBody},
		{"toggle rule", http.MethodPatch, "rule-a/toggle", `{"enabled":false}`},
		{"delete rule", http.MethodDelete, "rule-a", ""},
		{"get run", http.MethodGet, "runs/run-a", ""},
		{"list steps", http.MethodGet, "runs/run-a/steps", ""},
		{"list logs", http.MethodGet, "runs/run-a/steps/" + step.ID + "/logs", ""},
		{"cancel run", http.MethodPost, "runs/run-a/cancel", ""},
		{"stream run", http.MethodGet, "runs/run-a/events", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, body := doWithBody(t, s, tc.method, base+tc.path, f.otherToken, tc.body)
			assert.Equal(t, http.StatusNotFound, code)
			assert.NotContains(t, body, "secret log line")
		})
	}

	got := f.rules(t, "proj-a")["rule-a"]
	assert.Equal(t, "Rule rule-a", got.Name)
	assert.True(t, got.Enabled)
	assert.Equal(t, bstore.RunStatusRunning, f.runStatus(t, "proj-a", "run-a"))
}

// TestAutomation_SameProjectStillWorks: the routes keep answering for a rule
// or run of the project the path names, and a built-in rule cannot be
// changed.
func TestAutomation_SameProjectStillWorks(t *testing.T) {
	f := newAutomationScopeFixture(t)
	s := f.s
	f.rule(t, "proj-a", "rule-a", false)
	f.rule(t, "proj-a", "rule-builtin", true)
	step := f.run(t, "proj-a", "run-a")
	base := "/api/v1/test/proj-a/automations/"

	code, body := doWithBody(t, s, http.MethodGet, base+"runs/run-a", f.ownerToken, "")
	require.Equal(t, http.StatusOK, code, body)
	code, body = doWithBody(t, s, http.MethodGet, base+"runs/run-a/steps", f.ownerToken, "")
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, step.ID)
	code, body = doWithBody(t, s, http.MethodGet, base+"runs/run-a/steps/"+step.ID+"/logs", f.ownerToken, "")
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "secret log line")

	// Toggle names the state it sets and answers with the rule; a request
	// that names none is refused, and repeating one leaves the same state.
	assert.Equal(t, http.StatusBadRequest, do(t, s, http.MethodPatch, base+"rule-a/toggle", f.ownerToken, ""))
	assert.Equal(t, http.StatusBadRequest, do(t, s, http.MethodPatch, base+"rule-a/toggle", f.ownerToken, `{}`))
	assert.True(t, f.rules(t, "proj-a")["rule-a"].Enabled)
	for range 2 {
		code, body = doWithBody(t, s, http.MethodPatch, base+"rule-a/toggle", f.ownerToken, `{"enabled":false}`)
		require.Equal(t, http.StatusOK, code, body)
		assert.Contains(t, body, `"enabled":false`)
		assert.False(t, f.rules(t, "proj-a")["rule-a"].Enabled)
	}
	code, body = doWithBody(t, s, http.MethodPatch, base+"rule-a/toggle", f.ownerToken, `{"enabled":true}`)
	require.Equal(t, http.StatusOK, code, body)
	assert.True(t, f.rules(t, "proj-a")["rule-a"].Enabled)

	code, body = doWithBody(t, s, http.MethodPut, base+"rule-a", f.ownerToken,
		`{"name":"Renamed","trigger":"connector.push.completed","actions":[{"type":"notify"}],"enabled":true}`)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, "Renamed", f.rules(t, "proj-a")["rule-a"].Name)

	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPatch, "rule-builtin/toggle", `{"enabled":false}`},
		{http.MethodPut, "rule-builtin", `{"name":"x","trigger":"connector.push.completed","actions":[{"type":"notify"}]}`},
		{http.MethodDelete, "rule-builtin", ""},
	} {
		assert.Equal(t, http.StatusConflict, do(t, s, tc.method, base+tc.path, f.ownerToken, tc.body), tc.method+" "+tc.path)
	}
	builtin := f.rules(t, "proj-a")["rule-builtin"]
	assert.True(t, builtin.Enabled)
	assert.Equal(t, "Rule rule-builtin", builtin.Name)

	require.Equal(t, http.StatusNoContent, do(t, s, http.MethodDelete, base+"rule-a", f.ownerToken, ""))
	assert.NotContains(t, f.rules(t, "proj-a"), "rule-a")

	code, body = doWithBody(t, s, http.MethodPost, base+"runs/run-a/cancel", f.ownerToken, "")
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, bstore.RunStatusCancelled, f.runStatus(t, "proj-a", "run-a"))
}

// TestTasks_OutsideTheWorkspace: task routes answer only for a task of the
// workspace the path names, and a task is created only in a project of that
// workspace.
func TestTasks_OutsideTheWorkspace(t *testing.T) {
	f := newAutomationScopeFixture(t)
	s := f.s
	ctx := t.Context()
	task := &bstore.Task{WorkspaceID: "test-ws", ProjectID: "proj-a", Type: bstore.TaskSourceReview, Title: "Private title", CreatedBy: "test-user"}
	require.NoError(t, s.TaskStore.Create(ctx, task))
	base := "/api/v1/other/tasks/"

	for _, tc := range []struct{ name, method, path, body string }{
		{"get", http.MethodGet, task.ID, ""},
		{"update", http.MethodPatch, task.ID, `{"title":"Changed"}`},
		{"assign", http.MethodPost, task.ID + "/assign", `{"assignee_id":"other-user"}`},
		{"complete", http.MethodPost, task.ID + "/complete", ""},
		{"cancel", http.MethodPost, task.ID + "/cancel", ""},
		{"delete", http.MethodDelete, task.ID, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, body := doWithBody(t, s, tc.method, base+tc.path, f.otherToken, tc.body)
			assert.Equal(t, http.StatusNotFound, code)
			assert.NotContains(t, body, "Private title")
		})
	}

	t.Run("create in another workspace's project", func(t *testing.T) {
		code := do(t, s, http.MethodPost, "/api/v1/other/tasks", f.otherToken,
			`{"project_id":"proj-a","type":"source_review","title":"Planted"}`)
		assert.Equal(t, http.StatusForbidden, code)
	})

	res, err := s.TaskStore.List(ctx, bstore.TaskQuery{WorkspaceID: "test-ws"})
	require.NoError(t, err)
	require.Len(t, res.Tasks, 1)
	got := res.Tasks[0]
	assert.Equal(t, "Private title", got.Title)
	assert.Equal(t, bstore.TaskStatusOpen, got.Status)
	assert.Empty(t, got.AssigneeID)
	planted, err := s.TaskStore.List(ctx, bstore.TaskQuery{WorkspaceID: "other-ws"})
	require.NoError(t, err)
	assert.Empty(t, planted.Tasks)
}

// TestTasks_SameWorkspaceStillWorks: the task routes keep answering for a
// task of the workspace the path names.
func TestTasks_SameWorkspaceStillWorks(t *testing.T) {
	f := newAutomationScopeFixture(t)
	s := f.s
	base := "/api/v1/test/tasks"

	code, body := doWithBody(t, s, http.MethodPost, base, f.ownerToken, `{"project_id":"proj-a","type":"review","title":"Mine"}`)
	require.Equal(t, http.StatusCreated, code, body)
	res, err := s.TaskStore.List(t.Context(), bstore.TaskQuery{WorkspaceID: "test-ws"})
	require.NoError(t, err)
	require.Len(t, res.Tasks, 1)
	id := res.Tasks[0].ID

	code, body = doWithBody(t, s, http.MethodGet, base+"/"+id, f.ownerToken, "")
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "Mine")
	require.Equal(t, http.StatusOK, do(t, s, http.MethodPatch, base+"/"+id, f.ownerToken, `{"title":"Renamed"}`))
	require.Equal(t, http.StatusOK, do(t, s, http.MethodPost, base+"/"+id+"/assign", f.ownerToken, `{"assignee_id":"test-user"}`))
	require.Equal(t, http.StatusOK, do(t, s, http.MethodPost, base+"/"+id+"/complete", f.ownerToken, ""))

	res, err = s.TaskStore.List(t.Context(), bstore.TaskQuery{WorkspaceID: "test-ws"})
	require.NoError(t, err)
	require.Len(t, res.Tasks, 1)
	got := res.Tasks[0]
	assert.Equal(t, "Renamed", got.Title)
	assert.Equal(t, "test-user", got.AssigneeID)
	assert.Equal(t, bstore.TaskStatusCompleted, got.Status)

	require.Equal(t, http.StatusNoContent, do(t, s, http.MethodDelete, base+"/"+id, f.ownerToken, ""))
	res, err = s.TaskStore.List(t.Context(), bstore.TaskQuery{WorkspaceID: "test-ws"})
	require.NoError(t, err)
	assert.Empty(t, res.Tasks)
}

// TestTasks_TranslatorWorksOnTheirOwnTask: a member who may view the project
// reads tasks and updates or completes one assigned to them; creating,
// assigning, cancelling, deleting and changing someone else's task need the
// permission to manage who does the work.
func TestTasks_TranslatorWorksOnTheirOwnTask(t *testing.T) {
	f := newAutomationScopeFixture(t)
	s := f.s
	ctx := t.Context()
	require.NoError(t, s.AuthStore.SeedDefaultRoleTemplates(ctx, "test-ws"))
	translatorID := addProjectMember(t, s, "test-ws", "proj-a", "translator", nil)
	translator, err := platauth.GenerateToken(&platauth.User{ID: translatorID, Email: translatorID + "@test.com"}, "test-secret", time.Hour)
	require.NoError(t, err)
	mine := &bstore.Task{WorkspaceID: "test-ws", ProjectID: "proj-a", Type: bstore.TaskTranslate, Title: "Mine", AssigneeID: translatorID, CreatedBy: "test-user"}
	theirs := &bstore.Task{WorkspaceID: "test-ws", ProjectID: "proj-a", Type: bstore.TaskTranslate, Title: "Theirs", AssigneeID: "test-user", CreatedBy: "test-user"}
	open := &bstore.Task{WorkspaceID: "test-ws", ProjectID: "proj-a", Type: bstore.TaskTranslate, Title: "Open", CreatedBy: "test-user"}
	for _, task := range []*bstore.Task{mine, theirs, open} {
		require.NoError(t, s.TaskStore.Create(ctx, task))
	}
	base := "/api/v1/test/tasks"
	status := func(id string) bstore.TaskStatus {
		res, err := s.TaskStore.List(ctx, bstore.TaskQuery{WorkspaceID: "test-ws"})
		require.NoError(t, err)
		for _, task := range res.Tasks {
			if task.ID == id {
				return task.Status
			}
		}
		t.Fatalf("task %s not found", id)
		return ""
	}

	assert.Equal(t, http.StatusOK, do(t, s, http.MethodGet, base+"/"+theirs.ID, translator, ""), "reading a task needs only view")

	for _, tc := range []struct{ name, method, path, body string }{
		{"create", http.MethodPost, base, `{"project_id":"proj-a","type":"translate","title":"New"}`},
		{"assign", http.MethodPost, base + "/" + open.ID + "/assign", `{"assignee_id":"` + translatorID + `"}`},
		{"cancel own", http.MethodPost, base + "/" + mine.ID + "/cancel", ""},
		{"delete own", http.MethodDelete, base + "/" + mine.ID, ""},
		{"update someone else's", http.MethodPatch, base + "/" + theirs.ID, `{"title":"Changed"}`},
		{"reassign own", http.MethodPatch, base + "/" + mine.ID, `{"assignee_id":"test-user"}`},
		{"complete someone else's", http.MethodPost, base + "/" + theirs.ID + "/complete", ""},
		{"complete an unassigned one", http.MethodPost, base + "/" + open.ID + "/complete", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, http.StatusForbidden, do(t, s, tc.method, tc.path, translator, tc.body))
		})
	}
	assert.Equal(t, bstore.TaskStatusOpen, status(theirs.ID))
	assert.Equal(t, bstore.TaskStatusOpen, status(open.ID))

	require.Equal(t, http.StatusOK, do(t, s, http.MethodPatch, base+"/"+mine.ID, translator, `{"title":"Mine, renamed"}`))
	require.Equal(t, http.StatusOK, do(t, s, http.MethodPost, base+"/"+mine.ID+"/complete", translator, ""))
	assert.Equal(t, bstore.TaskStatusCompleted, status(mine.ID))
}

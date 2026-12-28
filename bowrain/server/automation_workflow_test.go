package server

import (
	"strings"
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

// newWorkflowTestServer creates a server with auth, event bus, task store,
// and a project with members assigned to specific locales.
func newWorkflowTestServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-workflow"
	srv := shutdownOnCleanup(t, NewServer(cfg))
	initTestStores(t, srv)

	ctx := t.Context()

	// Create event bus + task store.
	bus := event.NewChannelEventBus()
	t.Cleanup(func() { bus.Close() })
	// The server subscribed its consumers to the bus it was built with, and
	// shutdown closes only the bus it holds, so close that one before replacing it.
	srv.EventBus.Close()
	srv.EventBus = bus

	pgStore := srv.ContentStore.(*bstore.PostgresStore)
	srv.TaskStore = bstore.NewTaskStore(pgStore.SQLDB())

	// Create user and workspace.
	user := &platauth.User{ID: "admin-1", Email: "admin@test.com", Name: "Admin"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, user))

	ws := &platauth.Workspace{ID: "ws-1", Name: "Test WS", Slug: "test-ws"}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, ws))
	require.NoError(t, srv.AuthStore.AddMember(ctx, ws.ID, user.ID, platauth.RoleOwner))
	require.NoError(t, srv.AuthStore.SeedDefaultRoleTemplates(ctx, ws.ID))

	token, err := platauth.GenerateToken(user, cfg.JWTSecret, 1*time.Hour)
	require.NoError(t, err)

	return srv, token, ws.ID
}

// createWorkflowProject creates a project with workflow_enabled and target languages.
func createWorkflowProject(t *testing.T, srv *Server, wsID string, props map[string]string) string {
	t.Helper()
	ctx := t.Context()

	proj := &platstore.Project{
		Name:                  "Workflow Test",
		WorkspaceID:           wsID,
		DefaultSourceLanguage: "en",
		TargetLanguages:       []model.LocaleID{"fr-FR", "de-DE"},
		Properties:            props,
	}
	require.NoError(t, srv.ContentStore.CreateProject(ctx, proj))
	return proj.ID
}

// addProjectMember adds a user as a project member with a given role and languages.
func addProjectMember(t *testing.T, srv *Server, wsID, projectID, roleName string, languages []string) string {
	t.Helper()
	return addProjectMemberAt(t, srv, wsID, projectID, roleName, languages, nil)
}

// addProjectMemberAt is addProjectMember with a region: the member governs only
// the part of the context space their coordinates name. A nil filter is the
// whole space, which is what addProjectMember grants.
func addProjectMemberAt(t *testing.T, srv *Server, wsID, projectID, roleName string, languages []string, coords platauth.CoordinateFilter) string {
	t.Helper()
	ctx := t.Context()

	// Create user.
	langSuffix := "all"
	if len(languages) > 0 {
		langSuffix = languages[0]
	}
	userID := "user-" + roleName + "-" + langSuffix
	if s := coords.String(); s != "" {
		userID += "-" + strings.NewReplacer("=", "-", ",", "-").Replace(s)
	}
	user := &platauth.User{ID: userID, Email: userID + "@test.com", Name: roleName}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, user))
	require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, userID, platauth.RoleMember))

	// Find role template.
	templates, err := srv.AuthStore.ListRoleTemplates(ctx, wsID)
	require.NoError(t, err)
	var roleID string
	for _, rt := range templates {
		if rt.Name == roleName {
			roleID = rt.ID
			break
		}
	}
	require.NotEmpty(t, roleID, "role template %q not found", roleName)

	pm := &platauth.ProjectMembership{
		ProjectID:   projectID,
		UserID:      userID,
		RoleID:      roleID,
		WorkspaceID: wsID,
		Languages:   languages,
		Coordinates: coords,
	}
	require.NoError(t, srv.AuthStore.AddProjectMember(ctx, pm))
	return userID
}

func TestCreateReviewTasks_FanOutPerLocale(t *testing.T) {
	srv, _, wsID := newWorkflowTestServer(t)

	projID := createWorkflowProject(t, srv, wsID, map[string]string{
		"workflow_enabled": "true",
	})
	textWaiting(t, srv, projID, "main", "fr-FR", "de-DE")

	frUser := addProjectMember(t, srv, wsID, projID, "reviewer", []string{"fr-FR"})
	deUser := addProjectMember(t, srv, wsID, projID, "reviewer", []string{"de-DE"})

	// Execute the action.
	action := event.AutomationAction{
		Type:   "create_review_tasks",
		Config: map[string]string{"mode": "review"},
	}
	ev := platev.Event{
		ProjectID: projID,
		Data: map[string]string{
			"push_id": "push-test",
			"items":   "en.json",
		},
	}
	srv.createReviewTasks(t.Context(), action, ev, "")

	// Verify tasks were created.
	ctx := t.Context()
	res, err := srv.TaskStore.List(ctx, bstore.TaskQuery{
		WorkspaceID: wsID,
		ProjectID:   projID,
	})
	require.NoError(t, err)
	tasks := res.Tasks
	require.Len(t, tasks, 2, "expected one task per locale")

	// Check locale assignment.
	localeAssignees := map[string]string{}
	for _, task := range tasks {
		assert.Equal(t, bstore.TaskReview, task.Type)
		assert.Equal(t, bstore.TaskStatusOpen, task.Status)
		assert.Equal(t, "push-test", task.Data["push_id"])
		localeAssignees[task.Data["locale"]] = task.AssigneeID
	}
	assert.Equal(t, frUser, localeAssignees["fr-FR"])
	assert.Equal(t, deUser, localeAssignees["de-DE"])
}

func TestCreateReviewTasks_TranslateMode(t *testing.T) {
	srv, _, wsID := newWorkflowTestServer(t)

	projID := createWorkflowProject(t, srv, wsID, map[string]string{
		"workflow_enabled": "true",
	})
	textWaiting(t, srv, projID, "main")
	addProjectMember(t, srv, wsID, projID, "translator", []string{"fr-FR"})

	action := event.AutomationAction{
		Type:   "create_review_tasks",
		Config: map[string]string{"mode": "translate"},
	}
	ev := platev.Event{
		ProjectID: projID,
		Data:      map[string]string{"push_id": "p1", "items": "en.json"},
	}
	srv.createReviewTasks(t.Context(), action, ev, "")

	res, err := srv.TaskStore.List(t.Context(), bstore.TaskQuery{
		WorkspaceID: wsID,
		ProjectID:   projID,
	})
	require.NoError(t, err)

	// fr-FR gets a translate task (translator has PermTranslate).
	// de-DE gets an unassigned task (no member).
	frTasks := filterTasksByLocale(res.Tasks, "fr-FR")
	require.Len(t, frTasks, 1)
	assert.Equal(t, bstore.TaskTranslate, frTasks[0].Type)
	assert.NotEmpty(t, frTasks[0].AssigneeID)

	deTasks := filterTasksByLocale(res.Tasks, "de-DE")
	require.Len(t, deTasks, 1)
	assert.Empty(t, deTasks[0].AssigneeID, "de-DE should be unassigned")
}

// TestCreateReviewTasks_DefaultOnWhenPropertyMissing locks the governed-review
// default: a project that never touched workflow_enabled still fans out review
// tasks. Only an explicit "false" opts out. It also pins the owner-fallback: a
// locale with no covering project member routes to the workspace owner (admin-1)
// rather than an unassigned task nobody sees.
func TestCreateReviewTasks_DefaultOnWhenPropertyMissing(t *testing.T) {
	srv, _, wsID := newWorkflowTestServer(t)

	projID := createWorkflowProject(t, srv, wsID, nil) // no workflow_enabled property
	textWaiting(t, srv, projID, "main", "fr-FR", "de-DE")
	frUser := addProjectMember(t, srv, wsID, projID, "reviewer", []string{"fr-FR"})

	action := event.AutomationAction{Type: "create_review_tasks"}
	ev := platev.Event{
		ProjectID: projID,
		Data:      map[string]string{"push_id": "p1", "items": "en.json"},
	}
	srv.createReviewTasks(t.Context(), action, ev, "")

	res, err := srv.TaskStore.List(t.Context(), bstore.TaskQuery{
		WorkspaceID: wsID,
		ProjectID:   projID,
	})
	require.NoError(t, err)
	require.Len(t, res.Tasks, 2, "missing property means review is enabled (one task per locale)")

	localeAssignees := map[string]string{}
	for _, task := range res.Tasks {
		localeAssignees[task.Data["locale"]] = task.AssigneeID
	}
	assert.Equal(t, frUser, localeAssignees["fr-FR"])
	assert.Equal(t, "admin-1", localeAssignees["de-DE"],
		"de-DE has no covering project member and falls back to the workspace owner")
}

// The review work of a project without members of its own reaches a person, the
// workspace's owner.
func TestCreateReviewTasks_NoMembersReachesOwner(t *testing.T) {
	srv, _, wsID := newWorkflowTestServer(t)

	projID := createWorkflowProject(t, srv, wsID, map[string]string{"workflow_enabled": "true"})
	textWaiting(t, srv, projID, "main", "fr-FR", "de-DE")
	// Deliberately add no project members.

	srv.createReviewTasks(t.Context(),
		event.AutomationAction{Type: "create_review_tasks", Config: map[string]string{"mode": "review"}},
		platev.Event{ProjectID: projID, Data: map[string]string{"push_id": "p1", "items": "en.json"}}, "")

	res, err := srv.TaskStore.List(t.Context(), bstore.TaskQuery{
		WorkspaceID: wsID, ProjectID: projID, Type: "review",
	})
	require.NoError(t, err)
	require.Len(t, res.Tasks, 2, "fr-FR and de-DE each get a review task")
	for _, task := range res.Tasks {
		assert.Equal(t, "admin-1", task.AssigneeID,
			"with no project members, review must reach the workspace owner")
	}

	assert.Equal(t, 2, openReviews(t, srv, wsID, projID))
}

func TestCreateReviewTasks_SkipsWhenExplicitlyDisabled(t *testing.T) {
	srv, _, wsID := newWorkflowTestServer(t)

	projID := createWorkflowProject(t, srv, wsID, map[string]string{
		"workflow_enabled": "false",
	})
	addProjectMember(t, srv, wsID, projID, "reviewer", []string{"fr-FR"})

	action := event.AutomationAction{Type: "create_review_tasks"}
	ev := platev.Event{
		ProjectID: projID,
		Data:      map[string]string{"push_id": "p1", "items": "en.json"},
	}
	srv.createReviewTasks(t.Context(), action, ev, "")

	res, err := srv.TaskStore.List(t.Context(), bstore.TaskQuery{
		WorkspaceID: wsID,
		ProjectID:   projID,
	})
	require.NoError(t, err)
	assert.Empty(t, res.Tasks, "no tasks when the project explicitly opted out")
}

func TestCreateSourceReviewTask(t *testing.T) {
	srv, _, wsID := newWorkflowTestServer(t)

	projID := createWorkflowProject(t, srv, wsID, map[string]string{
		"workflow_enabled": "true",
	})
	addProjectMember(t, srv, wsID, projID, "developer", []string{})

	ev := platev.Event{
		ProjectID: projID,
		Data: map[string]string{
			"push_id":        "push-src",
			"items":          "en.json",
			"workspace_slug": "test-ws",
		},
	}
	srv.createSourceReviewTask(t.Context(), ev, "")

	res, err := srv.TaskStore.List(t.Context(), bstore.TaskQuery{
		WorkspaceID: wsID,
		ProjectID:   projID,
	})
	require.NoError(t, err)
	require.Len(t, res.Tasks, 1)

	task := res.Tasks[0]
	assert.Equal(t, bstore.TaskSourceReview, task.Type)
	assert.Equal(t, "admin-1", task.AssigneeID, "the first member who may edit the source")
	assert.Equal(t, "push-src", task.Data["push_id"])
}

// TestCompletionReviewTasks_ReviewGateSemantics exercises the convergence
// counterpart of the review gate: a stream's drafts (work.drafted) fan out
// per-locale review tasks unless the project explicitly opted out via
// workflow_enabled=false (missing/empty and "true" both mean enabled).
func TestCompletionReviewTasks_ReviewGateSemantics(t *testing.T) {
	tests := []struct {
		name      string
		props     map[string]string
		wantTasks int
	}{
		{name: "missing property creates tasks", props: nil, wantTasks: 2},
		{name: "explicit true creates tasks", props: map[string]string{"workflow_enabled": "true"}, wantTasks: 2},
		{name: "explicit false creates none", props: map[string]string{"workflow_enabled": "false"}, wantTasks: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, _, wsID := newWorkflowTestServer(t)
			projID := createWorkflowProject(t, srv, wsID, tt.props)
			textWaiting(t, srv, projID, "main", "fr-FR", "de-DE")
			addProjectMember(t, srv, wsID, projID, "reviewer", []string{"fr-FR"})

			srv.convergence = newConvergenceOrchestrator(srv)
			require.NoError(t, srv.handleConvergenceReviewTasks(platev.Event{
				Type: platev.EventWorkDrafted, ProjectID: projID,
				Data: map[string]string{"stream": "main", "items": "a.json,b.json"},
			}))

			res, err := srv.TaskStore.List(t.Context(), bstore.TaskQuery{
				WorkspaceID: wsID,
				ProjectID:   projID,
			})
			require.NoError(t, err)
			require.Len(t, res.Tasks, tt.wantTasks)
			for _, task := range res.Tasks {
				assert.Equal(t, bstore.TaskReview, task.Type)
				assert.Equal(t, "a.json,b.json", task.Data["items"], "completion tasks point back at the drafted items")
			}
		})
	}
}

// TestCreateSourceReviewTask_GateSemantics covers the source-review gate under
// the same opt-out semantics: only an explicit workflow_enabled=false skips it.
func TestCreateSourceReviewTask_GateSemantics(t *testing.T) {
	tests := []struct {
		name      string
		props     map[string]string
		wantTasks int
	}{
		{name: "missing property creates task", props: nil, wantTasks: 1},
		{name: "explicit false creates none", props: map[string]string{"workflow_enabled": "false"}, wantTasks: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, _, wsID := newWorkflowTestServer(t)
			projID := createWorkflowProject(t, srv, wsID, tt.props)

			ev := platev.Event{
				ProjectID: projID,
				Data:      map[string]string{"push_id": "push-src", "items": "en.json"},
			}
			srv.createSourceReviewTask(t.Context(), ev, "")

			res, err := srv.TaskStore.List(t.Context(), bstore.TaskQuery{
				WorkspaceID: wsID,
				ProjectID:   projID,
			})
			require.NoError(t, err)
			assert.Len(t, res.Tasks, tt.wantTasks)
		})
	}
}

func TestFindMembersForLocale(t *testing.T) {
	srv, _, wsID := newWorkflowTestServer(t)
	ctx := t.Context()

	projID := createWorkflowProject(t, srv, wsID, map[string]string{
		"workflow_enabled": "true",
	})

	frReviewer := addProjectMember(t, srv, wsID, projID, "reviewer", []string{"fr-FR"})
	addProjectMember(t, srv, wsID, projID, "translator", []string{"de-DE"})
	allLangsReviewer := addProjectMember(t, srv, wsID, projID, "reviewer", []string{}) // all languages

	members, err := srv.AuthStore.ListProjectMembers(ctx, projID)
	require.NoError(t, err)

	// Review mode: find reviewers for fr-FR.
	result, _ := srv.findMembersForLocale(ctx, members, "fr-FR", "review", nil)
	userIDs := extractUserIDs(result)
	assert.Contains(t, userIDs, frReviewer)
	assert.Contains(t, userIDs, allLangsReviewer)
	assert.Len(t, result, 2)

	// Translate mode: find translators for de-DE.
	// de-DE translator + all-langs reviewer (reviewer role has PermTranslate too).
	result, _ = srv.findMembersForLocale(ctx, members, "de-DE", "translate", nil)
	assert.Len(t, result, 2)

	// Review mode for ja-JP: only all-langs reviewer matches.
	result, _ = srv.findMembersForLocale(ctx, members, "ja-JP", "review", nil)
	userIDs = extractUserIDs(result)
	assert.Contains(t, userIDs, allLangsReviewer)
	assert.Len(t, result, 1)
}

func TestFindMembersForLocaleNarrowsByRegion(t *testing.T) {
	srv, _, wsID := newWorkflowTestServer(t)
	ctx := t.Context()

	projID := createWorkflowProject(t, srv, wsID, map[string]string{
		"workflow_enabled": "true",
	})

	acme := addProjectMemberAt(t, srv, wsID, projID, "reviewer", []string{"fr-FR"},
		platauth.CoordinateFilter{"brand": "acme"})
	other := addProjectMemberAt(t, srv, wsID, projID, "reviewer", []string{"fr-FR"},
		platauth.CoordinateFilter{"brand": "other"})
	everywhere := addProjectMember(t, srv, wsID, projID, "reviewer", []string{"fr-FR"})

	members, err := srv.AuthStore.ListProjectMembers(ctx, projID)
	require.NoError(t, err)
	chosen := func(points []map[string]string) []string {
		found, everyPart := srv.findMembersForLocale(ctx, members, "fr-FR", "review", points)
		assert.True(t, everyPart)
		return extractUserIDs(found)
	}

	t.Run("a push into one brand reaches that brand's people", func(t *testing.T) {
		points := []map[string]string{{"brand": "acme", "channel": "support"}}
		userIDs := chosen(points)
		assert.Contains(t, userIDs, acme)
		assert.Contains(t, userIDs, everywhere, "an unbounded member receives everything")
		assert.NotContains(t, userIDs, other)
	})

	t.Run("a push touching both reaches both", func(t *testing.T) {
		points := []map[string]string{{"brand": "acme"}, {"brand": "other"}}
		userIDs := chosen(points)
		assert.Contains(t, userIDs, acme)
		assert.Contains(t, userIDs, other)
		assert.Contains(t, userIDs, everywhere)
	})

	t.Run("silence about the region widens rather than narrows", func(t *testing.T) {
		// A push whose collections did not resolve tells us nothing about where
		// its content sits. Routing to nobody would lose the work silently.
		userIDs := chosen(nil)
		assert.Contains(t, userIDs, acme)
		assert.Contains(t, userIDs, other)
		assert.Contains(t, userIDs, everywhere)
	})

	t.Run("the default point is a real place", func(t *testing.T) {
		// Content that declared no coordinates sits at the project's default
		// point, outside the reach of an editor of acme and inside the reach of
		// a member without a limit.
		points := []map[string]string{{}}
		userIDs := chosen(points)
		assert.Equal(t, []string{everywhere}, userIDs)
	})
}

// pushedAt stores a document in a collection at a point, as a push does.
func pushedAt(t *testing.T, srv *Server, projID, item string, at platauth.CoordinateFilter) {
	t.Helper()
	ctx := t.Context()
	col := &platstore.Collection{ProjectID: projID, Name: "at " + at.String(), Context: at}
	require.NoError(t, srv.ContentStore.CreateCollection(ctx, col))
	require.NoError(t, srv.ContentStore.StoreItem(ctx, projID, "main",
		&platstore.Item{Name: item, Format: "json", ItemType: "file", CollectionID: col.ID}))
	require.Equal(t, []map[string]string{at}, srv.pushPoints(ctx, projID, item))
}

// A review task of a push goes to the people who review and are no editors, then
// to the editors whose reach covers the push, then to the workspace owners. The
// order is the same for an editor of a part and for one without a limit.
func TestCreateReviewTasks_EditorsComeAfterReviewers(t *testing.T) {
	const owner = "admin-1"
	acme := platauth.CoordinateFilter{"brand": "acme"}
	other := platauth.CoordinateFilter{"brand": "other"}
	type member struct {
		role      string
		languages []string
		at        platauth.CoordinateFilter
	}
	tests := []struct {
		name    string
		members []member
		want    []string
	}{
		// 1. Somebody who is no editor can do it.
		{"a reviewer before an editor of the brand", []member{{"reviewer", nil, nil}, {"editor", nil, acme}},
			[]string{"user-reviewer-all"}},
		{"a reviewer of the brand before its editor", []member{{"reviewer", nil, acme}, {"editor", nil, acme}},
			[]string{"user-reviewer-all-brand-acme"}},
		{"a reviewer before an editor without a limit", []member{{"reviewer", nil, nil}, {"editor", nil, nil}},
			[]string{"user-reviewer-all"}},
		{"a reviewer before a project admin", []member{{"reviewer", nil, nil}, {"project-admin", nil, nil}},
			[]string{"user-reviewer-all"}},

		// 2. Only editors can do it.
		{"the editor of the brand", []member{{"editor", nil, acme}, {"editor", nil, other}},
			[]string{"user-editor-all-brand-acme"}},
		{"an editor without a limit", []member{{"editor", nil, nil}, {"editor", nil, other}},
			[]string{"user-editor-all"}},
		{"both kinds of editor", []member{{"editor", nil, acme}, {"project-admin", nil, nil}},
			[]string{"user-editor-all-brand-acme", "user-project-admin-all"}},
		{"an editor where the reviewer reads another language", []member{{"reviewer", []string{"de-DE"}, nil}, {"editor", nil, acme}},
			[]string{"user-editor-all-brand-acme"}},
		{"an editor where the reviewer has another brand", []member{{"reviewer", nil, other}, {"editor", nil, acme}},
			[]string{"user-editor-all-brand-acme"}},
		{"an editor where the other member cannot review", []member{{"translator", nil, nil}, {"editor", nil, acme}},
			[]string{"user-editor-all-brand-acme"}},

		// 3. No member of the project can do it.
		{"the owner of a project without members", nil, []string{owner}},
		{"the owner where the editor has another brand", []member{{"editor", nil, other}}, []string{owner}},
		{"the owner where the editor without a limit reads another language", []member{{"editor", []string{"de-DE"}, nil}},
			[]string{owner}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, _, wsID := newWorkflowTestServer(t)
			ctx := t.Context()
			projID := createWorkflowProject(t, srv, wsID, map[string]string{"workflow_enabled": "true"})
			textWaiting(t, srv, projID, "main", "fr-FR")
			pushedAt(t, srv, projID, "acme.json", acme)
			for _, m := range tt.members {
				addProjectMemberAt(t, srv, wsID, projID, m.role, m.languages, m.at)
			}

			srv.createReviewTasks(ctx,
				event.AutomationAction{Type: "create_review_tasks", Config: map[string]string{"mode": "review"}},
				platev.Event{ProjectID: projID, Data: map[string]string{"push_id": "p1", "items": "acme.json"}}, "")

			res, err := srv.TaskStore.List(ctx, bstore.TaskQuery{WorkspaceID: wsID, ProjectID: projID, Type: "review"})
			require.NoError(t, err)
			var got []string
			for _, task := range filterTasksByLocale(res.Tasks, "fr-FR") {
				got = append(got, task.AssigneeID)
			}
			assert.ElementsMatch(t, tt.want, got)
		})
	}
}

// A push into two brands gets the people of each: a reviewer of one brand does
// not take the place of the people of the other. Somebody who is chosen for both
// gets one task.
func TestCreateReviewTasks_EachBrandGetsItsPeople(t *testing.T) {
	const owner = "admin-1"
	acme := platauth.CoordinateFilter{"brand": "acme"}
	other := platauth.CoordinateFilter{"brand": "other"}
	type member struct {
		role string
		at   platauth.CoordinateFilter
	}
	tests := []struct {
		name    string
		members []member
		want    []string
	}{
		{"a reviewer of one brand, an editor of the other", []member{{"reviewer", acme}, {"editor", other}},
			[]string{"user-reviewer-all-brand-acme", "user-editor-all-brand-other"}},
		{"a reviewer of one brand, an editor of all of the content", []member{{"reviewer", acme}, {"editor", nil}},
			[]string{"user-reviewer-all-brand-acme", "user-editor-all"}},
		{"a reviewer of one brand, nobody for the other", []member{{"reviewer", acme}},
			[]string{"user-reviewer-all-brand-acme", owner}},
		{"a reviewer of all of the content", []member{{"reviewer", nil}, {"editor", other}},
			[]string{"user-reviewer-all"}},
		{"an editor of all of the content", []member{{"editor", nil}}, []string{"user-editor-all"}},
		{"nobody", nil, []string{owner}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, _, wsID := newWorkflowTestServer(t)
			ctx := t.Context()
			projID := createWorkflowProject(t, srv, wsID, map[string]string{"workflow_enabled": "true"})
			textWaiting(t, srv, projID, "main", "fr-FR")
			pushedAt(t, srv, projID, "acme.json", acme)
			pushedAt(t, srv, projID, "other.json", other)
			for _, m := range tt.members {
				addProjectMemberAt(t, srv, wsID, projID, m.role, nil, m.at)
			}

			srv.createReviewTasks(ctx,
				event.AutomationAction{Type: "create_review_tasks", Config: map[string]string{"mode": "review"}},
				platev.Event{ProjectID: projID, Data: map[string]string{"push_id": "p1", "items": "acme.json,other.json"}}, "")

			res, err := srv.TaskStore.List(ctx, bstore.TaskQuery{WorkspaceID: wsID, ProjectID: projID, Type: "review"})
			require.NoError(t, err)
			var got []string
			for _, task := range filterTasksByLocale(res.Tasks, "fr-FR") {
				got = append(got, task.AssigneeID)
			}
			assert.ElementsMatch(t, tt.want, got)
		})
	}
}

func filterTasksByLocale(tasks []bstore.Task, locale string) []bstore.Task {
	var result []bstore.Task
	for _, t := range tasks {
		if t.Data["locale"] == locale {
			result = append(result, t)
		}
	}
	return result
}

func extractUserIDs(members []*platauth.ProjectMembership) []string {
	ids := make([]string, len(members))
	for i, m := range members {
		ids[i] = m.UserID
	}
	return ids
}

// TestWorkflowEndToEnd tests the full chain:
// EventPushAutomationsCompleted → automation engine → create_review_tasks → tasks created
func TestWorkflowEndToEnd(t *testing.T) {
	srv, _, wsID := newWorkflowTestServer(t)
	ctx := t.Context()

	projID := createWorkflowProject(t, srv, wsID, map[string]string{
		"workflow_enabled": "true",
	})
	textWaiting(t, srv, projID, "main", "fr-FR", "de-DE")
	frUser := addProjectMember(t, srv, wsID, projID, "reviewer", []string{"fr-FR"})
	deUser := addProjectMember(t, srv, wsID, projID, "reviewer", []string{"de-DE"})

	// Wire up the automation engine via RunManager (Bowrain AD-013).
	rm := event.NewAutomationRunManager(nil, srv.executeAutomationAction)
	engine := event.NewAutomationEngine(srv.EventBus, rm.Execute)
	defer engine.Close()

	// Register the built-in rule: push.automations.completed → create_review_tasks
	engine.AddRule(event.AutomationRule{
		Name:      "create-review-tasks",
		EventType: platev.EventPushAutomationsCompleted,
		Actions: []event.AutomationAction{
			{Type: "create_review_tasks", Config: map[string]string{"mode": "review"}},
		},
	})

	// Simulate: push automations completed (normally emitted by PushCompletionTracker).
	srv.EventBus.Publish(platev.Event{
		Type:      platev.EventPushAutomationsCompleted,
		Source:    "push_completion_tracker",
		ProjectID: projID,
		Actor:     "system",
		Data: map[string]string{
			"push_id":            "push-e2e",
			"items":              "en.json",
			"workspace_slug":     "test-ws",
			"translation_status": "all_completed",
			"extraction_status":  "none",
		},
	})

	// Wait for async automation execution.
	require.Eventually(t, func() bool {
		res, err := srv.TaskStore.List(ctx, bstore.TaskQuery{
			WorkspaceID: wsID,
			ProjectID:   projID,
		})
		return err == nil && len(res.Tasks) >= 2
	}, 3*time.Second, 100*time.Millisecond, "tasks should be created by automation")

	// Verify tasks.
	res, err := srv.TaskStore.List(ctx, bstore.TaskQuery{
		WorkspaceID: wsID,
		ProjectID:   projID,
	})
	require.NoError(t, err)

	localeAssignees := map[string]string{}
	for _, task := range res.Tasks {
		assert.Equal(t, bstore.TaskReview, task.Type)
		assert.Equal(t, "push-e2e", task.Data["push_id"])
		localeAssignees[task.Data["locale"]] = task.AssigneeID
	}
	assert.Equal(t, frUser, localeAssignees["fr-FR"])
	assert.Equal(t, deUser, localeAssignees["de-DE"])
}

// An automation rule on a finished push opens a source review task, and no
// review task of a language with it.
func TestWorkflow_ARuleOpensASourceReview(t *testing.T) {
	srv, _, wsID := newWorkflowTestServer(t)
	projID := createWorkflowProject(t, srv, wsID, map[string]string{"workflow_enabled": "true"})
	textWaiting(t, srv, projID, "main", "fr-FR", "de-DE")
	addProjectMember(t, srv, wsID, projID, "reviewer", []string{"fr-FR"})

	engine := event.NewAutomationEngine(srv.EventBus, event.NewAutomationRunManager(nil, srv.executeAutomationAction).Execute)
	defer engine.Close()
	engine.AddRule(event.AutomationRule{
		Name:      "source-review-gate",
		EventType: platev.EventPushAutomationsCompleted,
		Actions:   []event.AutomationAction{{Type: "create_source_review"}},
	})
	srv.EventBus.Publish(platev.Event{
		Type:      platev.EventPushAutomationsCompleted,
		Source:    "push_completion_tracker",
		ProjectID: projID,
		Data:      map[string]string{"push_id": "push-gate", "items": "en.json", "workspace_slug": "test-ws"},
	})

	tasks := func(typ bstore.TaskType) []bstore.Task {
		res, err := srv.TaskStore.List(t.Context(), bstore.TaskQuery{WorkspaceID: wsID, ProjectID: projID, Type: string(typ)})
		require.NoError(t, err)
		return res.Tasks
	}
	require.Eventually(t, func() bool { return len(tasks(bstore.TaskSourceReview)) == 1 }, 3*time.Second, 50*time.Millisecond)
	assert.Empty(t, tasks(bstore.TaskReview))
}

// TestWorkflowDeduplication verifies that duplicate tasks are not created.
func TestWorkflowDeduplication(t *testing.T) {
	srv, _, wsID := newWorkflowTestServer(t)
	ctx := t.Context()

	projID := createWorkflowProject(t, srv, wsID, map[string]string{
		"workflow_enabled": "true",
	})
	textWaiting(t, srv, projID, "main", "fr-FR", "de-DE")
	addProjectMember(t, srv, wsID, projID, "reviewer", []string{"fr-FR"})

	action := event.AutomationAction{
		Type:   "create_review_tasks",
		Config: map[string]string{"mode": "review"},
	}
	ev := platev.Event{
		ProjectID: projID,
		Data:      map[string]string{"push_id": "p1", "items": "en.json"},
	}

	// Create tasks twice.
	srv.createReviewTasks(ctx, action, ev, "")
	srv.createReviewTasks(ctx, action, ev, "")

	res, err := srv.TaskStore.List(ctx, bstore.TaskQuery{
		WorkspaceID: wsID,
		ProjectID:   projID,
		Type:        "review",
	})
	require.NoError(t, err)

	// fr-FR should have 1 task (dedup), de-DE should have 1 unassigned task (dedup).
	frTasks := filterTasksByLocale(res.Tasks, "fr-FR")
	assert.Len(t, frTasks, 1, "duplicate fr-FR tasks should be prevented")

	deTasks := filterTasksByLocale(res.Tasks, "de-DE")
	assert.Len(t, deTasks, 1, "duplicate de-DE tasks should be prevented")
}

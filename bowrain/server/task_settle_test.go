package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

const settleDoc = "en.json"

// textWaiting gives a stream of the project a document with one text, with a
// translation that waits for a review in each of the languages.
func textWaiting(t *testing.T, srv *Server, projID, stream string, languages ...model.LocaleID) {
	t.Helper()
	ctx := t.Context()
	b := model.NewBlock("greeting", "Welcome to the harbour.")
	for _, l := range languages {
		b.SetTargetText(l, "A translation into "+string(l)+".")
	}
	require.NoError(t, srv.ContentStore.StoreItem(ctx, projID, stream, &platstore.Item{Name: settleDoc, Format: "json", ItemType: "file"}))
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, projID, stream, settleDoc, []*model.Block{b}))
}

func openTask(t *testing.T, srv *Server, wsID, projID string, task bstore.Task) *bstore.Task {
	t.Helper()
	task.WorkspaceID, task.ProjectID, task.Title, task.CreatedBy = wsID, projID, "A task", "system"
	require.NoError(t, srv.TaskStore.Create(t.Context(), &task))
	return &task
}

func projectOf(t *testing.T, srv *Server, projID string) *platstore.Project {
	t.Helper()
	proj, err := srv.ContentStore.GetProject(t.Context(), projID)
	require.NoError(t, err)
	return proj
}

func isOpen(t *testing.T, srv *Server, wsID, taskID string) bool {
	t.Helper()
	task, err := srv.TaskStore.Get(t.Context(), wsID, taskID)
	require.NoError(t, err)
	return task.Status == bstore.TaskStatusOpen
}

// openReviews counts the open review tasks of a project.
func openReviews(t *testing.T, srv *Server, wsID, projID string) int {
	t.Helper()
	open, err := srv.TaskStore.List(t.Context(), bstore.TaskQuery{
		WorkspaceID: wsID, ProjectID: projID, Type: string(bstore.TaskReview),
		Statuses: []string{string(bstore.TaskStatusOpen)},
	})
	require.NoError(t, err)
	return len(open.Tasks)
}

// A task closes once nothing it was opened for waits, whichever way the work
// ended, and stays open until then. A task about one change waits for that
// change's decision alone.
func TestSettleTasks(t *testing.T) {
	reviewFrench := bstore.Task{Type: bstore.TaskReview, Stream: "main", Data: map[string]string{"locale": "fr-FR"}}
	for name, tt := range map[string]struct {
		task  bstore.Task
		waits func(t *testing.T, srv *Server, projID string)
		ends  func(t *testing.T, srv *Server, projID string)
	}{
		"the last review of a language": {
			task:  reviewFrench,
			waits: func(t *testing.T, srv *Server, projID string) { textWaiting(t, srv, projID, "main", "fr-FR", "de-DE") },
			ends: func(t *testing.T, srv *Server, projID string) {
				rows, err := srv.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: projID, Stream: "main"})
				require.NoError(t, err)
				require.Len(t, rows, 1)
				rows[0].Block.SetEditionStatus(model.EditionKey{Locale: "fr-FR"}, model.Status(model.TargetStatusEstablished))
				require.NoError(t, srv.ContentStore.StoreBlocksForItem(t.Context(), projID, "main", settleDoc, []*model.Block{rows[0].Block}))
			},
		},
		"a language the project no longer has": {
			task:  reviewFrench,
			waits: func(t *testing.T, srv *Server, projID string) { textWaiting(t, srv, projID, "main", "fr-FR") },
			ends: func(t *testing.T, srv *Server, projID string) {
				proj := projectOf(t, srv, projID)
				proj.TargetLanguages = []model.LocaleID{"de-DE"}
				require.NoError(t, srv.ContentStore.UpdateProject(t.Context(), proj))
			},
		},
		"a stream that is gone": {
			task: bstore.Task{Type: bstore.TaskReview, Stream: "spring", Data: map[string]string{"locale": "fr-FR"}},
			waits: func(t *testing.T, srv *Server, projID string) {
				require.NoError(t, srv.ContentStore.(*bstore.PostgresStore).CreateStream(t.Context(), &platstore.Stream{ProjectID: projID, Name: "spring", Parent: "main"}))
				textWaiting(t, srv, projID, "spring", "fr-FR")
			},
			ends: func(t *testing.T, srv *Server, projID string) {
				require.NoError(t, srv.ContentStore.DeleteStream(t.Context(), projID, "spring"))
			},
		},
		"the last text to translate": {
			task:  bstore.Task{Type: bstore.TaskTranslate, Stream: "main", Data: map[string]string{"locale": "fr-FR"}},
			waits: func(t *testing.T, srv *Server, projID string) { textWaiting(t, srv, projID, "main", "de-DE") },
			ends: func(t *testing.T, srv *Server, projID string) {
				textWaiting(t, srv, projID, "main", "fr-FR", "de-DE")
				srv.shipInputsChanged(t.Context(), "ws-1", projID, "main")
			},
		},
		"a source text drafting waited for": {
			task: bstore.Task{Type: bstore.TaskSourceReview, Stream: "main"},
			waits: func(t *testing.T, srv *Server, projID string) {
				require.NoError(t, srv.ConvergenceRunStore.HoldWork(t.Context(), projID, "main", "fr-FR", []string{settleDoc}, convergence.StallSourceNotReady))
			},
			ends: func(t *testing.T, srv *Server, projID string) {
				_, err := srv.ContentStore.(*bstore.PostgresStore).SQLDB().ExecContext(t.Context(), `DELETE FROM convergence_work WHERE project_id = $1`, projID)
				require.NoError(t, err)
			},
		},
		"a source text a run has yet to look at": {
			task: bstore.Task{Type: bstore.TaskSourceReview, Stream: "main"},
			waits: func(t *testing.T, srv *Server, projID string) {
				require.NoError(t, srv.ConvergenceRunStore.MarkWork(t.Context(), projID, "main", []bstore.WorkMark{{Item: settleDoc, Kind: bstore.WorkDraft, Source: true}}))
			},
			ends: func(t *testing.T, srv *Server, projID string) {
				_, _, err := srv.ConvergenceRunStore.ReadWork(t.Context(), projID, "main", 10)
				require.NoError(t, err)
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _, wsID := newWorkflowTestServer(t)
			projID := createWorkflowProject(t, srv, wsID, nil)
			tt.waits(t, srv, projID)
			task := openTask(t, srv, wsID, projID, tt.task)
			aChange := openTask(t, srv, wsID, projID, bstore.Task{Type: bstore.TaskReviewTerms, Data: map[string]string{"changeset_id": "cs-1"}})

			srv.settleTasks(t.Context(), projectOf(t, srv, projID), "")
			require.True(t, isOpen(t, srv, wsID, task.ID), "the work still waits")

			tt.ends(t, srv, projID)
			srv.settleTasks(t.Context(), projectOf(t, srv, projID), "")
			closed, err := srv.TaskStore.Get(t.Context(), wsID, task.ID)
			require.NoError(t, err)
			assert.Equal(t, bstore.TaskStatusCompleted, closed.Status)
			assert.Equal(t, "system", closed.CompletedBy)
			assert.True(t, isOpen(t, srv, wsID, aChange.ID), "a change waits for its own decision")
		})
	}
}

// Archiving a project closes every task in it, those about one change too, and
// names who archived it.
func TestSettleTasks_AnArchivedProject(t *testing.T) {
	srv, token, wsID := newWorkflowTestServer(t)
	projID := createWorkflowProject(t, srv, wsID, nil)
	textWaiting(t, srv, projID, "main", "fr-FR")
	tasks := []*bstore.Task{
		openTask(t, srv, wsID, projID, bstore.Task{Type: bstore.TaskReview, Stream: "main", Data: map[string]string{"locale": "fr-FR"}}),
		openTask(t, srv, wsID, projID, bstore.Task{Type: bstore.TaskReviewTerms, Data: map[string]string{"changeset_id": "cs-1"}}),
	}
	other := openTask(t, srv, wsID, createWorkflowProject(t, srv, wsID, nil), bstore.Task{Type: bstore.TaskReviewTerms, Data: map[string]string{"changeset_id": "cs-1"}})

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/test-ws/"+projID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.GetEcho().ServeHTTP(rec, req)
	require.Less(t, rec.Code, 300, rec.Body.String())

	for _, task := range tasks {
		got, err := srv.TaskStore.Get(t.Context(), wsID, task.ID)
		require.NoError(t, err)
		assert.Equal(t, bstore.TaskStatusCompleted, got.Status, task.Type)
		assert.Equal(t, "admin-1", got.CompletedBy)
	}
	assert.True(t, isOpen(t, srv, wsID, other.ID), "another project's tasks stay")
}

// Work can end without a decision on this server. The events that say so close
// its tasks, so the next drafts of the language are announced again.
func TestSettleTasks_FollowsTheEvents(t *testing.T) {
	srv, _, wsID := newWorkflowTestServer(t)
	srv.subscribeTaskSettle()
	projID := createWorkflowProject(t, srv, wsID, nil)
	textWaiting(t, srv, projID, "main", "fr-FR")
	drafted := func() {
		srv.createReviewTasks(t.Context(), event.AutomationAction{}, platev.Event{ProjectID: projID, Data: map[string]string{"stream": "main"}}, "")
	}
	tasks := func(status bstore.TaskStatus) int {
		res, err := srv.TaskStore.List(t.Context(), bstore.TaskQuery{WorkspaceID: wsID, ProjectID: projID, Statuses: []string{string(status)}})
		require.NoError(t, err)
		return len(res.Tasks)
	}
	drafted()
	require.Equal(t, 1, tasks(bstore.TaskStatusOpen))

	for n, typ := range []platev.EventType{
		platev.EventPushCompleted, platev.EventItemsRetired, platev.EventItemDeleted, platev.EventRecipeChanged,
		platev.EventStreamMerged, platev.EventStreamDeleted, platev.EventConvergenceActivitySummarized,
	} {
		require.NoError(t, srv.ContentStore.DeleteItem(t.Context(), projID, "main", settleDoc))
		srv.EventBus.Publish(platev.Event{Type: typ, ProjectID: projID, Data: map[string]string{"stream": "main"}})
		require.Eventually(t, func() bool { return tasks(bstore.TaskStatusOpen) == 0 }, 10*time.Second, 20*time.Millisecond, string(typ))
		textWaiting(t, srv, projID, "main", "fr-FR")
		drafted()
		assert.Equal(t, 1, tasks(bstore.TaskStatusOpen), "the new drafts are announced after %s", typ)
		assert.Equal(t, n+1, tasks(bstore.TaskStatusCompleted))
	}
}

// A task is opened for a language in which something waits, names the stream it
// waits on, and is not opened twice.
func TestCreateReviewTasks_WhereSomethingWaits(t *testing.T) {
	srv, _, wsID := newWorkflowTestServer(t)
	ctx := t.Context()
	projID := createWorkflowProject(t, srv, wsID, nil)
	require.NoError(t, srv.ContentStore.(*bstore.PostgresStore).CreateStream(ctx, &platstore.Stream{ProjectID: projID, Name: "spring", Parent: "main"}))
	textWaiting(t, srv, projID, "main", "fr-FR")
	textWaiting(t, srv, projID, "spring", "fr-FR", "de-DE")

	for range 2 {
		for _, stream := range []string{"", "spring"} {
			srv.createReviewTasks(ctx, event.AutomationAction{}, platev.Event{ProjectID: projID, Data: map[string]string{"stream": stream}}, "")
		}
	}
	res, err := srv.TaskStore.List(ctx, bstore.TaskQuery{WorkspaceID: wsID, ProjectID: projID})
	require.NoError(t, err)
	var got []string
	for _, task := range res.Tasks {
		got = append(got, task.Stream+"/"+task.Data["locale"])
	}
	assert.ElementsMatch(t, []string{"main/fr-FR", "spring/fr-FR", "spring/de-DE"}, got)
}

// While a stream's source waits its editors are told once. Another stream, and
// a proposal for the source, have tasks of their own.
func TestCreateSourceReviewTask_OncePerStream(t *testing.T) {
	srv, _, wsID := newWorkflowTestServer(t)
	projID := createWorkflowProject(t, srv, wsID, nil)
	openTask(t, srv, wsID, projID, bstore.Task{Type: bstore.TaskSourceReview, Stream: "main", Data: map[string]string{"proposal_id": "p-1"}})
	held := func(stream string) int {
		srv.createSourceReviewTask(t.Context(), platev.Event{ProjectID: projID, Data: map[string]string{"stream": stream}}, "")
		res, err := srv.TaskStore.List(t.Context(), bstore.TaskQuery{WorkspaceID: wsID, ProjectID: projID, Type: string(bstore.TaskSourceReview)})
		require.NoError(t, err)
		return len(res.Tasks)
	}
	assert.Equal(t, 2, held("main"))
	assert.Equal(t, 2, held("main"), "main's source still waits")
	assert.Equal(t, 3, held("spring"))
}

// Drafting that waits for a document's source starts again when the source is
// reworded or approved here, also while the text has no translation yet. A
// change to a translation leaves it waiting.
func TestHeldSource_IsWorkAgainAfterAChangeHere(t *testing.T) {
	for name, tt := range map[string]struct {
		op    func(ref change.Ref, rev string) change.Op
		waits bool
	}{
		"reworded": {op: func(ref change.Ref, rev string) change.Op { return setText(ref, rev, "A clearer sentence.") }},
		"approved": {op: func(ref change.Ref, rev string) change.Op { return decide(ref, rev, change.OutcomeEstablish) }},
		"translated": {waits: true, op: func(ref change.Ref, _ string) change.Op {
			ref.Edition = model.EditionKey{Locale: "fr"}
			return setText(ref, model.AbsentRevision, "Une phrase.")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s, wsID, _ := newRecheckHarness(t)
			ctx := t.Context()
			proj := &platstore.Project{
				Name: "Held", WorkspaceID: wsID, DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
				Properties: map[string]string{"translate_after": "established"},
			}
			require.NoError(t, s.ContentStore.CreateProject(ctx, proj))
			textWaiting(t, s, proj.ID, "main")
			require.NoError(t, s.ConvergenceRunStore.HoldWork(ctx, proj.ID, "main", "fr", []string{settleDoc, "other.json"}, convergence.StallSourceNotReady))
			rows, err := s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: proj.ID, Stream: "main"})
			require.NoError(t, err)
			require.Len(t, rows, 1)

			owner := changeCaller{user: "owner-rc", perms: platauth.PermAll, ws: wsID}
			rec, res := sendChanges(t, s, proj.ID, owner, change.Set{Ops: []change.Op{
				tt.op(at(settleDoc, rows[0].SourceID, ""), sourceEditionRevision(rows[0].Block, "en")),
			}})
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, change.OpApplied, res.Ops[0].Status)

			held, err := s.ConvergenceRunStore.HeldWork(ctx, proj.ID, "main")
			require.NoError(t, err)
			left := [][2]string{{"other.json", "fr"}}
			if tt.waits {
				left = [][2]string{{settleDoc, "fr"}, {"other.json", "fr"}}
			}
			assert.Equal(t, left, held[convergence.StallSourceNotReady])
		})
	}
}

// Another translate_after level may ask less of the source, so the work held on
// it is released and judged again.
func TestHeldSource_IsReleasedWhenTheLevelChanges(t *testing.T) {
	h := newOutageHarness(t)
	p := h.project("level")
	h.s.subscribeConvergeOnPush()
	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	first := h.awaitView(p)
	h.awaitSettled(p)
	require.NoError(t, h.runs.HoldWork(t.Context(), p, "main", "fr", []string{"a.json", "b.json"}, convergence.StallSourceNotReady))

	h.s.EventBus.Publish(platev.Event{Type: platev.EventRecipeChanged, ProjectID: p, Data: platev.RecipeChange{
		Settings: []platev.SettingChange{{Name: venue.SettingTranslateAfter, Before: "established", After: "none"}},
	}.Data()})
	run := h.awaitRelease(p, first.ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, run.State)
	assert.Empty(t, h.held(p, convergence.StallSourceNotReady))
}

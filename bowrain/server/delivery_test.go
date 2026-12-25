package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/delivery"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/host/venue/bundle"
)

func deliveryRouteCall(t *testing.T, s *Server, perms platauth.Permission, method, body string, handler func(*echo.Context) error, params ...string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(httptest.NewRequest(method, "/", bytes.NewReader([]byte(body))), rec)
	c.Request().Header.Set("Content-Type", "application/json")
	c.Set("workspace_id", "ws1")
	c.Set("user_id", "u1")
	setCallerPermissions(c, perms)
	var pv echo.PathValues
	for i := 0; i+1 < len(params); i += 2 {
		pv = append(pv, echo.PathValue{Name: params[i], Value: params[i+1]})
	}
	c.SetPathValues(pv)
	_ = handler(c)
	return rec
}

// TestDeliveryRoutes pins the delivery API: a member who manages the project
// sets a language's bar, every reader sees the bars in force, and a publish
// puts a request on the bus that the worker's consumer turns into the
// project's bundle under the workspace in the route. A member who may only
// read cannot set a bar, opt in or publish, and a project publishes only
// when it opted in and is public.
func TestDeliveryRoutes(t *testing.T) {
	s, _ := newForgeTestServer(t, "conn1", "proj1", "s3cret")
	db := s.ContentStore.(interface{ DB() *sql.DB }).DB()
	s.DeliveryBars = bstore.NewDeliveryBarStore(db)
	s.AuthStore = deliveryWorkspaces{ws: map[string]*platauth.Workspace{"ws1": {ID: "ws1", Type: platauth.WorkspaceTypeTeam}}}

	b := &model.Block{ID: "hello", Name: "hello", Translatable: true}
	b.SetSourceText("Hello")
	b.SetTargetEdition(model.Variant("fr"), model.Edition{Runs: []model.Run{model.TextR("Bonjour")}, Status: model.Status(model.TargetStatusDraft), Origin: model.Origin{Kind: model.OriginAI}})
	require.NoError(t, s.ContentStore.(interface {
		StoreBlocksForItem(ctx context.Context, projectID, stream, itemName string, blocks []*model.Block) error
	}).StoreBlocksForItem(t.Context(), "proj1", "main", "docs/a.md", []*model.Block{b}))

	rec := deliveryRouteCall(t, s, platauth.PermViewContent, http.MethodPut, `{"no_failing_checks": true}`, s.HandleSetDeliveryBar, "ws", "acme", "id", "proj1", "locale", "fr")
	assert.Equal(t, http.StatusForbidden, rec.Code, "a reader cannot set a bar")

	rec = deliveryRouteCall(t, s, platauth.PermManageProject, http.MethodPut, `{"no_failing_checks": true, "reason": "drafts ship"}`, s.HandleSetDeliveryBar, "ws", "acme", "id", "proj1", "locale", "fr")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = deliveryRouteCall(t, s, platauth.PermViewContent, http.MethodGet, "", s.HandleListDeliveryBars, "ws", "acme", "id", "proj1")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list struct {
		Bars []deliveryBarView `json:"bars"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Bars, 2)
	assert.Equal(t, "de", list.Bars[0].Locale)
	assert.Equal(t, "default", list.Bars[0].SetBy)
	assert.True(t, list.Bars[0].Bar.Default)
	assert.Equal(t, bundle.Bar{NoFailingChecks: true}, list.Bars[1].Bar)
	assert.Equal(t, "u1", list.Bars[1].SetBy, "the API names who set a bar; the bundle does not")

	requests := make(chan platev.Event, 1)
	s.EventBus.Subscribe(platev.EventContentPublishRequested, func(ev platev.Event) { requests <- ev })

	rec = deliveryRouteCall(t, s, platauth.PermViewContent, http.MethodPost, `{}`, s.HandlePublishContent, "ws", "acme", "id", "proj1")
	assert.Equal(t, http.StatusForbidden, rec.Code, "a reader cannot publish")

	// The bucket is public: a project publishes only when it opted in and
	// is public itself.
	rec = deliveryRouteCall(t, s, platauth.PermManageProject, http.MethodPost, `{}`, s.HandlePublishContent, "ws", "acme", "id", "proj1")
	assert.Equal(t, http.StatusConflict, rec.Code, "a project that never opted in does not publish")

	rec = deliveryRouteCall(t, s, platauth.PermViewContent, http.MethodPut, `{"enabled": true}`, s.HandleSetDeliveryOptIn, "ws", "acme", "id", "proj1")
	assert.Equal(t, http.StatusForbidden, rec.Code, "a reader cannot turn publishing on")

	rec = deliveryRouteCall(t, s, platauth.PermManageProject, http.MethodPut, `{"enabled": true, "reason": "the docs build reads it"}`, s.HandleSetDeliveryOptIn, "ws", "acme", "id", "proj1")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var opt deliveryOptInView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &opt))
	assert.True(t, opt.Enabled)
	assert.False(t, opt.Public, "proj1 is private")
	assert.Equal(t, "u1", opt.SetBy)

	rec = deliveryRouteCall(t, s, platauth.PermManageProject, http.MethodPost, `{}`, s.HandlePublishContent, "ws", "acme", "id", "proj1")
	assert.Equal(t, http.StatusConflict, rec.Code, "a private project does not publish, opted in or not")
	assert.Contains(t, rec.Body.String(), "public")

	proj, err := s.ContentStore.GetProject(t.Context(), "proj1")
	require.NoError(t, err)
	proj.DashboardVisibility = string(platauth.DashboardPublic)
	require.NoError(t, s.ContentStore.UpdateProject(t.Context(), proj))
	rec = deliveryRouteCall(t, s, platauth.PermViewContent, http.MethodGet, "", s.HandleGetDeliveryOptIn, "ws", "acme", "id", "proj1")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &opt))
	assert.True(t, opt.Enabled && opt.Public)

	rec = deliveryRouteCall(t, s, platauth.PermManageProject, http.MethodPost, `{}`, s.HandlePublishContent, "ws", "acme", "id", "proj1")
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	var ev platev.Event
	select {
	case ev = <-requests:
	case <-time.After(5 * time.Second):
		t.Fatal("the route put no publish request on the bus")
	}
	assert.Equal(t, map[string]string{"stream": "main"}, ev.Data)
	assert.Equal(t, "u1", ev.Actor)

	// The worker's consumer publishes what the request asks for.
	sink := &delivery.MemorySink{}
	consumer := &delivery.Consumer{Publisher: &delivery.Publisher{Content: s.ContentStore, Checks: func(string) jobs.PointCheckBinding { return jobs.PointCheckBinding{Store: s.ContentStore} }, Bars: s.DeliveryBars, Sink: sink, Workspaces: s.AuthStore}}
	res, err := consumer.Run(t.Context(), ev)
	require.NoError(t, err)
	assert.Equal(t, "content/ws1/proj1/streams/main/latest.json", res.Pointer, "keyed by the workspace's id, not the slug in the route")
	assert.Contains(t, sink.Objects, res.Pointer)
	require.Len(t, res.Locales, 2)
	assert.Equal(t, 1, res.Locales[1].Admitted, "fr's draft is admitted under the bar set above")

	// Leaving public visibility, or opting out, asks the worker to take
	// the bundles off the bucket.
	revokes := make(chan platev.Event, 2)
	s.EventBus.Subscribe(platev.EventContentRevokeRequested, func(ev platev.Event) { revokes <- ev })
	nextRevoke := func() platev.Event {
		t.Helper()
		select {
		case ev := <-revokes:
			return ev
		case <-time.After(5 * time.Second):
			t.Fatal("no revocation was requested")
			return platev.Event{}
		}
	}

	rec = deliveryRouteCall(t, s, platauth.PermManageProject, http.MethodPut, `{"enabled": false, "reason": "not yet"}`, s.HandleSetDeliveryOptIn, "ws", "acme", "id", "proj1")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	optOut := nextRevoke()
	assert.Equal(t, "proj1", optOut.ProjectID)
	assert.Equal(t, "ws1", optOut.WorkspaceID)
	assert.Equal(t, map[string]string{"reason": "opted out"}, optOut.Data)

	rr, err := consumer.Revoke(t.Context(), optOut)
	require.NoError(t, err)
	assert.Positive(t, rr.Deleted)
	assert.Empty(t, sink.Objects, "nothing of the project is left on the bucket")
	assert.Equal(t, []string{"/content/ws1/proj1/*"}, sink.Invalidations[len(sink.Invalidations)-1])

	proj, err = s.ContentStore.GetProject(t.Context(), "proj1")
	require.NoError(t, err)
	wsOfProject := proj.WorkspaceID
	update := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPut, "/", bytes.NewReader([]byte(body))), rec)
		c.Request().Header.Set("Content-Type", "application/json")
		c.Set("workspace_id", wsOfProject)
		c.Set("user_id", "u1")
		setCallerPermissions(c, platauth.PermManageProject)
		c.SetPathValues(echo.PathValues{{Name: "ws", Value: "acme"}, {Name: "id", Value: "proj1"}})
		require.NoError(t, s.HandleUpdateEditorProject(c))
		return rec
	}
	rec = update(`{"dashboard_visibility": "private"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	private := nextRevoke()
	assert.Equal(t, "ws1", private.WorkspaceID)
	assert.Equal(t, map[string]string{"reason": "no longer public"}, private.Data)

	rec = update(`{"name": "Docs, renamed"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	// The bus delivers in order, so a marker published after the update
	// arrives first only when the update requested nothing.
	s.EventBus.Publish(platev.Event{Type: platev.EventContentRevokeRequested, ProjectID: "marker"})
	assert.Equal(t, "marker", nextRevoke().ProjectID, "a project that was not public asks for no revocation")
}

// TestContentRevokeOnArchiveAndDelete pins the other ways a project stops
// publishing: archiving it, deleting it, and deleting its workspace each ask
// the worker to take its bundles off the delivery bucket, under the
// workspace's id. A change to the workspace's visibility asks for nothing.
func TestContentRevokeOnArchiveAndDelete(t *testing.T) {
	s, token := newTestServerWithWorkspace(t, platauth.WorkspaceTypeTeam)
	ctx := t.Context()
	revokes := make(chan platev.Event, 4)
	s.EventBus.Subscribe(platev.EventContentRevokeRequested, func(ev platev.Event) { revokes <- ev })
	next := func() platev.Event {
		t.Helper()
		select {
		case ev := <-revokes:
			return ev
		case <-time.After(5 * time.Second):
			t.Fatal("no revocation was requested")
			return platev.Event{}
		}
	}

	proj := &platstore.Project{WorkspaceID: "test-ws", Name: "Docs", DefaultSourceLanguage: "en", DashboardVisibility: "public"}
	require.NoError(t, s.ContentStore.CreateProject(ctx, proj))

	require.Equal(t, http.StatusNoContent, do(t, s, http.MethodDelete, "/api/v1/test/"+proj.ID, token, ""))
	ev := next()
	assert.Equal(t, proj.ID, ev.ProjectID)
	assert.Equal(t, "test-ws", ev.WorkspaceID)
	assert.Equal(t, map[string]string{"reason": "archived"}, ev.Data)

	require.Equal(t, http.StatusNoContent, do(t, s, http.MethodDelete, "/api/v1/test/"+proj.ID+"/permanent", token, ""))
	ev = next()
	assert.Equal(t, proj.ID, ev.ProjectID)
	assert.Equal(t, "test-ws", ev.WorkspaceID, "the id read before the delete, since the project is gone")
	assert.Equal(t, map[string]string{"reason": "deleted"}, ev.Data)

	// The workspace's visibility does not decide whether its projects
	// publish, so changing it asks for nothing. The bus delivers in order,
	// so a marker published after the changes arrives first only when they
	// requested nothing.
	require.Equal(t, http.StatusOK, do(t, s, http.MethodPut, "/api/v1/test", token, `{"dashboard_visibility": "public"}`))
	require.Equal(t, http.StatusOK, do(t, s, http.MethodPut, "/api/v1/test", token, `{"dashboard_visibility": "unlisted"}`))
	require.Equal(t, http.StatusOK, do(t, s, http.MethodPut, "/api/v1/test", token, `{"dashboard_visibility": "private"}`))
	s.EventBus.Publish(platev.Event{Type: platev.EventContentRevokeRequested, ProjectID: "marker"})
	assert.Equal(t, "marker", next().ProjectID, "a workspace leaving public asks for no revocation")

	// Deleting the workspace takes every project's bundles down.

	require.Equal(t, http.StatusNoContent, do(t, s, http.MethodDelete, "/api/v1/test", token, ""))
	ev = next()
	assert.Empty(t, ev.ProjectID)
	assert.Equal(t, "test-ws", ev.WorkspaceID)
	assert.Equal(t, map[string]string{"scope": delivery.ScopeWorkspace, "reason": "workspace deleted"}, ev.Data)
}

// deliveryWorkspaces is an auth store that knows only workspaces; the
// delivery routes reach nothing else of it.
type deliveryWorkspaces struct {
	auth.AuthStore
	ws map[string]*platauth.Workspace
}

func (d deliveryWorkspaces) GetWorkspace(_ context.Context, id string) (*platauth.Workspace, error) {
	ws, ok := d.ws[id]
	if !ok {
		return nil, sql.ErrNoRows
	}
	return ws, nil
}

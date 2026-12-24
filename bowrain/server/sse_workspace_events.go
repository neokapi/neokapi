package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
)

// contentStoreWorkspaceResolver adapts the ContentStore to the relay's
// ProjectWorkspaceResolver so workspace-scoped clients can be matched.
type contentStoreWorkspaceResolver struct {
	store store.ContentStore
}

func (r *contentStoreWorkspaceResolver) WorkspaceForProject(ctx context.Context, projectID string) (string, error) {
	if r.store == nil {
		return "", nil
	}
	p, err := r.store.GetProject(ctx, projectID)
	if err != nil || p == nil {
		return "", err
	}
	return p.WorkspaceID, nil
}

// HandleWorkspaceEventsSSE streams unified change events for a workspace (and
// optionally a single project) to a web client over Server-Sent Events.
//
//	GET /api/v1/:ws/events            → all change events in the workspace
//	GET /api/v1/:ws/events?project=ID → change events for one project only
//
// Auth and workspace membership are enforced by the route group middleware
// (AuthMiddleware + WorkspaceAccessMiddleware), which sets workspace_id on the
// context. The stream sends a JSON ChangeEvent per `data:` frame for each event
// of a project the caller may view and, to a caller who may view the
// workspace, of the workspace itself. It emits a periodic heartbeat comment to
// keep proxies from idling the connection. It ends when the client
// disconnects, and when the caller leaves the workspace or may no longer view
// the project the stream is about (holdOpen).
func (s *Server) HandleWorkspaceEventsSSE(c *echo.Context) error {
	if s.changeRelay == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "event relay not configured"})
	}

	workspaceID, _ := c.Get("workspace_id").(string)
	if workspaceID == "" {
		// Should be set by WorkspaceAccessMiddleware; refuse rather than leak
		// cross-workspace events.
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: "workspace context unavailable"})
	}
	projectID := c.QueryParam("project")
	// A member with no permission in the workspace may follow it: they get the
	// events of the projects they may view.
	var need principal.Need
	if projectID != "" {
		need.Permission = platauth.PermViewContent
		if err := s.mayWatchProject(c, workspaceID, projectID); err != nil {
			return err
		}
	}

	c.Response().Header().Set("Content-Type", "text/event-stream")
	c.Response().Header().Set("Cache-Control", "no-cache")
	c.Response().Header().Set("Connection", "keep-alive")
	c.Response().Header().Set("X-Accel-Buffering", "no") // disable proxy buffering (nginx)
	c.Response().WriteHeader(http.StatusOK)

	clientID, events := s.changeRelay.Subscribe(workspaceID, projectID)
	defer s.changeRelay.Unsubscribe(clientID)

	ctx, release := s.holdRequest(c, projectID, need)
	defer release()

	// A stream stays open for hours, so each event is judged when it is sent:
	// access that is taken away stops a project's events within eventAccessTTL.
	var filter *eventFilter
	if s.AuthStore != nil {
		filter = newEventFilter(s, callerOf(c))
	}

	// Initial comment so the client's onopen fires immediately and any proxy
	// flushes the response headers.
	fmt.Fprint(c.Response(), ": connected\n\n")
	flushResponse(c)

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-ctx.Done():
			endStream(ctx, c)
			return nil
		case ce, ok := <-events:
			if !ok {
				return nil // relay closed (server shutdown)
			}
			if filter != nil && !filter.allows(ctx, platev.Event{WorkspaceID: workspaceID, ProjectID: ce.ProjectID}) {
				continue
			}
			payload, err := json.Marshal(ce)
			if err != nil {
				continue
			}
			fmt.Fprintf(c.Response(), "event: change\ndata: %s\n\n", payload)
			flushResponse(c)
		case <-heartbeat.C:
			fmt.Fprint(c.Response(), ": heartbeat\n\n")
			flushResponse(c)
		}
	}
}

// mayWatchProject decides a request for one project's events: the caller must
// be able to view its content, and gets the answer for a project that does not
// exist otherwise. The stream route has no project in its path, so the caller
// is resolved on the project here. It answers the refusal itself.
func (s *Server) mayWatchProject(c *echo.Context, workspaceID, projectID string) error {
	if s.AuthStore == nil || s.ContentStore == nil {
		return nil // no auth configured: the workspace stream stands as is
	}
	ctx := c.Request().Context()
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return permissionsUnavailable(c, fmt.Errorf("read the project: %w", err))
	}
	if err != nil || proj == nil || proj.WorkspaceID != workspaceID {
		return s.notInView(c, platauth.PermViewContent, "project not found")
	}
	userID, _ := c.Get("user_id").(string)
	role, _ := c.Get("workspace_role").(platauth.Role)
	plan, _ := c.Get("workspace_plan").(string)
	p, err := s.resolvePrincipal(ctx, requestPrincipal(c, principal.Request{
		UserID: userID, ProjectID: projectID, WorkspaceID: workspaceID, Role: role, Plan: plan,
	}))
	if principal.Unresolved(err) {
		return permissionsUnavailable(c, err)
	}
	if err != nil || !p.Project.Has(platauth.PermViewContent) {
		return s.notInView(c, platauth.PermViewContent, "project not found")
	}
	return nil
}

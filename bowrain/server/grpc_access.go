package server

import (
	"context"
	"errors"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/principal"
)

// grpcAccess is what one method of NeokapiService asks of its caller.
type grpcAccess struct {
	// need is judged on the project the request names, or on the workspace
	// CreateProject names. A project whose content the caller may not view is
	// not found, whatever a method needs (authorizeCaller).
	need principal.Need
	// listed marks a method that names no project and answers only for what
	// the caller may see.
	listed bool
	// route is the REST route the method matches. Empty where none does the
	// same. A workspace that is read-only rejects the method when it would
	// reject the route, and a method without a route.
	route string
}

// grpcMethods declares what every method asks of its caller. A method missing
// here is refused wherever callers are authenticated, and fails
// TestEveryGRPCMethodDeclaresItsAccess.
var grpcMethods = map[string]grpcAccess{
	"CreateProject": {need: principal.Need{Permission: platauth.PermManageFiles}, route: "POST /:ws/projects"},
	"GetProject":    {need: principal.Need{Permission: platauth.PermViewContent}, route: "GET /:ws/:id"},
	"ListProjects":  {listed: true, route: "GET /:ws/projects"},
	"CreateVersion": {need: principal.Need{Permission: platauth.PermManageStreams}, route: "POST /:ws/:id/tags"},
	"ListVersions":  {need: principal.Need{Permission: platauth.PermViewContent}, route: "GET /:ws/:id/tags"},
	"PullContent":   {need: principal.Need{Permission: platauth.PermManageConnectors, Workspace: true}, route: "POST /:ws/connectors/:id/fetch"},
	"ExecuteFlow":   {need: principal.Need{Permission: platauth.PermRunFlows}},
	// Each event is judged on the project it is about, for this permission.
	"Subscribe": {listed: true, need: principal.Need{Permission: platauth.PermViewContent}, route: "GET /:ws/events"},
}

// grpcCaller is who signed in to a gRPC call of method.
func grpcCaller(ctx context.Context, method string) (caller, error) {
	claims, ok := GRPCUserFromContext(ctx)
	if !ok || claims.Subject == "" {
		return caller{}, status.Error(codes.Unauthenticated, "authentication required")
	}
	who := caller{userID: claims.Subject, tokenID: claims.TokenID, sessionID: claims.SessionID, path: "grpc/" + method}
	if claims.ExpiresAt != nil {
		who.until = claims.ExpiresAt.Time
	}
	return who, nil
}

// authorize judges the caller of method on projectID in workspaceID, or on
// the workspace for an empty projectID, and returns a context naming them as
// who writes. Someone who is no member of the workspace, or may not view the
// project, is answered with missing, the answer for something that does not
// exist. With no auth store
// it enforces nothing.
func (g *GRPCServer) authorize(ctx context.Context, method, workspaceID, projectID, missing string) (context.Context, error) {
	if g.srv.AuthStore == nil {
		return ctx, nil
	}
	who, err := grpcCaller(ctx, method)
	if err != nil {
		return ctx, err
	}
	access, declared := grpcMethods[method]
	if !declared {
		return ctx, status.Errorf(codes.PermissionDenied, "%s is not available", method)
	}
	p, err := g.srv.authorizeCaller(ctx, who, workspaceID, projectID, access.need)
	if err == nil {
		err = g.srv.gateCall(ctx, workspaceID, access.route)
	}
	if why, ok := errors.AsType[*billing.ReadOnlyError](err); ok {
		return ctx, status.Error(codes.FailedPrecondition, why.Error())
	}
	switch {
	case errors.Is(err, principal.ErrNoMember):
		return ctx, status.Error(codes.NotFound, missing)
	case errors.Is(err, principal.ErrNotPermitted):
		return ctx, status.Errorf(codes.PermissionDenied, "%s needs the %s permission", method, access.need.Permission)
	case errors.Is(err, errExchangedToken), errors.Is(err, principal.ErrUnreadableScope):
		return ctx, status.Error(codes.Unauthenticated, "invalid token")
	case scopeUnreadable(ctx, err):
		return ctx, status.Error(codes.PermissionDenied, scopeUnreadableMessage)
	case err != nil:
		return ctx, status.Error(codes.Unavailable, "your permissions could not be read; try again")
	}
	return actingAs(ctx, p), nil
}

// eventAccessTTL is how long a subscription keeps an answer about what its
// caller may see, so a removed member or a revoked token stops receiving
// events within it.
const eventAccessTTL = 30 * time.Second

// eventFilter decides which events a subscription delivers: those of projects
// the caller may view, and those of a workspace the caller belongs to.
type eventFilter struct {
	srv *Server
	who caller
	now func() time.Time

	mu    sync.Mutex
	known map[string]eventVerdict
}

type eventVerdict struct {
	allowed bool
	until   time.Time
}

func newEventFilter(srv *Server, who caller) *eventFilter {
	return &eventFilter{srv: srv, who: who, now: time.Now, known: map[string]eventVerdict{}}
}

// allows reports whether the caller may receive ev. An event whose workspace
// cannot be told, and a caller whose permissions cannot be read, are not
// delivered.
func (f *eventFilter) allows(ctx context.Context, ev platev.Event) bool {
	key := "project/" + ev.ProjectID
	workspaceID := ev.WorkspaceID
	if ev.ProjectID == "" {
		if workspaceID == "" {
			workspaceID = ev.Data["workspace_id"]
		}
		if workspaceID == "" {
			return false
		}
		key = "workspace/" + workspaceID
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.known[key]; ok && f.now().Before(v.until) {
		return v.allowed
	}
	allowed := f.judge(ctx, workspaceID, ev.ProjectID)
	f.known[key] = eventVerdict{allowed: allowed, until: f.now().Add(eventAccessTTL)}
	return allowed
}

func (f *eventFilter) judge(ctx context.Context, workspaceID, projectID string) bool {
	if projectID != "" {
		// The project's own row names its workspace; the event's word for it
		// is not taken.
		if f.srv.ContentStore == nil {
			return false
		}
		p, err := f.srv.ContentStore.GetProject(ctx, projectID)
		if err != nil || p == nil {
			return false
		}
		workspaceID = p.WorkspaceID
	}
	p, err := f.srv.resolveCaller(ctx, f.who, workspaceID, projectID)
	return err == nil && p.Holds(grpcMethods["Subscribe"].need)
}

// relayedMetadata is what a signed-in subscriber reads of an event's data:
// the fields the workspace event stream sends (event.Relayed).
func relayedMetadata(ev platev.Event) map[string]string {
	ce := event.Relayed(ev)
	out := map[string]string{}
	for k, v := range map[string]string{
		"stream": ce.Stream, "item_name": ce.ItemName, "block_id": ce.BlockID,
		"changed_by": ce.ChangedBy, "change_type": ce.ChangeType,
		"user_id": ce.UserID, "user_name": ce.UserName, "avatar_url": ce.AvatarURL,
	} {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

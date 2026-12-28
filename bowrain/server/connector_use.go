package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/labstack/echo/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// errConnectorProject reports a caller who may not manage connectors on a
// project the use affects: the one it names, or the one the connector is
// bound to.
var errConnectorProject = refusal.Newf("%w: you need the manage_connectors permission on the project the connector belongs to and on the project you use it for", principal.ErrNotPermitted)

// errConnectorOutOfView is errConnectorProject for a project whose content the
// caller may not view.
var errConnectorOutOfView = refusal.Newf("%w; you may not view it", errConnectorProject)

// errConnectorPermissions reports that the caller's permissions on a project
// the use affects could not be read. Nothing was learned about the caller.
var errConnectorPermissions = errors.New("your permissions could not be read; try again")

// checkConnectorUse has the connector service call connectorUse before every
// use of a live connector, and startFetched and readFetched with what every
// fetch changed, from the REST routes, gRPC and MCP alike. The files of a first
// import are recorded around storing them (jobs.HoldFirstImport).
func (s *Server) checkConnectorUse() {
	if s.Services == nil || s.Services.Connector == nil {
		return
	}
	s.Services.Connector.SetUseCheck(s.connectorUse)
	if s.ConnectorConfigStore != nil && s.ConvergenceRunStore != nil {
		s.Services.Connector.SetStoring(jobs.HoldFirstImport(s.ConnectorConfigStore, s.ConvergenceRunStore))
	}
	s.Services.Connector.SetFetched(func(ctx context.Context, f service.Fetched) {
		s.startFetched(ctx, f)
		s.readFetched(ctx, f)
	})
}

// startFetched follows a fetch a person or a tool started, as contentArrived
// does for any content. The files of a first import wait for a person, so it
// starts no run for them.
func (s *Server) startFetched(ctx context.Context, f service.Fetched) {
	if s.firstImport(ctx, f) {
		s.shipInputsChanged(context.WithoutCancel(ctx), f.WorkspaceID, f.ProjectID, f.Stream)
		return
	}
	s.contentArrived(ctx, triggerFetch, f.WorkspaceID, f.ProjectID, f.Stream, f.Changed)
}

// firstImport reports whether the fetch was a first import from a connected
// repository, whose files jobs.HoldFirstImport recorded. A connector that
// cannot be read is logged and counts as no first import: a run leaves recorded
// files out in any case.
func (s *Server) firstImport(ctx context.Context, f service.Fetched) bool {
	if s.ConnectorConfigStore == nil || s.ConvergenceRunStore == nil {
		return false
	}
	cfg, err := s.ConnectorConfigStore.Get(context.WithoutCancel(ctx), f.WorkspaceID, f.ConnectorID, bstore.WithRedactedSecrets())
	if err != nil {
		if !errors.Is(err, bstore.ErrConnectorConfigNotFound) {
			slog.WarnContext(ctx, "convergence: the connector of a fetch cannot be read",
				"connector", f.ConnectorID, "project", f.ProjectID, "error", err)
		}
		return false
	}
	return cfg.Type == "forge" && cfg.ImportedAt.IsZero()
}

// connectorUse judges a use of a connector: a fetch into projectID, or for an
// empty one, a use on the connector's own account. The project and the one the
// connector is bound to are both affected, so the caller needs
// manage_connectors on each. The server uses a connector for the
// project it is bound to and no other, and says so with the system principal
// of that project (principal.SystemOf). A context that carries neither a
// member nor that is refused. A connector bound to a project the caller may
// not view does not exist to them.
func (s *Server) connectorUse(ctx context.Context, workspaceID, connectorID, projectID string) error {
	bound, err := s.connectorBinding(ctx, workspaceID, connectorID)
	if err != nil {
		return err
	}
	if s.AuthStore == nil {
		return nil
	}
	own, _ := principal.FromContext(ctx)
	if own.Kind == principal.System {
		if bound != "" && bound == own.ProjectID && (projectID == "" || projectID == bound) {
			return nil
		}
		return errConnectorProject
	}
	if own.UserID == "" {
		return errConnectorProject
	}
	for _, id := range []string{projectID, bound} {
		if id == "" {
			continue
		}
		err := s.mayManageConnectors(ctx, own, workspaceID, id)
		if errors.Is(err, errConnectorOutOfView) && id == bound {
			return fmt.Errorf("connector %s: %w", connectorID, service.ErrConnectorNotFound)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// connectorRemoval judges removing a connector: the caller needs
// manage_connectors on the project it is bound to. A config whose secrets no
// longer decrypt can still be removed, and so can a connector whose project is
// gone.
func (s *Server) connectorRemoval(ctx context.Context, workspaceID, connectorID string) error {
	bound, err := s.connectorBinding(ctx, workspaceID, connectorID, bstore.WithRedactedSecrets())
	if err != nil {
		return err
	}
	if bound == "" || s.AuthStore == nil {
		return nil
	}
	own, _ := principal.FromContext(ctx)
	if own.UserID == "" {
		return errConnectorProject
	}
	if s.ContentStore != nil {
		if _, err := s.ContentStore.GetProject(ctx, bound); errors.Is(err, sql.ErrNoRows) {
			return nil
		}
	}
	return s.mayManageConnectors(ctx, own, workspaceID, bound)
}

// connectorInView checks that the caller may view the project the connector is
// bound to. To a caller who may not, it does not exist: missing is the message
// its route gives for an unknown id. A connector bound to no project, to one
// that is gone, or unknown is left to the handler.
func (s *Server) connectorInView(c *echo.Context, wsID, connectorID, missing string) error {
	bound, err := s.connectorViewProject(c.Request().Context(), wsID, connectorID)
	if err != nil {
		return serverErr(c, err)
	}
	if bound == "" {
		return nil
	}
	return s.requireInView(c, bound, missing)
}

// connectorViewProject is the project a caller must be able to view to know of
// the connector: the one it is bound to, or none when that project is gone.
func (s *Server) connectorViewProject(ctx context.Context, workspaceID, connectorID string) (string, error) {
	bound, err := s.connectorBinding(ctx, workspaceID, connectorID, bstore.WithRedactedSecrets())
	if err != nil || bound == "" || s.ContentStore == nil {
		return "", err
	}
	gone, err := s.projectGone(ctx, bound)
	if err != nil || gone {
		return "", err
	}
	return bound, nil
}

// projectGone reports whether a connector's project no longer exists.
func (s *Server) projectGone(ctx context.Context, projectID string) (bool, error) {
	_, err := s.ContentStore.GetProject(ctx, projectID)
	if err == nil || errors.Is(err, sql.ErrNoRows) {
		return err != nil, nil
	}
	return false, fmt.Errorf("read the connector's project: %w", err)
}

// connectorsInView is connectorInView for a list: it reports whether the
// caller may know of a connector that is bound to a project. It answers a read
// that failed itself.
func (s *Server) connectorsInView(c *echo.Context) (func(bound string) (bool, error), error) {
	listed, err := s.listInView(c)
	if err != nil {
		return nil, err
	}
	return func(bound string) (bool, error) {
		if bound == "" || listed.has(bound) {
			return listed.has(bound), nil
		}
		gone, err := s.projectGone(c.Request().Context(), bound)
		return gone && listed.has(""), err
	}, nil
}

// mayManageConnectors refuses a member without manage_connectors on a project
// of the workspace.
func (s *Server) mayManageConnectors(ctx context.Context, own principal.Principal, workspaceID, projectID string) error {
	if projectID == own.ProjectID && own.Project.Has(platauth.PermManageConnectors) {
		return nil
	}
	p, err := s.principalOn(ctx, own, workspaceID, projectID)
	switch {
	case errors.Is(err, principal.ErrNoMember):
		return errConnectorProject
	case err != nil:
		return fmt.Errorf("%w: %w", errConnectorPermissions, err)
	case !p.Project.Has(platauth.PermViewContent):
		return errConnectorOutOfView
	case !p.Project.Has(platauth.PermManageConnectors):
		return errConnectorProject
	}
	return nil
}

// connectorNotLive answers a use of a connector the service does not have: a
// 409 with the fields to fill in for one that needs its secret again, and a 404
// for any other. The caller may view the connector.
func (s *Server) connectorNotLive(c *echo.Context, workspaceID, connectorID string) error {
	if s.ConnectorConfigStore != nil {
		cfg, err := s.ConnectorConfigStore.Get(c.Request().Context(), workspaceID, connectorID, bstore.WithRedactedSecrets())
		if err == nil {
			err = cfg.SecretsNeeded()
		}
		if refused := s.connectorRefusal(c, err); refused != nil {
			return refused
		}
	}
	return c.JSON(http.StatusNotFound, ErrorResponse{Error: "connector not found"})
}

// connectorBinding is the project a connector is bound to, empty for none.
// The stored config decides. A config that cannot be read, or decrypted
// unless opts blank its secrets, is an error. The live instance answers for a
// connector with no stored row.
func (s *Server) connectorBinding(ctx context.Context, workspaceID, connectorID string, opts ...bstore.GetOption) (string, error) {
	if s.ConnectorConfigStore != nil {
		cfg, err := s.ConnectorConfigStore.Get(ctx, workspaceID, connectorID, opts...)
		if err == nil {
			return cfg.Config["project_id"], nil
		}
		if !errors.Is(err, bstore.ErrConnectorConfigNotFound) {
			return "", fmt.Errorf("read the connector's config: %w", err)
		}
	}
	if s.Services == nil || s.Services.Connector == nil {
		return "", nil
	}
	return s.Services.Connector.BoundProject(workspaceID, connectorID), nil
}

// principalOn resolves the caller on another project of the workspace, with
// the token's scopes applied again. A project outside
// the workspace is principal.ErrNoMember.
func (s *Server) principalOn(ctx context.Context, own principal.Principal, workspaceID, projectID string) (principal.Principal, error) {
	if s.ContentStore == nil {
		return principal.Principal{}, principal.ErrNoMember
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	switch {
	case errors.Is(err, sql.ErrNoRows), err == nil && (proj == nil || proj.WorkspaceID != workspaceID):
		return principal.Principal{}, principal.ErrNoMember
	case err != nil:
		return principal.Principal{}, err
	}
	p, err := s.resolveCaller(ctx, caller{userID: own.UserID, tokenID: own.TokenID}, workspaceID, projectID)
	if err != nil {
		return principal.Principal{}, err
	}
	return p, nil
}

// connectorRefusal answers a use connectorUse refused with a 403, one it could
// not judge with a 503, and one of a connector that needs its secret again with
// a 409. It returns nil for any other error, and for none.
func (s *Server) connectorRefusal(c *echo.Context, err error) error {
	if unreadable, ok := errors.AsType[*bstore.UnreadableSecretError](err); ok {
		_ = apiErr(c, http.StatusConflict, unreadable.Error())
		return errAccessDenied
	}
	if errors.Is(err, errConnectorPermissions) {
		return permissionsUnavailable(c, err)
	}
	if !errors.Is(err, errConnectorProject) {
		return nil
	}
	s.emitAuthzDenied(c, platauth.PermManageConnectors, "connector_project")
	_ = apiErr(c, http.StatusForbidden, errConnectorProject.Error())
	return errAccessDenied
}

// connectorStatusErr is the gRPC status of a failed fetch.
func connectorStatusErr(ctx context.Context, call string, err error) error {
	if errors.Is(err, errConnectorProject) {
		return status.Error(codes.PermissionDenied, errConnectorProject.Error())
	}
	if errors.Is(err, errConnectorPermissions) {
		return status.Error(codes.Unavailable, errConnectorPermissions.Error())
	}
	return grpcFailed(ctx, call, err)
}

package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/labstack/echo/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// errConnectorProject reports a caller who may not manage connectors on the
// project a fetch or publish names or on the one the connector is bound to.
var errConnectorProject = fmt.Errorf("%w: you need the manage_connectors permission on this project and on the project the connector belongs to", principal.ErrNotPermitted)

// checkConnectorUse has the connector service ask connectorUse before every
// fetch and publish, from the REST routes, gRPC and MCP alike.
func (s *Server) checkConnectorUse() {
	if s.Services != nil && s.Services.Connector != nil {
		s.Services.Connector.SetUseCheck(s.connectorUse)
	}
}

// connectorUse judges a fetch into or a publish from projectID. Both the
// project and the one the connector is bound to are affected, so the caller
// needs manage_connectors on each. A context with no member on it is the
// server's own ingest, which names the bound project and no other.
func (s *Server) connectorUse(ctx context.Context, workspaceID, connectorID, projectID string) error {
	bound, err := s.connectorBinding(ctx, workspaceID, connectorID)
	if err != nil {
		return err
	}
	if s.AuthStore == nil {
		return nil
	}
	own, _ := principal.FromContext(ctx)
	if own.UserID == "" {
		if bound == "" || bound == projectID {
			return nil
		}
		return errConnectorProject
	}
	for _, id := range []string{projectID, bound} {
		if id == "" || (id == own.ProjectID && own.Project.Has(platauth.PermManageConnectors)) {
			continue
		}
		p, err := s.principalOn(ctx, own, workspaceID, id)
		switch {
		case errors.Is(err, principal.ErrNoMember):
			return errConnectorProject
		case err != nil:
			return fmt.Errorf("read your permissions on the connector's project: %w", err)
		case !p.Project.Has(platauth.PermManageConnectors):
			return errConnectorProject
		}
	}
	return nil
}

// connectorBinding is the project a connector is bound to, empty for none.
// The stored config decides. A config that cannot be read or decrypted is an
// error. The live instance answers for a connector with no stored row.
func (s *Server) connectorBinding(ctx context.Context, workspaceID, connectorID string) (string, error) {
	if s.ConnectorConfigStore != nil {
		cfg, err := s.ConnectorConfigStore.Get(ctx, workspaceID, connectorID)
		if err == nil {
			return cfg.Config["project_id"], nil
		}
		if !errors.Is(err, bstore.ErrConnectorConfigNotFound) {
			return "", fmt.Errorf("read the connector's config: %w", err)
		}
	}
	return s.Services.Connector.BoundProject(workspaceID, connectorID), nil
}

// principalOn resolves the caller on another project of the workspace, with
// the token's scopes and the session's grant applied again. A project outside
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
	if own.Session != "" {
		if s.SessionStore == nil {
			return principal.Principal{}, principal.ErrNoMember
		}
		grant, err := GetSessionGrant(ctx, s.SessionStore, own.Session)
		if err != nil {
			return principal.Principal{}, fmt.Errorf("read the session's grant: %w", err)
		}
		if grant == nil {
			return principal.Principal{}, principal.ErrNoMember
		}
		p = narrowBySession(p, own.Session, grant, projectID)
	}
	return p, nil
}

// connectorRefusal answers a use connectorUse refused with a 403. It returns
// nil for any other error, and for none.
func connectorRefusal(c *echo.Context, err error) error {
	if !errors.Is(err, errConnectorProject) {
		return nil
	}
	_ = apiErr(c, http.StatusForbidden, errConnectorProject.Error())
	return errAccessDenied
}

// connectorStatusErr is the gRPC status of a failed fetch or publish.
func connectorStatusErr(call string, err error) error {
	if errors.Is(err, errConnectorProject) {
		return status.Error(codes.PermissionDenied, errConnectorProject.Error())
	}
	return status.Errorf(codes.Internal, "%s: %v", call, err)
}

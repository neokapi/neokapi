package mcp

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/neokapi/neokapi/bowrain/core/store"
)

// ErrProjectNotFound is the one answer a project-scoped tool gives for a
// project the caller cannot reach, whether it is absent or owned by a
// workspace the caller does not belong to. The two cases read alike on
// purpose: a separate "forbidden" would confirm that a guessed project id
// names something real.
var ErrProjectNotFound = errors.New("project not found")

// callerID is the authenticated principal behind a tool call, empty when the
// call carries no bearer token. It is deliberately not extractUserID, whose
// "anonymous" placeholder is an analytics label rather than an identity.
func callerID(req *mcp.CallToolRequest) string {
	if req == nil {
		return ""
	}
	if extra := req.GetExtra(); extra != nil && extra.TokenInfo != nil {
		return extra.TokenInfo.UserID
	}
	return ""
}

// tokenIDKey is the TokenInfo extra holding the API token a JWT was
// exchanged for.
const tokenIDKey = "token_id"

// callerTokenID is the API token the caller's JWT was exchanged for, empty for
// a person's own sign-in.
func callerTokenID(req *mcp.CallToolRequest) string {
	if req == nil {
		return ""
	}
	if extra := req.GetExtra(); extra != nil && extra.TokenInfo != nil {
		id, _ := extra.TokenInfo.Extra[tokenIDKey].(string)
		return id
	}
	return ""
}

// authorizeProject resolves a client-supplied project_id and proves the
// authenticated principal belongs to the workspace that owns the project.
// Every tool taking a project_id goes through it before it touches the
// project, so the membership rule and its failure answer have one
// implementation.
//
// The returned string is the project id to act on: a client may name the
// project instead of identifying it, and the name is matched only among the
// projects the caller may see, so a name cannot cross a workspace either.
func (s *MCPServer) authorizeProject(ctx context.Context, req *mcp.CallToolRequest, projectID string) (string, error) {
	if projectID == "" {
		return "", ErrProjectNotFound
	}
	return s.authorizeProjectForUser(ctx, callerID(req), projectID)
}

// authorizeOptionalProject is authorizeProject for a tool whose project_id is
// optional. An empty id passes through and the tool runs without a project.
func (s *MCPServer) authorizeOptionalProject(ctx context.Context, req *mcp.CallToolRequest, projectID string) (string, error) {
	if projectID == "" {
		return "", nil
	}
	return s.authorizeProjectForUser(ctx, callerID(req), projectID)
}

func (s *MCPServer) authorizeProjectForUser(ctx context.Context, userID, projectID string) (string, error) {
	if s.contentStore == nil {
		// There is nothing to read the project's workspace from. Without a
		// membership checker there is no rule to apply either (a single-user or
		// no-auth deployment); with one, the claim cannot be proved and the
		// call is refused.
		if s.membership == nil {
			return projectID, nil
		}
		return "", ErrProjectNotFound
	}

	p, err := s.contentStore.GetProject(ctx, projectID)
	switch {
	case err == nil && p != nil:
		if !s.mayReachProject(ctx, userID, p) {
			return "", ErrProjectNotFound
		}
		return projectID, nil
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		// A genuine store failure, not "no such project". Fail closed: a
		// transient error must not open the workspace boundary.
		slog.WarnContext(ctx, "mcp: project lookup failed; denying",
			"project_id", projectID, "error", err)
		return "", ErrProjectNotFound
	}

	// The id names no project. Agents pass project names here, so match one
	// among the projects this caller may see.
	projects, err := s.visibleProjects(ctx, userID)
	if err != nil {
		slog.WarnContext(ctx, "mcp: project listing failed; denying",
			"project_id", projectID, "error", err)
		return "", ErrProjectNotFound
	}
	for _, p := range projects {
		if strings.EqualFold(p.Name, projectID) {
			return p.ID, nil
		}
	}
	return "", ErrProjectNotFound
}

// mayReachProject reports whether the principal belongs to the workspace that
// owns p. Without a membership checker every project is reachable, matching
// authorizeWorkspaceForUser: a deployment with no auth has no tenant to cross.
func (s *MCPServer) mayReachProject(ctx context.Context, userID string, p *store.Project) bool {
	if s.membership == nil {
		return true
	}
	return userID != "" && p.WorkspaceID != "" && s.membership.IsMember(ctx, p.WorkspaceID, userID)
}

// visibleProjects lists the projects the caller may see: every project when no
// membership checker is configured (a single-user or no-auth deployment has no
// tenant to cross), otherwise the projects of each workspace the caller belongs
// to.
func (s *MCPServer) visibleProjects(ctx context.Context, userID string) ([]*store.Project, error) {
	if s.membership == nil {
		return s.contentStore.ListProjects(ctx)
	}
	if userID == "" {
		return nil, nil
	}
	workspaces, err := s.membership.MemberWorkspaces(ctx, userID)
	if err != nil {
		return nil, err
	}
	var visible []*store.Project
	for _, wsID := range workspaces {
		if wsID == "" {
			continue
		}
		projects, err := s.contentStore.ListWorkspaceProjects(ctx, wsID)
		if err != nil {
			return nil, err
		}
		visible = append(visible, projects...)
	}
	// One list by name, as ListProjects orders it, so a name lookup over it
	// does not depend on the order the workspaces were listed in.
	slices.SortStableFunc(visible, func(a, b *store.Project) int { return strings.Compare(a.Name, b.Name) })
	return visible, nil
}

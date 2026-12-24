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
	"github.com/neokapi/neokapi/bowrain/principal"
)

// ErrProjectNotFound is the one answer a project-scoped tool gives for a
// project the caller cannot reach, whether it is absent, owned by a workspace
// the caller does not belong to, or one whose content they may not view. The
// cases read alike on purpose: a separate "forbidden" would confirm that a
// guessed project id names something real.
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
	return extraTokenID(req.GetExtra())
}

// extraTokenID is the API token behind the request extra belongs to.
func extraTokenID(extra *mcp.RequestExtra) string {
	if extra != nil && extra.TokenInfo != nil {
		id, _ := extra.TokenInfo.Extra[tokenIDKey].(string)
		return id
	}
	return ""
}

// authorizeProject resolves a client-supplied project_id, proves the
// authenticated principal belongs to the workspace that owns the project, and
// judges the call on it. Every tool taking a project_id goes through it before
// it touches the project, so the rule and its failure answer have one
// implementation.
//
// The returned string is the project id to act on: a client may name the
// project instead of identifying it, and the name is matched only among the
// projects the caller may see, so a name cannot cross a workspace either. The
// returned context names the caller as who writes.
func (s *MCPServer) authorizeProject(ctx context.Context, c call, projectID string) (context.Context, string, error) {
	ctx, id, _, err := s.authorizeProjectAs(ctx, c, projectID)
	return ctx, id, err
}

// authorizeProjectAs is authorizeProject that also returns the principal it
// resolved, for a call that judges more than its declared permission.
func (s *MCPServer) authorizeProjectAs(ctx context.Context, c call, projectID string) (context.Context, string, principal.Principal, error) {
	none := principal.Principal{}
	if projectID == "" {
		return ctx, "", none, ErrProjectNotFound
	}
	if s.contentStore == nil && s.membership == nil {
		// There is nothing to read the project from and no rule to apply (a
		// single-user or no-auth deployment), so the id stands as given.
		return ctx, projectID, none, nil
	}
	p, id, err := s.findProject(ctx, c.userID, c.tokenID, projectID)
	if err != nil {
		return ctx, "", none, err
	}
	ctx, who, err := s.authorize(ctx, c, p.WorkspaceID, id)
	if errors.Is(err, principal.ErrNoMember) {
		err = ErrProjectNotFound
	}
	if err != nil {
		return ctx, "", none, err
	}
	return ctx, id, who, nil
}

// authorizeProjectIn is authorizeProject for a call that names the workspace
// too. A project of another workspace is not found, even when the caller
// belongs to both.
func (s *MCPServer) authorizeProjectIn(ctx context.Context, c call, workspaceID, projectID string) (context.Context, string, error) {
	ctx, id, who, err := s.authorizeProjectAs(ctx, c, projectID)
	if err != nil {
		return ctx, "", err
	}
	if s.membership != nil && who.WorkspaceID != workspaceID {
		return ctx, "", ErrProjectNotFound
	}
	return ctx, id, nil
}

// authorizeOptionalProject is authorizeProject for a tool whose project_id is
// optional. An empty id passes through and the tool runs without a project.
func (s *MCPServer) authorizeOptionalProject(ctx context.Context, c call, projectID string) (context.Context, string, error) {
	if projectID == "" {
		return ctx, "", nil
	}
	return s.authorizeProject(ctx, c, projectID)
}

// findProject is the project a call names by id, or by name among those the
// caller may see, with the id to act on.
func (s *MCPServer) findProject(ctx context.Context, userID, tokenID, projectID string) (*store.Project, string, error) {
	if s.contentStore == nil {
		// The project's workspace cannot be read, so the claim cannot be
		// proved.
		return nil, "", ErrProjectNotFound
	}

	p, err := s.contentStore.GetProject(ctx, projectID)
	switch {
	case err == nil && p != nil:
		if !s.mayReachProject(ctx, userID, tokenID, p) {
			return nil, "", ErrProjectNotFound
		}
		return p, projectID, nil
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		// A genuine store failure, not "no such project". Fail closed: a
		// transient error must not open the workspace boundary.
		slog.WarnContext(ctx, "mcp: project lookup failed; denying",
			"project_id", projectID, "error", err)
		return nil, "", ErrProjectNotFound
	}

	// The id names no project. Agents pass project names here, so match one
	// among the projects this caller may see.
	projects, err := s.visibleProjects(ctx, userID, tokenID)
	if err != nil {
		slog.WarnContext(ctx, "mcp: project listing failed; denying",
			"project_id", projectID, "error", err)
		return nil, "", ErrProjectNotFound
	}
	for _, p := range projects {
		if strings.EqualFold(p.Name, projectID) {
			return p, p.ID, nil
		}
	}
	return nil, "", ErrProjectNotFound
}

// mayReachProject reports whether the principal belongs to the workspace that
// owns p, and, calling with an API token, whether it is the token's
// workspace. Without a membership checker every project is reachable,
// matching authorize: a deployment with no auth has no tenant to cross.
func (s *MCPServer) mayReachProject(ctx context.Context, userID, tokenID string, p *store.Project) bool {
	if s.membership == nil {
		return true
	}
	return userID != "" && p.WorkspaceID != "" && s.membership.IsMember(ctx, p.WorkspaceID, userID, tokenID)
}

// visibleProjects lists the projects the caller may see: every project when no
// membership checker is configured (a single-user or no-auth deployment has no
// tenant to cross), otherwise those whose content the caller may view in each
// workspace they belong to. A caller with an API token sees only the token's
// workspace, and of it what the token's scopes reach.
func (s *MCPServer) visibleProjects(ctx context.Context, userID, tokenID string) ([]*store.Project, error) {
	if s.membership == nil {
		return s.contentStore.ListProjects(ctx)
	}
	if userID == "" {
		return nil, nil
	}
	workspaces, err := s.membership.MemberWorkspaces(ctx, userID, tokenID)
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
		view, err := s.membership.InView(ctx, wsID, userID, tokenID)
		if err != nil {
			return nil, err
		}
		for _, p := range projects {
			if view.has(p.ID) {
				visible = append(visible, p)
			}
		}
	}
	// One list by name, as ListProjects orders it, so a name lookup over it
	// does not depend on the order the workspaces were listed in.
	slices.SortStableFunc(visible, func(a, b *store.Project) int { return strings.Compare(a.Name, b.Name) })
	return visible, nil
}

package principal

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// An editor is a person who may change the voice or the terms, in the workspace
// or in one of its projects, for all of the content or for a part of it. An
// editor takes a seat. Everybody else is free, and so are machine tokens, which
// act for a person.

// Editor is a person who takes an editor's seat, with the reason.
type Editor struct {
	UserID string `json:"user_id"`
	// Role is the workspace role that makes the person an editor, or "" when
	// only roles in projects do.
	Role platauth.Role `json:"role,omitempty"`
	// Projects are the project roles that make the person an editor. It is empty
	// when Role is set.
	Projects []EditorRole `json:"projects,omitempty"`
}

// EditorRole is a role on a project that makes a person an editor there.
type EditorRole struct {
	ProjectID string `json:"project_id"`
	// Role is the role's display name, and Team the name of the team that has it,
	// or "" for a role of the person's own.
	Role string `json:"role"`
	Team string `json:"team,omitempty"`
}

// Editors returns the editors of a workspace, in the order of their ids. The
// owners are always among them. projects are the workspace's projects that are
// not archived: a role on any other project takes no seat.
//
// Each person is resolved as a request of theirs is (Resolver), so a seat is
// counted for exactly the people the server lets change the voice or the terms.
// The plan is left out: what it suspends is stored and counts again after a
// change of the plan.
func Editors(ctx context.Context, access *platauth.WorkspaceAccess, projects []string) ([]Editor, error) {
	resolver := &Resolver{Store: accessStore{access: access}}
	var editors []Editor
	for _, id := range access.People() {
		e, err := editorOf(ctx, resolver, access, id, projects)
		if err != nil {
			return nil, err
		}
		if e != nil {
			editors = append(editors, *e)
		}
	}
	return editors, nil
}

// editorOf returns a person as an editor, or nil for somebody who is none.
func editorOf(ctx context.Context, resolver *Resolver, access *platauth.WorkspaceAccess, userID string, projects []string) (*Editor, error) {
	role := access.Members[userID]
	if role == platauth.RoleOwner {
		return &Editor{UserID: userID, Role: role}, nil
	}
	at, err := resolver.InWorkspace(ctx, Request{UserID: userID, WorkspaceID: access.WorkspaceID, Role: role, Stored: true})
	if err != nil {
		return nil, err
	}
	p, err := at("")
	if Unresolved(err) {
		return nil, err
	}
	if platauth.IsEditor(p.Workspace) {
		return &Editor{UserID: userID, Role: role}, nil
	}
	e := &Editor{UserID: userID}
	for _, g := range access.GrantsOf(userID) {
		if !slices.Contains(projects, g.ProjectID) || !platauth.IsEditor(access.PermissionsOf(g.RoleID)) {
			continue
		}
		p, err := at(g.ProjectID)
		if Unresolved(err) {
			return nil, err
		}
		if platauth.IsEditor(p.Project) {
			e.Projects = append(e.Projects, EditorRole{
				ProjectID: g.ProjectID, Role: access.Roles[g.RoleID].DisplayName, Team: access.Teams[g.TeamID],
			})
		}
	}
	if len(e.Projects) == 0 {
		return nil, nil
	}
	return e, nil
}

// EditorRoles returns the workspace roles that make a person an editor: the
// owner's, and each role whose permissions in this workspace change the voice or
// the terms.
func EditorRoles(ctx context.Context, access *platauth.WorkspaceAccess) ([]platauth.Role, error) {
	resolver := &Resolver{Store: accessStore{access: access}}
	var roles []platauth.Role
	for _, role := range platauth.WorkspaceRoles {
		if role == platauth.RoleOwner {
			roles = append(roles, role)
			continue
		}
		// Nobody has this id, so only the role gives and denies permissions.
		at, err := resolver.InWorkspace(ctx, Request{UserID: "\x00anybody", WorkspaceID: access.WorkspaceID, Role: role, Stored: true})
		if err != nil {
			return nil, err
		}
		p, err := at("")
		if Unresolved(err) {
			return nil, err
		}
		if platauth.IsEditor(p.Workspace) {
			roles = append(roles, role)
		}
	}
	return roles, nil
}

// accessStore is the Store of a WorkspaceAccess.
type accessStore struct {
	Store
	access *platauth.WorkspaceAccess
}

func (s accessStore) GetMembership(_ context.Context, workspaceID, userID string) (*platauth.Membership, error) {
	role, ok := s.access.Members[userID]
	if !ok {
		return nil, sql.ErrNoRows
	}
	return &platauth.Membership{WorkspaceID: workspaceID, UserID: userID, Role: role}, nil
}

func (s accessStore) GetWorkspace(_ context.Context, id string) (*platauth.Workspace, error) {
	return &platauth.Workspace{ID: id}, nil
}

func (s accessStore) GetWorkspaceRoleOverride(_ context.Context, _ string, role platauth.Role) (platauth.Permission, bool, error) {
	perms, ok := s.access.Overrides[role]
	return perms, ok, nil
}

func (s accessStore) ListProjectGrants(_ context.Context, userID string) (map[string]platauth.ProjectGrant, error) {
	grants := map[string]platauth.ProjectGrant{}
	for _, g := range s.access.GrantsOf(userID) {
		if s.access.Roles[g.RoleID] == nil {
			continue
		}
		have := grants[g.ProjectID].Granted
		if have == nil {
			have = &platauth.ResolvedPermission{}
		}
		have.Permissions |= s.access.PermissionsOf(g.RoleID)
		grants[g.ProjectID] = platauth.ProjectGrant{WorkspaceID: s.access.WorkspaceID, Granted: have}
	}
	return grants, nil
}

func (s accessStore) ListProjectDenies(_ context.Context, _, userID string, role platauth.Role) (map[string]platauth.Permission, error) {
	return s.access.DeniedTo(userID, role), nil
}

func (s accessStore) GetAPITokenByID(context.Context, string) (*platauth.APIToken, error) {
	return nil, errors.New("an access snapshot has no tokens")
}

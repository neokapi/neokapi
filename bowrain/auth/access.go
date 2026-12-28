package auth

import (
	"context"
	"fmt"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// WorkspaceAccess reads everything that gives or takes permissions in a
// workspace.
func (s *PostgresAuthStore) WorkspaceAccess(ctx context.Context, workspaceID string) (*platauth.WorkspaceAccess, error) {
	a := &platauth.WorkspaceAccess{
		WorkspaceID: workspaceID, Members: map[string]platauth.Role{}, Roles: map[string]*platauth.RoleTemplate{},
		Teams: map[string]string{}, TeamMembers: map[string]map[string]bool{},
	}
	members, err := s.ListMembers(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		a.Members[m.UserID] = m.Role
	}
	if a.Overrides, err = s.ListWorkspaceRoleOverrides(ctx, workspaceID); err != nil {
		return nil, fmt.Errorf("list the changed roles: %w", err)
	}
	roles, err := s.ListRoleTemplates(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	for _, r := range roles {
		a.Roles[r.ID] = r
	}
	if a.Denies, err = s.ListDenyRules(ctx, workspaceID); err != nil {
		return nil, fmt.Errorf("list the deny rules: %w", err)
	}

	err = s.eachRow(ctx, `SELECT g.id, g.name, COALESCE(m.user_id, '') FROM groups g
		LEFT JOIN group_members m ON m.group_id = g.id WHERE g.workspace_id = $1`, workspaceID,
		func(row scanner) error {
			var id, name, user string
			if err := row.Scan(&id, &name, &user); err != nil {
				return err
			}
			a.Teams[id] = name
			if user != "" {
				a.SetTeamMember(id, user, true)
			}
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("list the teams: %w", err)
	}
	err = s.eachRow(ctx, `SELECT project_id, role_id, user_id, '' FROM project_members WHERE workspace_id = $1
		UNION ALL SELECT project_id, role_id, '', group_id FROM group_role_bindings WHERE workspace_id = $1
		ORDER BY 1, 3, 4, 2`, workspaceID,
		func(row scanner) error {
			var g platauth.AccessGrant
			if err := row.Scan(&g.ProjectID, &g.RoleID, &g.UserID, &g.TeamID); err != nil {
				return err
			}
			a.Grants = append(a.Grants, g)
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("list the project roles: %w", err)
	}
	return a, nil
}

// eachRow runs a query about a workspace and calls scan for each row.
func (s *PostgresAuthStore) eachRow(ctx context.Context, query, workspaceID string, scan func(row scanner) error) error {
	rows, err := s.reads().QueryContext(ctx, query, workspaceID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

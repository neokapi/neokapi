package auth

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/id"
)

// ---------------------------------------------------------------------------
// Groups (teams)
// ---------------------------------------------------------------------------

// CreateGroup inserts a group. ID is generated if empty.
func (s *PostgresAuthStore) CreateGroup(ctx context.Context, g *platauth.Group) error {
	if g.ID == "" {
		g.ID = id.New()
	}
	if g.CreatedAt.IsZero() {
		g.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO groups (id, workspace_id, name, description, created_at)
		 VALUES ($1, $2, $3, $4, $5)`,
		g.ID, g.WorkspaceID, g.Name, g.Description, g.CreatedAt)
	return err
}

// GetGroup returns a group only if it belongs to the given workspace. This is
// the workspace-ownership guard for group sub-resource operations.
func (s *PostgresAuthStore) GetGroup(ctx context.Context, workspaceID, groupID string) (*platauth.Group, error) {
	var g platauth.Group
	err := s.db.QueryRowContext(ctx,
		`SELECT id, workspace_id, name, description, created_at
		 FROM groups WHERE id = $1 AND workspace_id = $2`, groupID, workspaceID).
		Scan(&g.ID, &g.WorkspaceID, &g.Name, &g.Description, &g.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("group %s not found in workspace: %w", groupID, err)
	}
	return &g, nil
}

// ListGroups returns all groups in a workspace with their member counts.
func (s *PostgresAuthStore) ListGroups(ctx context.Context, workspaceID string) ([]*platauth.Group, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT g.id, g.workspace_id, g.name, g.description, g.created_at,
		        (SELECT COUNT(*) FROM group_members gm WHERE gm.group_id = g.id)
		 FROM groups g WHERE g.workspace_id = $1 ORDER BY g.name`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*platauth.Group
	for rows.Next() {
		var g platauth.Group
		if err := rows.Scan(&g.ID, &g.WorkspaceID, &g.Name, &g.Description, &g.CreatedAt, &g.MemberCount); err != nil {
			return nil, err
		}
		out = append(out, &g)
	}
	return out, rows.Err()
}

// DeleteGroup removes a group (cascades members + bindings).
func (s *PostgresAuthStore) DeleteGroup(ctx context.Context, workspaceID, groupID string, after StandingJudge) error {
	n, err := s.take(ctx, after, `DELETE FROM groups WHERE id = $1 AND workspace_id = $2`, groupID, workspaceID)
	if err == nil && n == 0 {
		return fmt.Errorf("group %s not found: %w", groupID, sql.ErrNoRows)
	}
	return err
}

// take runs a statement that takes something from somebody, and commits it once
// after has judged what is left. It returns how many rows the statement changed.
func (s *PostgresAuthStore) take(ctx context.Context, after StandingJudge, stmt string, args ...any) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, stmt, args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return 0, err
	}
	if err := s.judgeStanding(ctx, tx, after); err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

// AddGroupMember adds a user to a group (idempotent).
func (s *PostgresAuthStore) AddGroupMember(ctx context.Context, groupID, userID string, may []platauth.Role) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("add group member: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := bindsWithin(ctx, tx, may, groupID,
		`SELECT m.role FROM groups g JOIN workspace_members m ON m.workspace_id = g.workspace_id AND m.user_id = $2
		 WHERE g.id = $1 AND EXISTS (SELECT 1 FROM deny_rules d
			WHERE d.workspace_id = g.workspace_id AND d.subject_type = 'group' AND d.subject_id = g.id)`,
		groupID, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO group_members (group_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		groupID, userID); err != nil {
		return fmt.Errorf("add group member: %w", err)
	}
	return tx.Commit()
}

// bindsWithin refuses to bind somebody to a deny rule when their workspace role
// is not among may: ErrOwnerOnly for an owner, ErrRoleBeyond for another. A nil
// may judges nothing. roles selects the workspace roles of the people it binds.
// It locks the group first, when there is one, so that a rule on a group and a
// person added to it are not made side by side.
func bindsWithin(ctx context.Context, tx *sql.Tx, may []platauth.Role, groupID, roles string, args ...any) error {
	if may == nil {
		return nil
	}
	if groupID != "" {
		if _, err := tx.ExecContext(ctx, `SELECT id FROM groups WHERE id = $1 FOR UPDATE`, groupID); err != nil {
			return fmt.Errorf("lock the group: %w", err)
		}
	}
	rows, err := tx.QueryContext(ctx, roles, args...)
	if err != nil {
		return fmt.Errorf("read who a deny rule binds: %w", err)
	}
	defer rows.Close()
	var beyond error
	for rows.Next() {
		var role platauth.Role
		if err := rows.Scan(&role); err != nil {
			return fmt.Errorf("read who a deny rule binds: %w", err)
		}
		if slices.Contains(may, role) {
			continue
		}
		if role == platauth.RoleOwner {
			return ErrOwnerOnly
		}
		beyond = ErrRoleBeyond
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read who a deny rule binds: %w", err)
	}
	return beyond
}

// RemoveGroupMember removes a user from a group.
func (s *PostgresAuthStore) RemoveGroupMember(ctx context.Context, groupID, userID string, after StandingJudge) error {
	_, err := s.take(ctx, after,
		`DELETE FROM group_members WHERE group_id = $1 AND user_id = $2`, groupID, userID)
	return err
}

// ListGroupMembers returns the user IDs in a group.
func (s *PostgresAuthStore) ListGroupMembers(ctx context.Context, groupID string) ([]string, error) {
	rows, err := s.reads().QueryContext(ctx, `SELECT user_id FROM group_members WHERE group_id = $1`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		ids = append(ids, uid)
	}
	return ids, rows.Err()
}

// AddGroupRoleBinding binds a group to a project role.
func (s *PostgresAuthStore) AddGroupRoleBinding(ctx context.Context, b *platauth.GroupRoleBinding) error {
	if b.ID == "" {
		b.ID = id.New()
	}
	if b.CreatedAt.IsZero() {
		b.CreatedAt = time.Now().UTC()
	}
	langs := "[]"
	if len(b.Languages) > 0 {
		langs = marshalLanguages(b.Languages)
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO group_role_bindings (id, group_id, workspace_id, project_id, role_id, languages, coordinates, created_at)
		 SELECT $1, $2, workspace_id, $4, id, $6, $7, $8::timestamptz
		 FROM role_templates WHERE workspace_id = $3 AND id = $5 FOR KEY SHARE`,
		b.ID, b.GroupID, b.WorkspaceID, b.ProjectID, b.RoleID, langs,
		platauth.MarshalCoordinates(b.Coordinates), b.CreatedAt)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrRoleGone
	}
	return nil
}

// ListGroupRoleBindings returns the bindings for a group.
func (s *PostgresAuthStore) ListGroupRoleBindings(ctx context.Context, groupID string) ([]*platauth.GroupRoleBinding, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, group_id, workspace_id, project_id, role_id, languages, coordinates, created_at
		 FROM group_role_bindings WHERE group_id = $1 ORDER BY created_at`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*platauth.GroupRoleBinding
	for rows.Next() {
		var b platauth.GroupRoleBinding
		var langs, coords string
		if err := rows.Scan(&b.ID, &b.GroupID, &b.WorkspaceID, &b.ProjectID, &b.RoleID, &langs, &coords, &b.CreatedAt); err != nil {
			return nil, err
		}
		if b.Languages, err = parseLanguages(langs); err != nil {
			return nil, &platauth.ScopeUnreadableError{
				Table: "group_role_bindings", Column: "languages", ProjectID: b.ProjectID, BindingID: b.ID, Err: err,
			}
		}
		if b.Coordinates, err = platauth.ParseStoredCoordinates(coords); err != nil {
			return nil, &platauth.ScopeUnreadableError{
				Table: "group_role_bindings", Column: "coordinates", ProjectID: b.ProjectID, BindingID: b.ID, Err: err,
			}
		}
		out = append(out, &b)
	}
	return out, rows.Err()
}

// RemoveGroupRoleBinding deletes a binding, scoped to the workspace so a binding
// in another workspace cannot be removed by ID.
func (s *PostgresAuthStore) RemoveGroupRoleBinding(ctx context.Context, workspaceID, bindingID string, after StandingJudge) error {
	n, err := s.take(ctx, after,
		`DELETE FROM group_role_bindings WHERE id = $1 AND workspace_id = $2`, bindingID, workspaceID)
	if err == nil && n == 0 {
		return fmt.Errorf("binding %s not found: %w", bindingID, sql.ErrNoRows)
	}
	return err
}

// ---------------------------------------------------------------------------
// Deny rules
// ---------------------------------------------------------------------------

// CreateDenyRule inserts a deny rule.
func (s *PostgresAuthStore) CreateDenyRule(ctx context.Context, r *platauth.DenyRule, may []platauth.Role) error {
	if r.ID == "" {
		r.ID = id.New()
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("create deny rule: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	group, roles, args := "", `SELECT $1::text`, []any{r.SubjectID}
	switch r.SubjectType {
	case platauth.DenySubjectUser:
		roles, args = `SELECT role FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, []any{r.WorkspaceID, r.SubjectID}
	case platauth.DenySubjectGroup:
		group, args = r.SubjectID, []any{r.WorkspaceID, r.SubjectID}
		roles = `SELECT DISTINCT m.role FROM group_members gm
			JOIN workspace_members m ON m.workspace_id = $1 AND m.user_id = gm.user_id WHERE gm.group_id = $2`
	}
	if err := bindsWithin(ctx, tx, may, group, roles, args...); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO deny_rules (id, workspace_id, subject_type, subject_id, project_id, denied_perms, reason, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		r.ID, r.WorkspaceID, string(r.SubjectType), r.SubjectID, r.ProjectID, int64(r.DeniedPerms), r.Reason, r.CreatedAt); err != nil {
		return fmt.Errorf("create deny rule: %w", err)
	}
	return tx.Commit()
}

// ListDenyRules returns all deny rules for a workspace.
func (s *PostgresAuthStore) ListDenyRules(ctx context.Context, workspaceID string) ([]*platauth.DenyRule, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_id, subject_type, subject_id, project_id, denied_perms, reason, created_at
		 FROM deny_rules WHERE workspace_id = $1 ORDER BY created_at DESC`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*platauth.DenyRule
	for rows.Next() {
		var r platauth.DenyRule
		var subjType string
		var perms int64
		if err := rows.Scan(&r.ID, &r.WorkspaceID, &subjType, &r.SubjectID, &r.ProjectID, &perms, &r.Reason, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.SubjectType = platauth.DenySubjectType(subjType)
		r.DeniedPerms = platauth.Permission(perms)
		out = append(out, &r)
	}
	return out, rows.Err()
}

// DeleteDenyRule removes a deny rule.
func (s *PostgresAuthStore) DeleteDenyRule(ctx context.Context, workspaceID, ruleID string, after StandingJudge) error {
	n, err := s.take(ctx, after, `DELETE FROM deny_rules WHERE id = $1 AND workspace_id = $2`, ruleID, workspaceID)
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("deny rule %s not found: %w", ruleID, sql.ErrNoRows)
	}
	return nil
}

// ResolveDenies returns the union of all permissions denied to a user for a
// project, considering user-, role-, and group-subject rules (workspace-wide
// rules have an empty project_id).
func (s *PostgresAuthStore) ResolveDenies(ctx context.Context, workspaceID, projectID, userID string, wsRole platauth.Role) (platauth.Permission, error) {
	denies, err := s.projectDenies(ctx, workspaceID, userID, wsRole, " AND (project_id = '' OR project_id = $4)", projectID)
	if err != nil {
		return 0, err
	}
	return denies[""] | denies[projectID], nil
}

// ListProjectDenies returns the permissions a workspace's rules deny a user,
// by project, in one read. The empty key holds the workspace-wide rules, which
// count on every project.
func (s *PostgresAuthStore) ListProjectDenies(ctx context.Context, workspaceID, userID string, wsRole platauth.Role) (map[string]platauth.Permission, error) {
	return s.projectDenies(ctx, workspaceID, userID, wsRole, "")
}

func (s *PostgresAuthStore) projectDenies(ctx context.Context, workspaceID, userID string, wsRole platauth.Role, and string, args ...any) (map[string]platauth.Permission, error) {
	rows, err := s.reads().QueryContext(ctx,
		`SELECT project_id, denied_perms FROM deny_rules
		 WHERE workspace_id = $1
		   AND (
		     (subject_type = 'user' AND subject_id = $2)
		     OR (subject_type = 'role' AND subject_id = $3)
		     OR (subject_type = 'group' AND subject_id IN (SELECT group_id FROM group_members WHERE user_id = $2))
		   )`+and,
		append([]any{workspaceID, userID, string(wsRole)}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	denied := map[string]platauth.Permission{}
	for rows.Next() {
		var project string
		var p int64
		if err := rows.Scan(&project, &p); err != nil {
			return nil, err
		}
		denied[project] |= platauth.Permission(p)
	}
	return denied, rows.Err()
}

// ---------------------------------------------------------------------------
// Workspace role overrides
// ---------------------------------------------------------------------------

// GetWorkspaceRoleOverride returns the override permissions for a workspace role,
// if one is configured.
func (s *PostgresAuthStore) GetWorkspaceRoleOverride(ctx context.Context, workspaceID string, role platauth.Role) (platauth.Permission, bool, error) {
	var perms int64
	err := s.reads().QueryRowContext(ctx,
		`SELECT permissions FROM workspace_role_overrides WHERE workspace_id = $1 AND role = $2`,
		workspaceID, string(role)).Scan(&perms)
	if err == sql.ErrNoRows {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return platauth.Permission(perms), true, nil
}

// SetWorkspaceRoleOverride upserts an override for a workspace role.
func (s *PostgresAuthStore) SetWorkspaceRoleOverride(ctx context.Context, workspaceID string, role platauth.Role, perms platauth.Permission) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO workspace_role_overrides (workspace_id, role, permissions)
		 VALUES ($1, $2, $3)
		 ON CONFLICT (workspace_id, role) DO UPDATE SET permissions = EXCLUDED.permissions`,
		workspaceID, string(role), int64(perms))
	return err
}

// ClearWorkspaceRoleOverride gives the role its built-in permissions again.
func (s *PostgresAuthStore) ClearWorkspaceRoleOverride(ctx context.Context, workspaceID string, role platauth.Role) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM workspace_role_overrides WHERE workspace_id = $1 AND role = $2`, workspaceID, string(role))
	return err
}

// ListWorkspaceRoleOverrides returns all configured role overrides for a workspace.
func (s *PostgresAuthStore) ListWorkspaceRoleOverrides(ctx context.Context, workspaceID string) (map[platauth.Role]platauth.Permission, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT role, permissions FROM workspace_role_overrides WHERE workspace_id = $1`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[platauth.Role]platauth.Permission{}
	for rows.Next() {
		var role string
		var perms int64
		if err := rows.Scan(&role, &perms); err != nil {
			return nil, err
		}
		out[platauth.Role(role)] = platauth.Permission(perms)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Separation-of-duties policy
// ---------------------------------------------------------------------------

// GetSoDMode returns the separation-of-duties mode for a workspace, defaulting
// to "warn" when unset.
func (s *PostgresAuthStore) GetSoDMode(ctx context.Context, workspaceID string) (platauth.SoDMode, error) {
	var mode string
	err := s.db.QueryRowContext(ctx,
		`SELECT mode FROM sod_settings WHERE workspace_id = $1`, workspaceID).Scan(&mode)
	if err == sql.ErrNoRows {
		return platauth.SoDWarn, nil
	}
	if err != nil {
		return platauth.SoDWarn, err
	}
	return platauth.SoDMode(mode), nil
}

// SetSoDMode upserts the separation-of-duties mode for a workspace.
func (s *PostgresAuthStore) SetSoDMode(ctx context.Context, workspaceID string, mode platauth.SoDMode) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sod_settings (workspace_id, mode, updated_at)
		 VALUES ($1, $2, NOW())
		 ON CONFLICT (workspace_id) DO UPDATE SET mode = EXCLUDED.mode, updated_at = NOW()`,
		workspaceID, string(mode))
	return err
}

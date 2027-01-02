package auth

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/neokapi/neokapi/bowrain/auditoutbox"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/core/id"
)

// PostgresAuthStore implements AuthStore using PostgreSQL.
type PostgresAuthStore struct {
	db *storage.PgDB
	// tx, when set, is the transaction the permission reads run on (Bind).
	tx storage.Runner
	// rowsUnder, when set, reports whether stored rows name an address
	// (SetRowsUnder).
	rowsUnder func(ctx context.Context, tx storage.Runner, slug string) (bool, error)
}

// Bind returns this store with its permission reads (memberships, workspaces,
// project grants, deny rules, role overrides) directed at tx, for a caller that
// holds a lock on tx and must not wait on the pool for a second connection. The
// receiver is left alone.
func (s *PostgresAuthStore) Bind(tx storage.Runner) *PostgresAuthStore {
	bound := *s
	bound.tx = tx
	return &bound
}

// On is Bind to the transaction that tx, a transaction of another store of the
// same database, runs on. A tx that runs on none leaves the reads on the pool.
func (s *PostgresAuthStore) On(tx any) *PostgresAuthStore {
	if on, ok := tx.(interface{ Runner() storage.Runner }); ok {
		return s.Bind(on.Runner())
	}
	return s
}

// DB is the database this store was built on.
func (s *PostgresAuthStore) DB() *storage.PgDB { return s.db }

// reads is where the permission reads go: the bound transaction, or the pool.
func (s *PostgresAuthStore) reads() storage.Runner {
	if s.tx != nil {
		return s.tx
	}
	return s.db
}

// NewAuthStoreFromDB wraps an existing PgDB for auth use.
func NewAuthStoreFromDB(db *storage.PgDB) (*PostgresAuthStore, error) {
	if err := storage.MigratePostgresNS(db, "auth_schema_migrations", Migrations); err != nil {
		return nil, fmt.Errorf("migrate auth schema: %w", err)
	}
	return &PostgresAuthStore{db: db}, nil
}

func (s *PostgresAuthStore) Close() error {
	return s.db.Close()
}

// ---------------------------------------------------------------------------
// Users
// ---------------------------------------------------------------------------

func (s *PostgresAuthStore) CreateUser(ctx context.Context, u *platauth.User) error {
	if u.ID == "" {
		u.ID = id.New()
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO users (id, email, name, avatar_url, oidc_issuer, oidc_sub, onboarded_at, locale, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		u.ID, u.Email, u.Name, u.AvatarURL, u.OIDCIssuer, u.OIDCSub, u.OnboardedAt, u.Locale, u.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert user: %w", err)
	}
	return nil
}

func (s *PostgresAuthStore) GetUser(ctx context.Context, id string) (*platauth.User, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, email, name, avatar_url, oidc_issuer, oidc_sub, onboarded_at, locale, created_at FROM users WHERE id = $1`, id)
	return scanUserPg(row)
}

// GetUserByEmail prefers the account with the address exactly as it is written. Without
// one, it returns the account whose address differs only in its capitals, unless two do:
// then neither can be preferred.
func (s *PostgresAuthStore) GetUserByEmail(ctx context.Context, email string) (*platauth.User, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, email, name, avatar_url, oidc_issuer, oidc_sub, onboarded_at, locale, created_at FROM users WHERE email = $1`, email)
	u, err := scanUserPg(row)
	if !errors.Is(err, sql.ErrNoRows) {
		return u, err
	}
	row = s.db.QueryRowContext(ctx,
		`SELECT id, email, name, avatar_url, oidc_issuer, oidc_sub, onboarded_at, locale, created_at FROM users
		 WHERE lower(email) = lower($1)
		   AND (SELECT count(*) FROM users WHERE lower(email) = lower($1)) = 1`, email)
	return scanUserPg(row)
}

func (s *PostgresAuthStore) GetUserByOIDCSub(ctx context.Context, sub string) (*platauth.User, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, email, name, avatar_url, oidc_issuer, oidc_sub, onboarded_at, locale, created_at FROM users WHERE oidc_sub = $1`, sub)
	return scanUserPg(row)
}

func (s *PostgresAuthStore) GetUserBySignIn(ctx context.Context, issuer, sub string) (*platauth.User, error) {
	if issuer == "" || sub == "" {
		return nil, fmt.Errorf("get the user of a sign-in: %w", sql.ErrNoRows)
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT id, email, name, avatar_url, oidc_issuer, oidc_sub, onboarded_at, locale, created_at FROM users
		 WHERE oidc_sub = $1 AND oidc_issuer = $2 ORDER BY created_at, id LIMIT 1`, sub, issuer)
	return scanUserPg(row)
}

func (s *PostgresAuthStore) SearchUsers(ctx context.Context, query string, limit int) ([]*platauth.User, error) {
	pattern := "%" + query + "%"
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, email, name, avatar_url, oidc_issuer, oidc_sub, onboarded_at, locale, created_at FROM users
		 WHERE email ILIKE $1 OR name ILIKE $1
		 ORDER BY email ASC LIMIT $2`, pattern, limit)
	if err != nil {
		return nil, fmt.Errorf("search users: %w", err)
	}
	defer rows.Close()
	var users []*platauth.User
	for rows.Next() {
		u, err := scanUserPg(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

func (s *PostgresAuthStore) ListUsers(ctx context.Context, limit, offset int) ([]*platauth.User, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, email, name, avatar_url, oidc_issuer, oidc_sub, onboarded_at, locale, created_at FROM users ORDER BY created_at DESC LIMIT $1 OFFSET $2`,
		limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	var users []*platauth.User
	for rows.Next() {
		u, err := scanUserPg(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

func (s *PostgresAuthStore) UpdateUser(ctx context.Context, u *platauth.User) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE users SET email=$1, name=$2, avatar_url=$3, oidc_issuer=$4, oidc_sub=$5, onboarded_at=$6, locale=$7 WHERE id=$8`,
		u.Email, u.Name, u.AvatarURL, u.OIDCIssuer, u.OIDCSub, u.OnboardedAt, u.Locale, u.ID)
	if err != nil {
		return fmt.Errorf("update user: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("user %s not found", u.ID)
	}
	return nil
}

func (s *PostgresAuthStore) MarkUserOnboarded(ctx context.Context, userID string, at time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE users SET onboarded_at=$1 WHERE id=$2 AND onboarded_at IS NULL`, at, userID)
	if err != nil {
		return false, fmt.Errorf("mark user onboarded: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ---------------------------------------------------------------------------
// Workspaces
// ---------------------------------------------------------------------------

// SetRowsUnder gives the store the look-up of the rows that workspaces since
// deleted have left under their address. A new workspace at such an address
// keeps its own rows under its id. Call it before the store serves.
func (s *PostgresAuthStore) SetRowsUnder(f func(ctx context.Context, tx storage.Runner, slug string) (bool, error)) {
	s.rowsUnder = f
}

// newWorkspaceID makes the id of a workspace. It holds a capital, which an
// address (slug) never does, so no address is ever the id of a workspace made
// later.
func newWorkspaceID() string {
	for {
		if made := id.New(); made != strings.ToLower(made) {
			return made
		}
	}
}

// CreateWorkspace adds a workspace. It answers AddressTaken when another
// workspace has the address, has it reserved, or has it as its id.
func (s *PostgresAuthStore) CreateWorkspace(ctx context.Context, w *platauth.Workspace) error {
	if w.ID == "" {
		w.ID = newWorkspaceID()
	}
	now := time.Now().UTC()
	if w.CreatedAt.IsZero() {
		w.CreatedAt = now
	}
	w.UpdatedAt = now
	if w.Type == "" {
		w.Type = platauth.WorkspaceTypeTeam
	}

	if w.Plan == "" {
		w.Plan = "free"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("insert workspace: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	left := false
	if s.rowsUnder != nil {
		if left, err = s.rowsUnder(ctx, tx, w.Slug); err != nil {
			return fmt.Errorf("insert workspace: %w", err)
		}
	}
	// The rows go under the id when others have the address as their key: a
	// workspace that has moved to another address, or one since deleted. The
	// index on the key refuses a move that is not committed yet.
	res, err := tx.ExecContext(ctx,
		`INSERT INTO workspaces (id, name, slug, description, logo_url, type, plan, stripe_customer_id, preferred_model, voice_profile_id, created_at, updated_at, store_key)
		 SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::timestamptz, $12::timestamptz,
		   CASE WHEN $13 OR EXISTS (SELECT 1 FROM workspaces WHERE store_key = $3) THEN $1 ELSE '' END
		 WHERE NOT EXISTS (SELECT 1 FROM workspaces WHERE id = $3)`,
		w.ID, w.Name, w.Slug, w.Description, w.LogoURL, string(w.Type),
		w.Plan, w.StripeCustomerID,
		w.PreferredModel, w.VoiceProfileID, w.CreatedAt, w.UpdatedAt, left)
	if addressTaken(err) {
		return AddressTaken(w.Slug)
	}
	if err != nil {
		return fmt.Errorf("insert workspace: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("insert workspace: %w", err)
	} else if n == 0 {
		return AddressTaken(w.Slug)
	}
	reserved, err := reservedForAnother(ctx, tx, w.Slug, w.ID)
	if err != nil {
		return fmt.Errorf("insert workspace: %w", err)
	}
	if reserved {
		return AddressTaken(w.Slug)
	}
	// Everything under the key of a deleted workspace is deleted again until its
	// deletion is finished, so no other workspace gets that key.
	if used, err := keyOfDeleted(ctx, tx, w.Slug); err != nil {
		return fmt.Errorf("insert workspace: %w", err)
	} else if used {
		if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET store_key = id WHERE id = $1`, w.ID); err != nil {
			return fmt.Errorf("insert workspace: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("insert workspace: %w", err)
	}
	return nil
}

func (s *PostgresAuthStore) GetWorkspace(ctx context.Context, id string) (*platauth.Workspace, error) {
	row := s.reads().QueryRowContext(ctx,
		`SELECT id, name, slug, description, logo_url, type, plan, stripe_customer_id, preferred_model, voice_profile_id, created_at, updated_at
		 FROM workspaces WHERE id = $1`, id)
	return scanWorkspacePg(row)
}

func (s *PostgresAuthStore) GetWorkspaceBySlug(ctx context.Context, slug string) (*platauth.Workspace, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, name, slug, description, logo_url, type, plan, stripe_customer_id, preferred_model, voice_profile_id, created_at, updated_at
		 FROM workspaces WHERE slug = $1`, slug)
	return scanWorkspacePg(row)
}

func (s *PostgresAuthStore) ListWorkspaces(ctx context.Context, userID string) ([]*platauth.Workspace, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT w.id, w.name, w.slug, w.description, w.logo_url, w.type, w.plan, w.stripe_customer_id, w.preferred_model, w.voice_profile_id, w.created_at, w.updated_at, wm.role, wm.joined_at,
		        EXISTS (SELECT 1 FROM workspace_members o
		                WHERE o.workspace_id = w.id AND o.role = 'owner' AND o.joined_at < wm.joined_at)
		 FROM workspaces w
		 JOIN workspace_members wm ON w.id = wm.workspace_id
		 WHERE wm.user_id = $1
		 ORDER BY w.name`, userID)
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	defer rows.Close()

	result := make([]*platauth.Workspace, 0)
	for rows.Next() {
		w, err := scanWorkspaceWithRolePg(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, w)
	}
	return result, rows.Err()
}

func (s *PostgresAuthStore) ListAllWorkspaces(ctx context.Context, limit, offset int) ([]*platauth.Workspace, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, slug, description, logo_url, type, plan, stripe_customer_id, preferred_model, voice_profile_id, created_at, updated_at
		 FROM workspaces
		 ORDER BY created_at DESC, id
		 LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list all workspaces: %w", err)
	}
	defer rows.Close()

	result := make([]*platauth.Workspace, 0)
	for rows.Next() {
		w, err := scanWorkspacePg(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, w)
	}
	return result, rows.Err()
}

// UpdateWorkspace saves everything of a workspace but its address, which
// ChangeAddress changes.
func (s *PostgresAuthStore) UpdateWorkspace(ctx context.Context, w *platauth.Workspace) error {
	w.UpdatedAt = time.Now().UTC()
	res, err := s.db.ExecContext(ctx,
		`UPDATE workspaces SET name=$1, description=$2, logo_url=$3, plan=$4, stripe_customer_id=$5, preferred_model=$6, voice_profile_id=$7, updated_at=$8 WHERE id=$9`,
		w.Name, w.Description, w.LogoURL, w.Plan, w.StripeCustomerID,
		w.PreferredModel, w.VoiceProfileID, w.UpdatedAt, w.ID)
	if err != nil {
		return fmt.Errorf("update workspace: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("workspace %s not found", w.ID)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Membership
// ---------------------------------------------------------------------------

func (s *PostgresAuthStore) AddMember(ctx context.Context, workspaceID, userID string, role platauth.Role) error {
	if !platauth.ValidRoles[role] {
		return refusal.Newf("invalid role: %s", role)
	}
	_, err := s.audited(ctx).ExecContext(ctx,
		`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES ($1, $2, $3, $4)`,
		workspaceID, userID, string(role), time.Now().UTC())
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok {
		switch pgErr.Code {
		case "23505": // unique_violation
			return refusal.New("already a member of the workspace")
		case "23503": // foreign_key_violation
			return refusal.New("no such workspace or user")
		}
	}
	if err != nil {
		return fmt.Errorf("add member: %w", err)
	}
	return nil
}

// RemoveMember removes a membership whose role is one of may, and never the
// last owner's, together with the member's roles in the workspace's projects.
// The conditions are part of the statement, so they hold against a concurrent
// change to the member's role.
func (s *PostgresAuthStore) RemoveMember(ctx context.Context, workspaceID, userID string, may []platauth.Role) error {
	res, err := s.audited(ctx).ExecContext(ctx,
		`WITH owners AS (`+lockOwners+`),
		 leaving AS (
			SELECT user_id FROM workspace_members
			WHERE workspace_id=$1 AND user_id=$2
			  AND role = ANY($3)
			  AND (role <> 'owner' OR (SELECT count(*) FROM owners) > 1)
			FOR UPDATE),
		 roles AS (
			DELETE FROM project_members
			WHERE workspace_id=$1 AND user_id IN (SELECT user_id FROM leaving))
		 DELETE FROM workspace_members
		 WHERE workspace_id=$1 AND user_id IN (SELECT user_id FROM leaving)`,
		workspaceID, userID, may)
	if err != nil {
		return fmt.Errorf("remove member: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return s.unchangedMember(ctx, workspaceID, userID, "", may)
	}
	return nil
}

// lockOwners selects the workspace's owners ($1 or the statement's workspace
// parameter) and locks their rows. Two changes that would each leave one owner
// run one after the other: the second re-reads the owners the first left.
const lockOwners = `SELECT user_id FROM workspace_members WHERE workspace_id = $1 AND role = 'owner' FOR UPDATE`

// unchangedMember explains a membership change that changed no row. Either
// the member is not one of the workspace's, or the role they have or the one
// they would get is not among may, or the change would leave the workspace with
// no owner. newRole is the role a role change sets, empty for a removal.
func (s *PostgresAuthStore) unchangedMember(ctx context.Context, workspaceID, userID string, newRole platauth.Role, may []platauth.Role) error {
	var role string
	err := s.db.QueryRowContext(ctx,
		`SELECT role FROM workspace_members WHERE workspace_id=$1 AND user_id=$2`,
		workspaceID, userID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("membership not found: %w", err)
	}
	if err != nil {
		return fmt.Errorf("read membership: %w", err)
	}
	for _, r := range []platauth.Role{platauth.Role(role), newRole} {
		switch {
		case r == "" || slices.Contains(may, r):
		case r == platauth.RoleOwner:
			return ErrOwnerOnly
		default:
			return ErrRoleBeyond
		}
	}
	return ErrLastOwner
}

// UpdateRole sets a member's workspace role. The role they have and the one
// they get are both among may, and the last owner keeps the role. The
// conditions are part of the statement, so they hold against a concurrent
// change to the member's role.
func (s *PostgresAuthStore) UpdateRole(ctx context.Context, workspaceID, userID string, role platauth.Role, may []platauth.Role) error {
	if !platauth.ValidRoles[role] {
		return refusal.Newf("invalid role: %s", role)
	}
	res, err := s.audited(ctx).ExecContext(ctx,
		`WITH owners AS (`+lockOwners+`)
		 UPDATE workspace_members SET role=$3
		 WHERE workspace_id=$1 AND user_id=$2
		   AND role = ANY($4) AND $3 = ANY($4)
		   AND (role <> 'owner' OR $3 = 'owner' OR (SELECT count(*) FROM owners) > 1)`,
		workspaceID, userID, string(role), may)
	if err != nil {
		return fmt.Errorf("update role: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return s.unchangedMember(ctx, workspaceID, userID, role, may)
	}
	return nil
}

// HandOver implements AuthStore. The owners are locked first, as in UpdateRole and
// RemoveMember, so of two changes at the same time the second one reads what the
// first one left.
func (s *PostgresAuthStore) HandOver(ctx context.Context, workspaceID string, h HandOver) error {
	if !platauth.ValidRoles[h.Role] || h.Role == platauth.RoleOwner {
		return refusal.Newf("invalid role: %s", h.Role)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin the hand-over: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	owners, err := ownersOf(ctx, tx, workspaceID)
	switch {
	case err != nil:
		return err
	case !slices.Contains(owners, h.From):
		return ErrOwnerOnly
	case slices.Contains(owners, h.To):
		return ErrAlreadyOwner
	}
	for _, change := range []struct {
		userID string
		role   platauth.Role
	}{{h.To, platauth.RoleOwner}, {h.From, h.Role}} {
		res, err := tx.ExecContext(ctx,
			`UPDATE workspace_members SET role=$3 WHERE workspace_id=$1 AND user_id=$2`,
			workspaceID, change.userID, string(change.role))
		if err != nil {
			return fmt.Errorf("hand over the workspace: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return fmt.Errorf("membership not found: %w", cmp.Or(err, sql.ErrNoRows))
		}
	}
	if len(h.ProjectRoles) > 0 {
		if _, err := tx.ExecContext(ctx,
			`UPDATE project_members SET role_id=$3 WHERE workspace_id=$1 AND user_id=$2 AND role_id = ANY($4)`,
			workspaceID, h.From, h.ProjectRole, h.ProjectRoles); err != nil {
			return fmt.Errorf("change the project roles of the former owner: %w", err)
		}
	}
	if err := auditoutbox.Commit(ctx, tx); err != nil {
		return fmt.Errorf("commit the hand-over: %w", err)
	}
	return nil
}

// ownersOf returns the owners of a workspace and locks their rows.
func ownersOf(ctx context.Context, tx *sql.Tx, workspaceID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, lockOwners, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("read the owners: %w", err)
	}
	defer rows.Close()
	var owners []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("read the owners: %w", err)
		}
		owners = append(owners, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the owners: %w", err)
	}
	return owners, nil
}

func (s *PostgresAuthStore) ListMembers(ctx context.Context, workspaceID string) ([]*platauth.Membership, error) {
	rows, err := s.reads().QueryContext(ctx,
		`SELECT workspace_id, user_id, role, joined_at
		 FROM workspace_members WHERE workspace_id = $1
		 ORDER BY joined_at`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}
	defer rows.Close()

	result := make([]*platauth.Membership, 0)
	for rows.Next() {
		m, err := scanMembershipPg(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, m)
	}
	return result, rows.Err()
}

func (s *PostgresAuthStore) GetMembership(ctx context.Context, workspaceID, userID string) (*platauth.Membership, error) {
	row := s.reads().QueryRowContext(ctx,
		`SELECT workspace_id, user_id, role, joined_at
		 FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`,
		workspaceID, userID)
	return scanMembershipPg(row)
}

// ---------------------------------------------------------------------------
// Unclaimed Projects
// ---------------------------------------------------------------------------

func (s *PostgresAuthStore) CreateUnclaimedProject(ctx context.Context, projectID, claimTokenHash, name, sourceLoc, targetLocs string, expiresAt time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO unclaimed_projects (project_id, claim_token, name, default_source_language, target_languages, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		projectID, claimTokenHash, name, sourceLoc, targetLocs, expiresAt)
	if err != nil {
		return fmt.Errorf("insert unclaimed project: %w", err)
	}
	return nil
}

func (s *PostgresAuthStore) GetUnclaimedByToken(ctx context.Context, claimTokenHash string) (*platauth.UnclaimedProject, error) {
	var p platauth.UnclaimedProject
	err := s.db.QueryRowContext(ctx,
		`SELECT project_id, claim_token, name, default_source_language, target_languages, created_at, expires_at
		 FROM unclaimed_projects WHERE claim_token = $1`, claimTokenHash).
		Scan(&p.ProjectID, &p.ClaimToken, &p.Name, &p.DefaultSourceLanguage, &p.TargetLanguages, &p.CreatedAt, &p.ExpiresAt)
	if err != nil {
		return nil, fmt.Errorf("get unclaimed project: %w", err)
	}
	return &p, nil
}

func (s *PostgresAuthStore) DeleteUnclaimed(ctx context.Context, projectID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM unclaimed_projects WHERE project_id = $1`, projectID)
	if err != nil {
		return fmt.Errorf("delete unclaimed project: %w", err)
	}
	return nil
}

func (s *PostgresAuthStore) DeleteExpiredUnclaimed(ctx context.Context, projectID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM unclaimed_projects WHERE project_id = $1 AND expires_at < NOW()`, projectID)
	if err != nil {
		return fmt.Errorf("delete expired unclaimed project: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Invitations
// ---------------------------------------------------------------------------

func (s *PostgresAuthStore) CreateInvite(ctx context.Context, inv *platauth.Invite) error {
	if inv.ID == "" {
		inv.ID = id.New()
	}
	if inv.CreatedAt.IsZero() {
		inv.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO workspace_invites (id, workspace_id, code, email, role, max_uses, use_count, created_by, expires_at, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		inv.ID, inv.WorkspaceID, inv.Code, inv.Email, string(inv.Role),
		inv.MaxUses, inv.UseCount, inv.CreatedBy,
		inv.ExpiresAt, inv.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert invite: %w", err)
	}
	return nil
}

func (s *PostgresAuthStore) GetInviteByCode(ctx context.Context, code string) (*platauth.Invite, error) {
	var inv platauth.Invite
	var role string
	err := s.db.QueryRowContext(ctx,
		`SELECT id, workspace_id, code, email, role, max_uses, use_count, created_by, expires_at, created_at
		 FROM workspace_invites WHERE code = $1`, code).
		Scan(&inv.ID, &inv.WorkspaceID, &inv.Code, &inv.Email, &role,
			&inv.MaxUses, &inv.UseCount, &inv.CreatedBy, &inv.ExpiresAt, &inv.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("get invite: %w", err)
	}
	inv.Role = platauth.Role(role)
	return &inv, nil
}

func (s *PostgresAuthStore) ListInvites(ctx context.Context, workspaceID string) ([]*platauth.Invite, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_id, code, email, role, max_uses, use_count, created_by, expires_at, created_at
		 FROM workspace_invites WHERE workspace_id = $1
		 ORDER BY created_at DESC`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list invites: %w", err)
	}
	defer rows.Close()

	result := make([]*platauth.Invite, 0)
	for rows.Next() {
		var inv platauth.Invite
		var role string
		if err := rows.Scan(&inv.ID, &inv.WorkspaceID, &inv.Code, &inv.Email, &role,
			&inv.MaxUses, &inv.UseCount, &inv.CreatedBy, &inv.ExpiresAt, &inv.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan invite: %w", err)
		}
		inv.Role = platauth.Role(role)
		result = append(result, &inv)
	}
	return result, rows.Err()
}

func (s *PostgresAuthStore) IncrementInviteUseCount(ctx context.Context, inviteID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE workspace_invites SET use_count = use_count + 1 WHERE id = $1`, inviteID)
	if err != nil {
		return fmt.Errorf("increment invite use count: %w", err)
	}
	return nil
}

// DeleteInvite removes an invitation of workspaceID. An invitation that does
// not exist, or belongs to another workspace, is ErrInviteNotFound.
func (s *PostgresAuthStore) DeleteInvite(ctx context.Context, workspaceID, inviteID string) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM workspace_invites WHERE id = $1 AND workspace_id = $2`, inviteID, workspaceID)
	if err != nil {
		return fmt.Errorf("delete invite: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("delete invite: %w", err)
	} else if n == 0 {
		return ErrInviteNotFound
	}
	return nil
}

// ---------------------------------------------------------------------------
// Refresh Tokens
// ---------------------------------------------------------------------------

func (s *PostgresAuthStore) StoreRefreshToken(ctx context.Context, userID, tokenHash string, expiresAt time.Time) (string, error) {
	tokenID := id.New()
	now := time.Now().UTC()
	// A freshly stored token opens a new rotation family (family_id = its own id).
	// Successors minted by RotateRefreshToken inherit this family_id, which names the
	// sign-in.
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO refresh_tokens (id, user_id, token_hash, family_id, expires_at, created_at)
		 VALUES ($1, $2, $3, $1, $4, $5)`,
		tokenID, userID, tokenHash, expiresAt, now)
	if err != nil {
		return "", fmt.Errorf("insert refresh token: %w", err)
	}
	return tokenID, nil
}

// SessionStands reports whether the sign-in sessionID holds a refresh token
// that can still be redeemed. The rotated tokens of a sign-in keep its id as
// their family.
func (s *PostgresAuthStore) SessionStands(ctx context.Context, sessionID string) (bool, error) {
	var stands bool
	err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM refresh_tokens
		  WHERE family_id = $1 AND consumed_at IS NULL AND expires_at > $2)`, sessionID, time.Now()).Scan(&stands)
	if err != nil {
		return false, fmt.Errorf("read the sign-in: %w", err)
	}
	return stands, nil
}

// RefreshReuseGrace is how long after a refresh token's rotation a second
// presentation of the same token counts as a concurrent refresh, not reuse.
// The CLI, the kapi-bowrain plugin and the desktop app share one sign-in, so
// one refresh-token family; two of them can refresh the same token in the same
// instant. Within the window RotateRefreshToken mints a sibling successor and
// leaves the family intact. Outside it, the presentation is reuse and revokes
// the family.
const RefreshReuseGrace = 30 * time.Second

// RefreshReuseSiblingCap bounds the successors a consumed token can have within
// RefreshReuseGrace. RotateRefreshToken counts the family's other tokens
// created at or after the consumed token's consumed_at; when that count has
// reached the cap, a further presentation is reuse and revokes the family.
const RefreshReuseSiblingCap = 3

// RotateRefreshToken atomically consumes the presented refresh token and mints
// its successor in the same family. A consumed token presented again within
// RefreshReuseGrace of its consumption gets a sibling successor, up to
// RefreshReuseSiblingCap; any other presentation of a consumed token revokes
// the whole family (see ErrRefreshTokenReuse). All work happens in one
// transaction with SELECT ... FOR UPDATE, so concurrent presentations of the
// same token run one after the other, and each sees the rows the previous one
// committed.
func (s *PostgresAuthStore) RotateRefreshToken(ctx context.Context, presentedHash, newTokenHash string, newExpiresAt time.Time) (userID, sessionID string, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", "", fmt.Errorf("begin rotate refresh token: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var (
		rowID      string
		familyID   string
		expiresAt  time.Time
		consumedAt sql.NullTime
	)
	err = tx.QueryRowContext(ctx,
		`SELECT id, user_id, family_id, expires_at, consumed_at
		   FROM refresh_tokens WHERE token_hash = $1 FOR UPDATE`,
		presentedHash).Scan(&rowID, &userID, &familyID, &expiresAt, &consumedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrRefreshTokenInvalid
	}
	if err != nil {
		return "", "", fmt.Errorf("lookup refresh token: %w", err)
	}

	// The database clock stamps consumed_at and created_at, so the grace
	// comparison reads the same clock. clock_timestamp() is read after the row
	// lock is held; NOW() is the transaction's start time, which for a waiting
	// presentation is earlier than the consumed_at it waited for.
	var dbNow time.Time
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&dbNow); err != nil {
		return "", "", fmt.Errorf("read database clock: %w", err)
	}

	if consumedAt.Valid {
		return rotateConsumedRefreshToken(ctx, tx, consumedRefreshToken{
			id:         rowID,
			userID:     userID,
			familyID:   familyID,
			expiresAt:  expiresAt,
			consumedAt: consumedAt.Time,
		}, dbNow, newTokenHash, newExpiresAt)
	}

	// Expired: consume it and reject.
	if time.Now().After(expiresAt) {
		if _, derr := tx.ExecContext(ctx, `DELETE FROM refresh_tokens WHERE id = $1`, rowID); derr != nil {
			return "", "", fmt.Errorf("delete expired refresh token: %w", derr)
		}
		if derr := tx.Commit(); derr != nil {
			return "", "", fmt.Errorf("commit expired deletion: %w", derr)
		}
		return "", "", ErrRefreshTokenInvalid
	}

	// Mark the presented token consumed and insert its successor in the family.
	if _, err := tx.ExecContext(ctx,
		`UPDATE refresh_tokens SET consumed_at = $2 WHERE id = $1`, rowID, dbNow); err != nil {
		return "", "", fmt.Errorf("mark refresh token consumed: %w", err)
	}
	if err := insertRefreshSuccessor(ctx, tx, userID, newTokenHash, familyID, newExpiresAt, dbNow); err != nil {
		return "", "", err
	}
	if err := tx.Commit(); err != nil {
		return "", "", fmt.Errorf("commit refresh token rotation: %w", err)
	}
	return userID, familyID, nil
}

// consumedRefreshToken is the locked row of a refresh token that was already
// rotated, as RotateRefreshToken read it.
type consumedRefreshToken struct {
	id         string
	userID     string
	familyID   string
	expiresAt  time.Time
	consumedAt time.Time
}

// rotateConsumedRefreshToken handles a second presentation of a consumed token
// inside RotateRefreshToken's transaction. Within RefreshReuseGrace and under
// RefreshReuseSiblingCap it mints a sibling successor and returns the user id.
// An expired token within the window is invalid and changes nothing. Any other
// presentation is reuse: it deletes the family and returns
// ErrRefreshTokenReuse.
func rotateConsumedRefreshToken(ctx context.Context, tx *sql.Tx, tok consumedRefreshToken, dbNow time.Time, newTokenHash string, newExpiresAt time.Time) (userID, sessionID string, err error) {
	withinGrace := dbNow.Sub(tok.consumedAt) <= RefreshReuseGrace
	if withinGrace && time.Now().After(tok.expiresAt) {
		return "", "", ErrRefreshTokenInvalid
	}

	if withinGrace {
		// The consumed token is left out by id. StoreRefreshToken stamps its
		// created_at with the server's clock and consumed_at comes from the
		// database's, so with the server ahead the token would otherwise count
		// as created after its own consumption.
		var successors int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM refresh_tokens WHERE family_id = $1 AND created_at >= $2 AND id <> $3`,
			tok.familyID, tok.consumedAt, tok.id).Scan(&successors); err != nil {
			return "", "", fmt.Errorf("count refresh token successors: %w", err)
		}
		if successors < RefreshReuseSiblingCap {
			if err := insertRefreshSuccessor(ctx, tx, tok.userID, newTokenHash, tok.familyID, newExpiresAt, dbNow); err != nil {
				return "", "", err
			}
			if err := tx.Commit(); err != nil {
				return "", "", fmt.Errorf("commit refresh token grace rotation: %w", err)
			}
			slog.InfoContext(ctx, "refresh token presented again within the reuse grace window; sibling successor issued",
				"family_id", tok.familyID, "successors", successors+1)
			return tok.userID, tok.familyID, nil
		}
	}

	// Reuse: the legitimate client already rotated this token, so the
	// presentation is a replay. Revoke the entire family so a stolen token, and
	// any successor derived from it, is invalidated.
	if _, err := tx.ExecContext(ctx, `DELETE FROM refresh_tokens WHERE family_id = $1`, tok.familyID); err != nil {
		return "", "", fmt.Errorf("revoke reused token family: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", "", fmt.Errorf("commit family revocation: %w", err)
	}
	return "", "", ErrRefreshTokenReuse
}

// insertRefreshSuccessor inserts a refresh token into an existing family.
func insertRefreshSuccessor(ctx context.Context, tx *sql.Tx, userID, tokenHash, familyID string, expiresAt, createdAt time.Time) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO refresh_tokens (id, user_id, token_hash, family_id, expires_at, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		id.New(), userID, tokenHash, familyID, expiresAt, createdAt); err != nil {
		return fmt.Errorf("insert rotated refresh token: %w", err)
	}
	return nil
}

func (s *PostgresAuthStore) ValidateRefreshTokenByHash(ctx context.Context, tokenHash string) (string, error) {
	var id, userID string
	var expiresAt time.Time
	err := s.db.QueryRowContext(ctx,
		`SELECT id, user_id, expires_at FROM refresh_tokens WHERE token_hash = $1`, tokenHash).
		Scan(&id, &userID, &expiresAt)
	if err != nil {
		return "", fmt.Errorf("refresh token not found: %w", err)
	}

	if time.Now().After(expiresAt) {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM refresh_tokens WHERE id = $1`, id); err != nil {
			slog.Warn("failed to delete expired refresh token", "id", id, "error", err)
		}
		return "", errors.New("refresh token expired")
	}

	// Single-use: delete after successful validation (token rotation).
	if _, err := s.db.ExecContext(ctx, `DELETE FROM refresh_tokens WHERE id = $1`, id); err != nil {
		slog.Warn("failed to delete consumed refresh token", "id", id, "error", err)
	}
	return userID, nil
}

func (s *PostgresAuthStore) RevokeRefreshToken(ctx context.Context, tokenID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM refresh_tokens WHERE id = $1`, tokenID)
	if err != nil {
		return fmt.Errorf("revoke refresh token: %w", err)
	}
	return nil
}

func (s *PostgresAuthStore) RevokeUserRefreshTokens(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM refresh_tokens WHERE user_id = $1`, userID)
	if err != nil {
		return fmt.Errorf("revoke user refresh tokens: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// API Tokens
// ---------------------------------------------------------------------------

func (s *PostgresAuthStore) CreateAPIToken(ctx context.Context, token *platauth.APIToken, tokenHash string) error {
	if token.ID == "" {
		token.ID = id.New()
	}
	if token.CreatedAt.IsZero() {
		token.CreatedAt = time.Now().UTC()
	}
	if token.Scopes == "" {
		token.Scopes = `["*"]`
	}
	if err := platauth.ValidateToolName(token.ToolName); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO api_tokens (id, user_id, workspace_id, name, tool_name, token_hash, token_prefix, scopes, expires_at, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		token.ID, token.UserID, token.WorkspaceID, token.Name, token.ToolName, tokenHash,
		token.TokenPrefix, token.Scopes, token.ExpiresAt, token.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert api token: %w", err)
	}
	return nil
}

func (s *PostgresAuthStore) GetAPITokenByHash(ctx context.Context, tokenHash string) (*platauth.APIToken, error) {
	var tok platauth.APIToken
	err := s.db.QueryRowContext(ctx,
		`SELECT id, user_id, workspace_id, name, tool_name, token_prefix, scopes, last_used_at, expires_at, created_at
		 FROM api_tokens WHERE token_hash = $1`, tokenHash).
		Scan(&tok.ID, &tok.UserID, &tok.WorkspaceID, &tok.Name, &tok.ToolName, &tok.TokenPrefix,
			&tok.Scopes, &tok.LastUsedAt, &tok.ExpiresAt, &tok.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("get api token: %w", err)
	}
	if tok.IsTool() {
		tok.IssuedBy = tok.UserID
	}
	return &tok, nil
}

// GetAPITokenByID returns the token with id. A deleted token is not found.
func (s *PostgresAuthStore) GetAPITokenByID(ctx context.Context, id string) (*platauth.APIToken, error) {
	var tok platauth.APIToken
	err := s.reads().QueryRowContext(ctx,
		`SELECT id, user_id, workspace_id, name, tool_name, token_prefix, scopes, last_used_at, expires_at, created_at
		 FROM api_tokens WHERE id = $1`, id).
		Scan(&tok.ID, &tok.UserID, &tok.WorkspaceID, &tok.Name, &tok.ToolName, &tok.TokenPrefix,
			&tok.Scopes, &tok.LastUsedAt, &tok.ExpiresAt, &tok.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("get api token: %w", err)
	}
	if tok.IsTool() {
		tok.IssuedBy = tok.UserID
	}
	return &tok, nil
}

// ListAPITokens lists a workspace's tokens, newest first, each with the
// display name of the member it belongs to as IssuerName.
func (s *PostgresAuthStore) ListAPITokens(ctx context.Context, workspaceID string) ([]*platauth.APIToken, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT t.id, t.user_id, t.workspace_id, t.name, t.tool_name, t.token_prefix, t.scopes,
		        t.last_used_at, t.expires_at, t.created_at, COALESCE(NULLIF(u.name, ''), u.email, '')
		 FROM api_tokens t LEFT JOIN users u ON u.id = t.user_id
		 WHERE t.workspace_id = $1
		 ORDER BY t.created_at DESC`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list api tokens: %w", err)
	}
	defer rows.Close()

	result := make([]*platauth.APIToken, 0)
	for rows.Next() {
		var tok platauth.APIToken
		if err := rows.Scan(&tok.ID, &tok.UserID, &tok.WorkspaceID, &tok.Name, &tok.ToolName, &tok.TokenPrefix,
			&tok.Scopes, &tok.LastUsedAt, &tok.ExpiresAt, &tok.CreatedAt, &tok.IssuerName); err != nil {
			return nil, fmt.Errorf("scan api token: %w", err)
		}
		if tok.IsTool() {
			tok.IssuedBy = tok.UserID
		}
		result = append(result, &tok)
	}
	return result, rows.Err()
}

func (s *PostgresAuthStore) DeleteAPIToken(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM api_tokens WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete api token: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("api token %s not found: %w", id, sql.ErrNoRows)
	}
	return nil
}

func (s *PostgresAuthStore) UpdateAPITokenLastUsed(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE api_tokens SET last_used_at = NOW() WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("update api token last used: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Role Templates
// ---------------------------------------------------------------------------

func (s *PostgresAuthStore) CreateRoleTemplate(ctx context.Context, rt *platauth.RoleTemplate) error {
	if rt.ID == "" {
		rt.ID = id.New()
	}
	now := time.Now().UTC()
	if rt.CreatedAt.IsZero() {
		rt.CreatedAt = now
	}
	rt.UpdatedAt = now
	_, err := s.audited(ctx).ExecContext(ctx,
		`INSERT INTO role_templates (id, workspace_id, name, display_name, description, permissions, is_builtin, position, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		rt.ID, rt.WorkspaceID, rt.Name, rt.DisplayName, rt.Description,
		int64(rt.Permissions), rt.IsBuiltin, rt.Position, rt.CreatedAt, rt.UpdatedAt)
	if err != nil {
		return fmt.Errorf("insert role template: %w", err)
	}
	return nil
}

func (s *PostgresAuthStore) GetRoleTemplate(ctx context.Context, workspaceID, roleID string) (*platauth.RoleTemplate, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, workspace_id, name, display_name, description, permissions, is_builtin, position, created_at, updated_at
		 FROM role_templates WHERE workspace_id = $1 AND id = $2`, workspaceID, roleID)
	return scanRoleTemplatePg(row)
}

func (s *PostgresAuthStore) ListRoleTemplates(ctx context.Context, workspaceID string) ([]*platauth.RoleTemplate, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_id, name, display_name, description, permissions, is_builtin, position, created_at, updated_at
		 FROM role_templates WHERE workspace_id = $1`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list role templates: %w", err)
	}
	defer rows.Close()

	result := make([]*platauth.RoleTemplate, 0)
	for rows.Next() {
		rt, err := scanRoleTemplatePg(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, rt)
	}
	platauth.SortRoleTemplates(result)
	return result, rows.Err()
}

func (s *PostgresAuthStore) UpdateRoleTemplate(ctx context.Context, workspaceID, roleID string, change func(rt *platauth.RoleTemplate, projects []string) error) (*platauth.RoleTemplate, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("update role template: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	rt, err := scanRoleTemplatePg(tx.QueryRowContext(ctx,
		`SELECT id, workspace_id, name, display_name, description, permissions, is_builtin, position, created_at, updated_at
		 FROM role_templates WHERE workspace_id = $1 AND id = $2 FOR UPDATE`, workspaceID, roleID))
	if err != nil {
		return nil, err
	}
	var projects []string
	err = roleInUse(ctx, tx, workspaceID, roleID, nil)
	if used, ok := errors.AsType[*RoleInUseError](err); ok {
		projects = used.Projects()
	} else if err != nil {
		return nil, err
	}
	if err := change(rt, projects); err != nil {
		return nil, err
	}
	rt.UpdatedAt = time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`UPDATE role_templates SET name=$1, display_name=$2, description=$3, permissions=$4, position=$5, updated_at=$6
		 WHERE workspace_id=$7 AND id=$8`,
		rt.Name, rt.DisplayName, rt.Description, int64(rt.Permissions), rt.Position, rt.UpdatedAt,
		workspaceID, roleID); err != nil {
		return nil, fmt.Errorf("update role template: %w", err)
	}
	if err := auditoutbox.Commit(ctx, tx); err != nil {
		return nil, fmt.Errorf("update role template: %w", err)
	}
	return rt, nil
}

// DeleteRoleTemplate locks the role before it counts what names it. A statement
// that gives somebody a role selects it FOR KEY SHARE, so whichever comes second
// waits: a deletion then counts what was given, and a role that is gone is not
// given (ErrRoleGone). Every path locks the role first and a membership after
// it.
func (s *PostgresAuthStore) DeleteRoleTemplate(ctx context.Context, workspaceID, roleID string, gone []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("delete role template: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var builtin bool
	err = tx.QueryRowContext(ctx,
		`SELECT is_builtin FROM role_templates WHERE workspace_id=$1 AND id=$2 FOR UPDATE`, workspaceID, roleID).Scan(&builtin)
	if errors.Is(err, sql.ErrNoRows) || builtin {
		return ErrRoleNotCustom
	}
	if err != nil {
		return fmt.Errorf("delete role template: %w", err)
	}
	if err := roleInUse(ctx, tx, workspaceID, roleID, gone); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM role_templates WHERE workspace_id=$1 AND id=$2`, workspaceID, roleID); err != nil {
		return fmt.Errorf("delete role template: %w", err)
	}
	if err := auditoutbox.Commit(ctx, tx); err != nil {
		return fmt.Errorf("delete role template: %w", err)
	}
	return nil
}

// roleInUse is a *RoleInUseError when a membership or a binding on a project
// other than those in gone names the role.
func roleInUse(ctx context.Context, tx storage.Runner, workspaceID, roleID string, gone []string) error {
	if gone == nil {
		gone = []string{}
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT 'members', project_id, count(*) FROM project_members
		 WHERE workspace_id=$1 AND role_id=$2 AND project_id <> ALL($3) GROUP BY project_id
		 UNION ALL
		 SELECT 'bindings', project_id, count(*) FROM group_role_bindings
		 WHERE workspace_id=$1 AND role_id=$2 AND project_id <> ALL($3) GROUP BY project_id`,
		workspaceID, roleID, gone)
	if err != nil {
		return fmt.Errorf("count the uses of a role: %w", err)
	}
	defer rows.Close()
	uses := &RoleInUseError{Members: map[string]int{}, Bindings: map[string]int{}}
	for rows.Next() {
		var kind, project string
		var n int
		if err := rows.Scan(&kind, &project, &n); err != nil {
			return fmt.Errorf("count the uses of a role: %w", err)
		}
		if kind == "members" {
			uses.Members[project] = n
		} else {
			uses.Bindings[project] = n
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("count the uses of a role: %w", err)
	}
	if len(uses.Members)+len(uses.Bindings) > 0 {
		return uses
	}
	return nil
}

func (s *PostgresAuthStore) SeedDefaultRoleTemplates(ctx context.Context, workspaceID string) error {
	for _, def := range platauth.DefaultRoleTemplates {
		rt := def // copy
		rt.ID = id.New()
		rt.WorkspaceID = workspaceID
		if err := s.CreateRoleTemplate(ctx, &rt); err != nil {
			return fmt.Errorf("seed role template %s: %w", def.Name, err)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Project Membership
// ---------------------------------------------------------------------------

func (s *PostgresAuthStore) AddProjectMember(ctx context.Context, pm *platauth.ProjectMembership) error {
	if pm.CreatedAt.IsZero() {
		pm.CreatedAt = time.Now().UTC()
	}
	langs := "[]"
	if len(pm.Languages) > 0 {
		langs = marshalLanguages(pm.Languages)
	}
	// A membership is billed to the workspace whose content it governs unless the
	// caller says otherwise, which nothing does yet. See
	// ProjectMembership.BilledToWorkspaceID.
	billedTo := pm.BilledToWorkspaceID
	if billedTo == "" {
		billedTo = pm.WorkspaceID
	}
	res, err := s.audited(ctx).ExecContext(ctx,
		`INSERT INTO project_members (project_id, user_id, role_id, workspace_id, languages, coordinates, billed_to_workspace_id, created_at)
		 SELECT $1, $2, id, workspace_id, $5, $6, $7, $8::timestamptz
		 FROM role_templates WHERE workspace_id = $4 AND id = $3 FOR KEY SHARE`,
		pm.ProjectID, pm.UserID, pm.RoleID, pm.WorkspaceID, langs,
		platauth.MarshalCoordinates(pm.Coordinates), billedTo, pm.CreatedAt)
	if err != nil {
		return fmt.Errorf("add project member: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("add project member: %w", ErrRoleGone)
	}
	pm.BilledToWorkspaceID = billedTo
	return nil
}

func (s *PostgresAuthStore) GetProjectMembership(ctx context.Context, projectID, userID string) (*platauth.ProjectMembership, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT project_id, user_id, role_id, workspace_id, languages, coordinates, billed_to_workspace_id, created_at
		 FROM project_members WHERE project_id = $1 AND user_id = $2`, projectID, userID)
	return scanProjectMemberPg(row)
}

func (s *PostgresAuthStore) ListProjectMembers(ctx context.Context, projectID string) ([]*platauth.ProjectMembership, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT project_id, user_id, role_id, workspace_id, languages, coordinates, billed_to_workspace_id, created_at
		 FROM project_members WHERE project_id = $1
		 ORDER BY created_at`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list project members: %w", err)
	}
	defer rows.Close()

	result := make([]*platauth.ProjectMembership, 0)
	for rows.Next() {
		pm, err := scanProjectMemberPg(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, pm)
	}
	return result, rows.Err()
}

func (s *PostgresAuthStore) UpdateProjectMember(ctx context.Context, pm *platauth.ProjectMembership, may platauth.GrantJudge) error {
	langs := "[]"
	if len(pm.Languages) > 0 {
		langs = marshalLanguages(pm.Languages)
	}
	err := s.changeProjectMember(ctx, pm, may, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`UPDATE project_members SET role_id=$3, languages=$4, coordinates=$5 WHERE project_id=$1 AND user_id=$2`,
			pm.ProjectID, pm.UserID, pm.RoleID, langs, platauth.MarshalCoordinates(pm.Coordinates))
		return err
	})
	if err != nil {
		return fmt.Errorf("update project member: %w", err)
	}
	return nil
}

func (s *PostgresAuthStore) RemoveProjectMember(ctx context.Context, projectID, userID string, may platauth.GrantJudge, after StandingJudge) error {
	member := &platauth.ProjectMembership{ProjectID: projectID, UserID: userID}
	err := s.changeProjectMember(ctx, member, may, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM project_members WHERE project_id=$1 AND user_id=$2`, projectID, userID); err != nil {
			return err
		}
		return s.judgeStanding(ctx, tx, after)
	})
	if err != nil {
		return fmt.Errorf("remove project member: %w", err)
	}
	return nil
}

// judgeStanding has after judge the permissions as they stand in tx.
func (s *PostgresAuthStore) judgeStanding(ctx context.Context, tx *sql.Tx, after StandingJudge) error {
	if after == nil {
		return nil
	}
	return after(ctx, s.Bind(tx))
}

// changeProjectMember makes a change to one membership and writes the staged
// audit events with it. pm names the membership and the role it gets, none for a
// removal. It locks that role, then the membership, and has may judge what the
// membership grants, so a change to it that commits in between is judged as
// well.
func (s *PostgresAuthStore) changeProjectMember(ctx context.Context, pm *platauth.ProjectMembership, may platauth.GrantJudge, change func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if pm.RoleID != "" {
		var id string
		err := tx.QueryRowContext(ctx,
			`SELECT id FROM role_templates WHERE workspace_id = $1 AND id = $2 FOR KEY SHARE`, pm.WorkspaceID, pm.RoleID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrRoleGone
		}
		if err != nil {
			return fmt.Errorf("read the role: %w", err)
		}
	}
	var workspaceID, roleID, langs, coords string
	err = tx.QueryRowContext(ctx,
		`SELECT workspace_id, role_id, languages, coordinates FROM project_members
		 WHERE project_id = $1 AND user_id = $2 FOR UPDATE`, pm.ProjectID, pm.UserID).
		Scan(&workspaceID, &roleID, &langs, &coords)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("project membership not found: %w", err)
	}
	if err != nil {
		return fmt.Errorf("read the membership: %w", err)
	}
	if may != nil {
		// The role is read on its own once the row is locked: a join would
		// answer for the role the row named before the lock was free.
		var perms int64
		err = tx.QueryRowContext(ctx,
			`SELECT permissions FROM role_templates WHERE workspace_id = $1 AND id = $2`, workspaceID, roleID).Scan(&perms)
		switch {
		case err == nil:
			if err := may(storedGrant(platauth.Permission(perms), langs, coords)); err != nil {
				return err
			}
		case !errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("read the member's role: %w", err)
		}
	}
	if err := change(tx); err != nil {
		return err
	}
	return auditoutbox.Commit(ctx, tx)
}

// storedGrant is what a stored membership grants. A scope that does not parse
// is read as no scope, the widest there is: only someone who holds the whole
// project may then change the row, which is what repairs it.
func storedGrant(perms platauth.Permission, languages, coordinates string) platauth.ResolvedPermission {
	g := platauth.ResolvedPermission{Permissions: perms}
	if langs, err := parseLanguages(languages); err == nil {
		g.Languages = langs
	}
	if region, err := platauth.ParseStoredCoordinates(coordinates); err == nil {
		g.Coordinates = platauth.CoordinateReach{}.Add(region)
	}
	return g
}

// ResolveProjectPermissions unions a user's direct membership of a project with
// any group-role bindings they have on it. A user with only a group binding
// still resolves. No grant is sql.ErrNoRows.
func (s *PostgresAuthStore) ResolveProjectPermissions(ctx context.Context, projectID, userID string) (*platauth.ResolvedPermission, error) {
	grants, err := s.projectGrants(ctx, userID, projectID)
	if err != nil {
		return nil, fmt.Errorf("resolve project permissions: %w", err)
	}
	g, ok := grants[projectID]
	if !ok {
		return nil, fmt.Errorf("resolve project permissions: %w", sql.ErrNoRows)
	}
	if g.Err != nil {
		return nil, fmt.Errorf("resolve project permissions: %w", g.Err)
	}
	return g.Granted, nil
}

// ListProjectGrants returns what ResolveProjectPermissions resolves for a
// user, for every project that grants them something, in one read.
func (s *PostgresAuthStore) ListProjectGrants(ctx context.Context, userID string) (map[string]platauth.ProjectGrant, error) {
	grants, err := s.projectGrants(ctx, userID, "")
	if err != nil {
		return nil, fmt.Errorf("list project grants: %w", err)
	}
	return grants, nil
}

// projectGrants reads a user's grants on one project, or on every project for
// an empty projectID.
func (s *PostgresAuthStore) projectGrants(ctx context.Context, userID, projectID string) (map[string]platauth.ProjectGrant, error) {
	args, memberOf, boundTo := []any{userID}, "", ""
	if projectID != "" {
		args, memberOf, boundTo = append(args, projectID), " AND pm.project_id = $2", " AND grb.project_id = $2"
	}
	rows, err := s.reads().QueryContext(ctx,
		`SELECT 'project_members', '', pm.workspace_id, pm.project_id, rt.permissions, pm.languages, pm.coordinates
		 FROM project_members pm
		 JOIN role_templates rt ON rt.workspace_id = pm.workspace_id AND rt.id = pm.role_id
		 WHERE pm.user_id = $1`+memberOf+`
		 UNION ALL
		 SELECT 'group_role_bindings', grb.id, grb.workspace_id, grb.project_id, rt.permissions, grb.languages, grb.coordinates
		 FROM group_role_bindings grb
		 JOIN group_members gm ON gm.group_id = grb.group_id
		 JOIN role_templates rt ON rt.workspace_id = grb.workspace_id AND rt.id = grb.role_id
		 WHERE gm.user_id = $1`+boundTo+`
		 ORDER BY 1 DESC, 2`, args...) // the membership first, then the bindings by id
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	unions := map[string]*grantUnion{}
	for rows.Next() {
		var p int64
		var table, bindingID, workspace, project, langsStr, coordsStr string
		if err := rows.Scan(&table, &bindingID, &workspace, &project, &p, &langsStr, &coordsStr); err != nil {
			return nil, fmt.Errorf("scan project permissions: %w", err)
		}
		u := unions[project]
		if u == nil {
			u = &grantUnion{workspace: workspace}
			unions[project] = u
		}
		if column, err := u.add(platauth.Permission(p), langsStr, coordsStr); err != nil && u.err == nil {
			e := &platauth.ScopeUnreadableError{Table: table, Column: column, ProjectID: project, Err: err}
			if table == "project_members" {
				e.UserID = userID
			} else {
				e.BindingID = bindingID
			}
			u.err = e
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate project permissions: %w", err)
	}
	out := make(map[string]platauth.ProjectGrant, len(unions))
	for project, u := range unions {
		out[project] = u.grant()
	}
	return out, nil
}

// grantUnion adds up a user's grants on one project. Languages and regions
// union across the sources: two narrow memberships add up, and a source that
// names none opens every language, or the whole space.
type grantUnion struct {
	workspace    string
	perms        platauth.Permission
	languages    []string
	allLanguages bool
	reach        platauth.CoordinateReach
	err          error
}

// add adds one source. For a scope that does not parse it returns the column
// that holds it.
func (u *grantUnion) add(perms platauth.Permission, languages, coordinates string) (string, error) {
	u.perms |= perms
	coords, err := platauth.ParseStoredCoordinates(coordinates)
	if err != nil {
		return "coordinates", err
	}
	u.reach = u.reach.Add(coords)
	langs, err := parseLanguages(languages)
	if err != nil {
		return "languages", err
	}
	if len(langs) == 0 {
		u.allLanguages = true
	}
	for _, l := range langs {
		if !slices.Contains(u.languages, l) {
			u.languages = append(u.languages, l)
		}
	}
	return "", nil
}

func (u *grantUnion) grant() platauth.ProjectGrant {
	if u.err != nil {
		return platauth.ProjectGrant{WorkspaceID: u.workspace, Err: u.err}
	}
	g := &platauth.ResolvedPermission{Permissions: u.perms, Languages: u.languages, Coordinates: u.reach}
	if u.allLanguages {
		g.Languages = nil
	}
	if u.reach.Unconstrained() {
		g.Coordinates = nil
	}
	return platauth.ProjectGrant{WorkspaceID: u.workspace, Granted: g}
}

// ---------------------------------------------------------------------------
// Shared helpers
// ---------------------------------------------------------------------------

// scanner is an alias for storage.Scanner, satisfied by *sql.Row and *sql.Rows.
type scanner = storage.Scanner

// ---------------------------------------------------------------------------
// Scan helpers (PostgreSQL, which uses time.Time directly for TIMESTAMPTZ)
// ---------------------------------------------------------------------------

func scanUserPg(row scanner) (*platauth.User, error) {
	var u platauth.User
	err := row.Scan(&u.ID, &u.Email, &u.Name, &u.AvatarURL, &u.OIDCIssuer, &u.OIDCSub, &u.OnboardedAt, &u.Locale, &u.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("scan user: %w", err)
	}
	return &u, nil
}

func scanWorkspacePg(row scanner) (*platauth.Workspace, error) {
	var w platauth.Workspace
	var wsType string
	var stripeCustomerID *string
	err := row.Scan(&w.ID, &w.Name, &w.Slug, &w.Description, &w.LogoURL, &wsType, &w.Plan, &stripeCustomerID, &w.PreferredModel, &w.VoiceProfileID, &w.CreatedAt, &w.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("scan workspace: %w", err)
	}
	w.Type = platauth.WorkspaceType(wsType)
	if stripeCustomerID != nil {
		w.StripeCustomerID = *stripeCustomerID
	}
	return &w, nil
}

func scanWorkspaceWithRolePg(row scanner) (*platauth.Workspace, error) {
	var w platauth.Workspace
	var wsType, role string
	var stripeCustomerID *string
	err := row.Scan(&w.ID, &w.Name, &w.Slug, &w.Description, &w.LogoURL, &wsType, &w.Plan, &stripeCustomerID, &w.PreferredModel, &w.VoiceProfileID, &w.CreatedAt, &w.UpdatedAt, &role, &w.JoinedAt, &w.EarlierOwner)
	if err != nil {
		return nil, fmt.Errorf("scan workspace with role: %w", err)
	}
	w.Type = platauth.WorkspaceType(wsType)
	w.Role = platauth.Role(role)
	if stripeCustomerID != nil {
		w.StripeCustomerID = *stripeCustomerID
	}
	return &w, nil
}

func scanMembershipPg(row scanner) (*platauth.Membership, error) {
	var m platauth.Membership
	var role string
	err := row.Scan(&m.WorkspaceID, &m.UserID, &role, &m.JoinedAt)
	if err != nil {
		return nil, fmt.Errorf("scan membership: %w", err)
	}
	m.Role = platauth.Role(role)
	return &m, nil
}

func scanRoleTemplatePg(row scanner) (*platauth.RoleTemplate, error) {
	var rt platauth.RoleTemplate
	var perms int64
	err := row.Scan(&rt.ID, &rt.WorkspaceID, &rt.Name, &rt.DisplayName, &rt.Description,
		&perms, &rt.IsBuiltin, &rt.Position, &rt.CreatedAt, &rt.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("scan role template: %w", err)
	}
	rt.Permissions = platauth.Permission(perms)
	return &rt, nil
}

func scanProjectMemberPg(row scanner) (*platauth.ProjectMembership, error) {
	var pm platauth.ProjectMembership
	var langsStr, coordsStr string
	err := row.Scan(&pm.ProjectID, &pm.UserID, &pm.RoleID, &pm.WorkspaceID, &langsStr,
		&coordsStr, &pm.BilledToWorkspaceID, &pm.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("scan project member: %w", err)
	}
	unreadable := func(column string, err error) error {
		return &platauth.ScopeUnreadableError{
			Table: "project_members", Column: column, ProjectID: pm.ProjectID, UserID: pm.UserID, Err: err,
		}
	}
	if pm.Languages, err = parseLanguages(langsStr); err != nil {
		return nil, unreadable("languages", err)
	}
	if pm.Coordinates, err = platauth.ParseStoredCoordinates(coordsStr); err != nil {
		return nil, unreadable("coordinates", err)
	}
	return &pm, nil
}

// audited is the executor of one single-statement membership or role write.
// When ctx stages audit events (bowrain/auditoutbox), the statement and the
// events' outbox rows run on one transaction, so the trail's intent commits
// with the change; otherwise the statement runs on the pool.
func (s *PostgresAuthStore) audited(ctx context.Context) storage.Execer {
	if auditoutbox.From(ctx) == nil {
		return s.db
	}
	return auditedExec{db: s.db}
}

type auditedExec struct{ db *storage.PgDB }

// ExecContext runs the statement and the staged events on one transaction. A
// statement that changed no row is rolled back with the events: the caller
// reports it as not found, and there is no change to record.
func (a auditedExec) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin audited write: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return res, err
	}
	if err := auditoutbox.Commit(ctx, tx); err != nil {
		return nil, fmt.Errorf("commit audited write: %w", err)
	}
	return res, nil
}

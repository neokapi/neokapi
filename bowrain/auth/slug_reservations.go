package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/storage"
)

// SlugReservationWindow is the default grace period during which a renamed
// workspace's old slug stays reserved (cannot be claimed by another workspace).
const SlugReservationWindow = 30 * 24 * time.Hour

// ErrAddressTaken says that an address is in use. AddressTaken wraps it.
var ErrAddressTaken = errors.New("the address is in use")

// AddressTaken is the refusal of an address (slug) that another workspace has,
// had until a short time ago, or has as its id. It is the same for all three.
func AddressTaken(slug string) error {
	return fmt.Errorf("%w (%w)",
		refusal.Newf("%q is not available. Choose another name for the address of the workspace", slug), ErrAddressTaken)
}

// addressTaken reports whether err is the refusal of a second workspace with
// one address or one key. Two workspaces that ask for each other's address at
// the same moment wait for each other, and the database refuses one of them as
// a deadlock.
func addressTaken(err error) bool {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	if !ok {
		return false
	}
	return pgErr.Code == "40P01" || pgErr.Code == "23505" &&
		(pgErr.ConstraintName == "workspaces_slug_key" || pgErr.ConstraintName == "workspaces_store_key")
}

// reservedForAnother reports whether another workspace has the address
// reserved. It is asked after the address is written: the write waits for a
// workspace that is giving the address up, and this read sees its reservation.
func reservedForAnother(ctx context.Context, tx storage.Runner, slug, workspaceID string) (bool, error) {
	var reserved bool
	err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM workspace_slug_reservations
		  WHERE slug = $1 AND workspace_id <> $2 AND reserved_until > NOW())`, slug, workspaceID).Scan(&reserved)
	return reserved, err
}

// ChangeAddress gives a workspace another address (slug) and keeps the one it
// had reserved for it until until. The workspace may take back an address it
// has reserved. An address that another workspace has, or has reserved, is
// AddressTaken.
//
// No row moves. The first address stays the key of the workspace's rows
// (package storekey).
func (s *PostgresAuthStore) ChangeAddress(ctx context.Context, workspaceID, slug string, until time.Time) error {
	if slug == "" {
		return errors.New("slug is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("change address: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var old string
	if err := tx.QueryRowContext(ctx,
		`SELECT slug FROM workspaces WHERE id = $1 FOR UPDATE`, workspaceID).Scan(&old); err != nil {
		return fmt.Errorf("change address: %w", err)
	}
	if old == slug {
		return nil
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE workspaces SET slug = $2, updated_at = $3,
		   store_key = COALESCE(NULLIF(store_key, ''), slug)
		 WHERE id = $1 AND NOT EXISTS (SELECT 1 FROM workspaces w WHERE w.id = $2)`, workspaceID, slug, time.Now().UTC())
	if addressTaken(err) {
		return AddressTaken(slug)
	}
	if err != nil {
		return fmt.Errorf("change address: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("change address: %w", err)
	} else if n == 0 {
		return AddressTaken(slug)
	}
	reserved, err := reservedForAnother(ctx, tx, slug, workspaceID)
	if err != nil {
		return fmt.Errorf("change address: %w", err)
	}
	if reserved {
		return AddressTaken(slug)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM workspace_slug_reservations WHERE slug = $1 AND workspace_id = $2`, slug, workspaceID); err != nil {
		return fmt.Errorf("change address: %w", err)
	}
	if err := reserveSlug(ctx, tx, workspaceID, old, until); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("change address: %w", err)
	}
	return nil
}

// ReserveSlug records that `slug` was previously held by `workspaceID` and
// must not be reused until `until`. If a reservation already exists for the
// slug, it is overwritten (most recent rename wins).
func (s *PostgresAuthStore) ReserveSlug(ctx context.Context, workspaceID, slug string, until time.Time) error {
	return reserveSlug(ctx, s.db, workspaceID, slug, until)
}

// reserveSlug writes a reservation. Its created_at is when the workspace gave
// the address up, and a link written before that opens this workspace. The
// server that writes a link stamps it with its own clock, and so is this.
func reserveSlug(ctx context.Context, db storage.Runner, workspaceID, slug string, until time.Time) error {
	if slug == "" {
		return errors.New("slug is required")
	}
	if workspaceID == "" {
		return errors.New("workspace ID is required")
	}
	_, err := db.ExecContext(ctx,
		`INSERT INTO workspace_slug_reservations (slug, workspace_id, reserved_until, created_at)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (slug) DO UPDATE
		   SET workspace_id = EXCLUDED.workspace_id,
		       reserved_until = EXCLUDED.reserved_until,
		       created_at = EXCLUDED.created_at`,
		slug, workspaceID, until, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("reserve slug: %w", err)
	}
	return nil
}

// IsSlugReserved reports whether the given slug is currently reserved (i.e.,
// has an active, non-expired reservation). Expired reservations are ignored
// and treated as not-reserved; PurgeExpiredSlugReservations removes them.
func (s *PostgresAuthStore) IsSlugReserved(ctx context.Context, slug string) (string, time.Time, bool, error) {
	var workspaceID string
	var until time.Time
	err := s.db.QueryRowContext(ctx,
		`SELECT workspace_id, reserved_until FROM workspace_slug_reservations
		 WHERE slug = $1 AND reserved_until > NOW()`, slug).Scan(&workspaceID, &until)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, false, nil
	}
	if err != nil {
		return "", time.Time{}, false, fmt.Errorf("check slug reservation: %w", err)
	}
	return workspaceID, until, true, nil
}

// PurgeExpiredSlugReservations removes reservations whose grace period has ended.
func (s *PostgresAuthStore) PurgeExpiredSlugReservations(ctx context.Context) (int, error) {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM workspace_slug_reservations WHERE reserved_until <= NOW()`)
	if err != nil {
		return 0, fmt.Errorf("purge slug reservations: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// ListSlugReservations returns all currently active reservations, most
// recently created first. Expired reservations are skipped.
func (s *PostgresAuthStore) ListSlugReservations(ctx context.Context) ([]*platauth.SlugReservation, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT slug, workspace_id, reserved_until, created_at
		 FROM workspace_slug_reservations
		 WHERE reserved_until > NOW()
		 ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("list slug reservations: %w", err)
	}
	defer rows.Close()
	out := make([]*platauth.SlugReservation, 0)
	for rows.Next() {
		var r platauth.SlugReservation
		if err := rows.Scan(&r.Slug, &r.WorkspaceID, &r.ReservedUntil, &r.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan slug reservation: %w", err)
		}
		out = append(out, &r)
	}
	return out, rows.Err()
}

// ListTakenSlugs returns the subset of `candidates` that are currently
// unavailable: an active workspace slug, the id of a workspace, or a live
// rename reservation. The result map is keyed by slug; a missing key means the
// candidate is free.
//
// One round trip is used regardless of how many candidates are passed; the
// query plan hits the unique indexes on `workspaces.slug`, `workspaces.id` and
// `workspace_slug_reservations.slug` so it scales linearly with the input
// list, not with the table sizes.
func (s *PostgresAuthStore) ListTakenSlugs(ctx context.Context, candidates []string) (map[string]bool, error) {
	if len(candidates) == 0 {
		return map[string]bool{}, nil
	}
	args := make([]any, len(candidates))
	phs := make([]string, len(candidates))
	for i, c := range candidates {
		args[i] = c
		phs[i] = fmt.Sprintf("$%d", i+1)
	}
	list := strings.Join(phs, ",")
	q := fmt.Sprintf(`
		SELECT slug FROM workspaces WHERE slug IN (%[1]s)
		UNION
		SELECT id FROM workspaces WHERE id IN (%[1]s)
		UNION
		SELECT slug FROM workspace_slug_reservations
			WHERE reserved_until > NOW() AND slug IN (%[1]s)`,
		list)

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list taken slugs: %w", err)
	}
	defer rows.Close()
	taken := make(map[string]bool, len(candidates))
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return nil, fmt.Errorf("scan taken slug: %w", err)
		}
		taken[slug] = true
	}
	return taken, rows.Err()
}

// ReleaseSlugReservation removes a single reservation, freeing the slug for
// immediate reuse. Used by ctrl admins to override the grace period.
func (s *PostgresAuthStore) ReleaseSlugReservation(ctx context.Context, slug string) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM workspace_slug_reservations WHERE slug = $1`, slug)
	if err != nil {
		return fmt.Errorf("release slug reservation: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("no reservation for slug %q: %w", slug, sql.ErrNoRows)
	}
	return nil
}

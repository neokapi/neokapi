package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/bowrain/auditoutbox"
	"github.com/neokapi/neokapi/bowrain/storage"
)

// WorkspaceDeletion is a deleted workspace whose content, files and
// subscription still have to go.
//
// DeleteWorkspace closes the workspace and writes the deletion in one
// transaction. From then on nobody has access, and package removal does the
// rest, as often as it takes. Its rows are found by what the deletion holds,
// because the workspace itself is gone.
type WorkspaceDeletion struct {
	WorkspaceID string
	// StoreKey is what the rows of the workspace are stored under beside its id
	// (package storekey).
	StoreKey string
	// Addresses are the ones that the workspace had, each with when it had it.
	Addresses []AddressStay
	// ProjectIDs and CustomerIDs grow while the deletion runs (AddToDeletion).
	ProjectIDs  []string
	CustomerIDs []string
	RequestedAt time.Time
	// EmptiedAt is when everything was gone for the first time.
	EmptiedAt *time.Time
	// Attempts counts the failed attempts since the last one that worked.
	Attempts int
}

// AddressStay is the time in which a workspace had an address. Before and after it,
// the address can be of another workspace.
type AddressStay struct {
	Slug  string    `json:"slug"`
	Since time.Time `json:"since"`
	Until time.Time `json:"until"`
}

// ErrDeletionFinished is returned for a change to a deletion that is finished or
// that does not exist.
var ErrDeletionFinished = errors.New("there is no open deletion")

const deletionColumns = `workspace_id, store_key, addresses::text, array_to_json(project_ids)::text,
	array_to_json(customer_ids)::text, requested_at, emptied_at, attempts`

// scanDeletion reads a row of deletionColumns.
func scanDeletion(row *sql.Row) (*WorkspaceDeletion, error) {
	var d WorkspaceDeletion
	var addresses, projects, customers string
	if err := row.Scan(&d.WorkspaceID, &d.StoreKey, &addresses, &projects, &customers,
		&d.RequestedAt, &d.EmptiedAt, &d.Attempts); err != nil {
		return nil, err
	}
	for _, list := range []struct {
		json string
		into any
	}{{addresses, &d.Addresses}, {projects, &d.ProjectIDs}, {customers, &d.CustomerIDs}} {
		if err := json.Unmarshal([]byte(list.json), list.into); err != nil {
			return nil, fmt.Errorf("read a list of a deletion: %w", err)
		}
	}
	return &d, nil
}

// DeleteWorkspace closes a workspace for everybody: its members, invitations,
// roles and API tokens go with it, and its address is free. In the same
// transaction it writes the WorkspaceDeletion that the rest is deleted from. by
// is the person who asked for it.
func (s *PostgresAuthStore) DeleteWorkspace(ctx context.Context, id, by string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("delete workspace: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := closeWorkspace(ctx, tx, id, by); err != nil {
		return err
	}
	if err := auditoutbox.Commit(ctx, tx); err != nil {
		return fmt.Errorf("delete workspace: %w", err)
	}
	return nil
}

// closeWorkspace deletes the row of a workspace, with everything a foreign key ties
// to it, and writes its deletion.
func closeWorkspace(ctx context.Context, tx *sql.Tx, id, by string) error {
	// The lock comes first, so an address that changes at this moment is in the
	// deletion as well.
	var found string
	err := tx.QueryRowContext(ctx, `SELECT id FROM workspaces WHERE id = $1 FOR UPDATE`, id).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("workspace %s not found: %w", id, err)
	}
	if err != nil {
		return fmt.Errorf("delete workspace: %w", err)
	}
	// A reservation has the time when the workspace gave the address up, which is
	// when it got the next one.
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO workspace_deletions
		   (workspace_id, requested_by, requested_at, next_attempt_at, store_key, addresses, customer_ids)
		 SELECT w.id, $2, $3::timestamptz, $3::timestamptz, COALESCE(NULLIF(w.store_key, ''), w.slug),
		   (SELECT jsonb_agg(jsonb_build_object('slug', slug, 'since', since, 'until', until) ORDER BY until) FROM (
		     SELECT slug, until, lag(until, 1, w.created_at) OVER (ORDER BY until) AS since FROM (
		       SELECT slug, created_at AS until FROM workspace_slug_reservations WHERE workspace_id = w.id
		       UNION ALL SELECT w.slug, $3::timestamptz) AS had) AS stays),
		   array_remove(ARRAY[w.stripe_customer_id], '')
		 FROM workspaces w WHERE w.id = $1`, id, by, time.Now().UTC()); err != nil {
		return fmt.Errorf("delete workspace: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM workspaces WHERE id = $1`, id); err != nil {
		return fmt.Errorf("delete workspace: %w", err)
	}
	return nil
}

// WorkspaceDeleted reports whether the workspace with the id was deleted.
func (s *PostgresAuthStore) WorkspaceDeleted(ctx context.Context, id string) (bool, error) {
	var deleted bool
	err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM workspace_deletions WHERE workspace_id = $1)`, id).Scan(&deleted)
	if err != nil {
		return false, fmt.Errorf("look up a deleted workspace: %w", err)
	}
	return deleted, nil
}

// NextWorkspaceDeletion returns a deletion that is due and holds it for a time:
// nobody else gets it until then. It returns nil when none is due.
func (s *PostgresAuthStore) NextWorkspaceDeletion(ctx context.Context, hold time.Duration) (*WorkspaceDeletion, error) {
	now := time.Now().UTC()
	d, err := scanDeletion(s.db.QueryRowContext(ctx,
		`UPDATE workspace_deletions SET next_attempt_at = $2
		 WHERE workspace_id = (
		   SELECT workspace_id FROM workspace_deletions
		    WHERE finished_at IS NULL AND next_attempt_at <= $1
		    ORDER BY next_attempt_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		 RETURNING `+deletionColumns, now, now.Add(hold)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the next deleted workspace: %w", err)
	}
	return d, nil
}

// HoldWorkspaceDeletion holds a deletion for a further time.
func (s *PostgresAuthStore) HoldWorkspaceDeletion(ctx context.Context, id string, hold time.Duration) error {
	return s.holdDeletion(ctx, workspaceDeletions, id, hold)
}

// AddToDeletion adds projects and customers of the workspace to its deletion and
// returns all that it has. They stay in it after their own rows are gone, so a
// later attempt finds what belongs to them.
func (s *PostgresAuthStore) AddToDeletion(ctx context.Context, id string, projectIDs, customerIDs []string) (*WorkspaceDeletion, error) {
	d, err := scanDeletion(s.db.QueryRowContext(ctx,
		`UPDATE workspace_deletions SET
		   project_ids  = ARRAY(SELECT DISTINCT unnest(project_ids || $2::text[]) ORDER BY 1),
		   customer_ids = ARRAY(SELECT DISTINCT unnest(customer_ids || $3::text[]) ORDER BY 1)
		 WHERE workspace_id = $1 AND finished_at IS NULL RETURNING `+deletionColumns, id, orEmpty(projectIDs), orEmpty(customerIDs)))
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrDeletionFinished
	}
	if err != nil {
		return nil, fmt.Errorf("add to the deletion of workspace %s: %w", id, err)
	}
	return d, nil
}

// orEmpty keeps a nil list from becoming NULL, which would empty the column.
func orEmpty(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// RetryWorkspaceDeletion records a failed attempt and when the next one is.
func (s *PostgresAuthStore) RetryWorkspaceDeletion(ctx context.Context, id string, cause error, wait time.Duration) error {
	return s.retryDeletion(ctx, workspaceDeletions, id, cause, wait)
}

// RepeatWorkspaceDeletion records an attempt that left nothing behind, and when
// to look again.
func (s *PostgresAuthStore) RepeatWorkspaceDeletion(ctx context.Context, id string, wait time.Duration) error {
	return s.repeatDeletion(ctx, workspaceDeletions, id, wait)
}

// FinishWorkspaceDeletion records that nothing is left. The ids of the workspace
// and of the person, and the dates, stay.
func (s *PostgresAuthStore) FinishWorkspaceDeletion(ctx context.Context, id string) error {
	return s.finishDeletion(ctx, workspaceDeletions, id)
}

// A deletionTable has the deletions of one kind. Both kinds have the same columns
// for when the next attempt is and how the last one went.
type deletionTable struct {
	name string
	// key is the column with the id of what is deleted, and noun is its name in an
	// error.
	key, noun string
	// erase empties the columns that a finished deletion does not need.
	erase string
}

var (
	workspaceDeletions = deletionTable{
		name: "workspace_deletions", key: "workspace_id", noun: "workspace",
		erase: `store_key = '', addresses = '[]', project_ids = '{}', customer_ids = '{}'`,
	}
	accountDeletions = deletionTable{
		name: "account_deletions", key: "user_id", noun: "account",
		erase: `name = '', email = '', workspace_ids = '{}'`,
	}
)

func (s *PostgresAuthStore) holdDeletion(ctx context.Context, t deletionTable, id string, hold time.Duration) error {
	return s.changeDeletion(ctx, t, "hold", id, `next_attempt_at = $2`, time.Now().UTC().Add(hold))
}

func (s *PostgresAuthStore) retryDeletion(ctx context.Context, t deletionTable, id string, cause error, wait time.Duration) error {
	return s.changeDeletion(ctx, t, "retry", id,
		`attempts = attempts + 1, last_error = $2, next_attempt_at = $3`, cause.Error(), time.Now().UTC().Add(wait))
}

func (s *PostgresAuthStore) repeatDeletion(ctx context.Context, t deletionTable, id string, wait time.Duration) error {
	now := time.Now().UTC()
	return s.changeDeletion(ctx, t, "repeat", id,
		`attempts = 0, last_error = '', emptied_at = COALESCE(emptied_at, $2), next_attempt_at = $3`, now, now.Add(wait))
}

func (s *PostgresAuthStore) finishDeletion(ctx context.Context, t deletionTable, id string) error {
	return s.changeDeletion(ctx, t, "finish", id,
		`finished_at = $2, emptied_at = COALESCE(emptied_at, $2), attempts = 0, last_error = '', `+t.erase, time.Now().UTC())
}

// changeDeletion changes an open deletion. id is $1 in set.
func (s *PostgresAuthStore) changeDeletion(ctx context.Context, t deletionTable, what, id, set string, args ...any) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE `+t.name+` SET `+set+` WHERE `+t.key+` = $1 AND finished_at IS NULL`, append([]any{id}, args...)...)
	if err == nil {
		var n int64
		if n, err = res.RowsAffected(); err == nil && n == 0 {
			err = ErrDeletionFinished
		}
	}
	if err != nil {
		return fmt.Errorf("%s the deletion of %s %s: %w", what, t.noun, id, err)
	}
	return nil
}

// LockWorkspaceDeletion keeps a deletion from being finished before tx ends, and
// returns ErrDeletionFinished when it is finished already. Another workspace can
// get the key of the deleted one only after that (keyOfDeleted).
func LockWorkspaceDeletion(ctx context.Context, tx storage.Runner, id string) error {
	var found string
	err := tx.QueryRowContext(ctx,
		`SELECT workspace_id FROM workspace_deletions WHERE workspace_id = $1 AND finished_at IS NULL FOR SHARE`, id).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrDeletionFinished
	}
	if err != nil {
		return fmt.Errorf("lock the deletion of workspace %s: %w", id, err)
	}
	return nil
}

// keyOfDeleted reports whether a workspace that is being deleted has rows under
// key, which can be its key or its id. Call it after the address of the new
// workspace is written: that waits for a deletion that is not committed yet, and
// this read then has its row.
func keyOfDeleted(ctx context.Context, tx storage.Runner, key string) (bool, error) {
	var used bool
	err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM workspace_deletions WHERE (store_key = $1 OR workspace_id = $1) AND finished_at IS NULL)`, key).Scan(&used)
	return used, err
}

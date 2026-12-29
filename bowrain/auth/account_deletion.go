package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/neokapi/neokapi/bowrain/auditoutbox"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// An account is deleted in this order, and each step can run again:
//
//  1. EmptyAccount takes the person out of their workspaces and deletes the ones
//     that nobody else is in. It writes the AccountDeletion that package removal
//     deletes the other rows of the person from.
//  2. The server deletes the sign-in at the identity provider.
//  3. CloseAccount deletes the account.
//
// The account and its session stay until the sign-in is gone, so the person can try
// again when that step fails. When they don't, the worker closes the account after a
// day (CloseAbandonedAccount).

// WorkspaceFate is what happens to a workspace when a member deletes their account.
type WorkspaceFate string

const (
	// FateLeft is for a workspace that others own. The person leaves it.
	FateLeft WorkspaceFate = "left"
	// FateDeleted is for a workspace that goes with the account.
	FateDeleted WorkspaceFate = "deleted"
	// FateBlocks is for a workspace that somebody else has to own, or that has to
	// be deleted, before the account can go.
	FateBlocks WorkspaceFate = "blocks"
)

// AccountWorkspace is a workspace of a person who deletes their account.
type AccountWorkspace struct {
	ID   string
	Slug string
	Name string
	Type platauth.WorkspaceType
	// Owner reports whether the person is an owner.
	Owner bool
	// OtherOwners and OtherMembers leave the person out. OtherMembers counts the
	// owners too.
	OtherOwners  int
	OtherMembers int
	// APIToken reports whether the person has an API token there that still works.
	APIToken bool
}

// Fate is the only place with the rule for a workspace of somebody who deletes
// their account.
func (w AccountWorkspace) Fate() WorkspaceFate {
	switch {
	case !w.Owner || w.OtherOwners > 0:
		return FateLeft
	case w.OtherMembers > 0:
		return FateBlocks
	default:
		return FateDeleted
	}
}

// AccountDeletion is an account that is being deleted.
type AccountDeletion struct {
	UserID string
	// Name is the one that rows of WorkspaceIDs can still have.
	Name string
	// Email is the address that the customers of WorkspaceIDs can have at Stripe.
	Email string
	// WorkspaceIDs are the workspaces that the person left.
	WorkspaceIDs []string
	// RequestedAt is when the person confirmed last, and later when the account was
	// closed.
	RequestedAt time.Time
	// ClosedAt is when the sign-in and the account were gone.
	ClosedAt *time.Time
	// EmptiedAt is when every row was gone for the first time.
	EmptiedAt *time.Time
	// Attempts counts the failed attempts since the last one that worked.
	Attempts int
}

// ErrWorkspacesChanged is returned when the workspaces of a person are not the ones
// that they saw before they confirmed, or when one blocks the deletion.
var ErrWorkspacesChanged = errors.New("the workspaces of the account have changed")

// ErrAccountInUse is returned when the person is in a workspace again.
var ErrAccountInUse = errors.New("the person uses the account again")

// closeWithin is how long the worker waits for the server to delete the sign-in and
// to close the account.
const closeWithin = 2 * time.Minute

const accountWorkspacesQuery = `
	SELECT w.id, w.slug, w.name, w.type, m.role = 'owner',
	  (SELECT count(*) FROM workspace_members o WHERE o.workspace_id = w.id AND o.user_id <> $1 AND o.role = 'owner'),
	  (SELECT count(*) FROM workspace_members o WHERE o.workspace_id = w.id AND o.user_id <> $1),
	  EXISTS (SELECT 1 FROM api_tokens t WHERE t.workspace_id = w.id AND t.user_id = $1 AND (t.expires_at IS NULL OR t.expires_at > $2))
	FROM workspace_members m JOIN workspaces w ON w.id = m.workspace_id
	WHERE m.user_id = $1 ORDER BY w.name, w.id`

type rowsQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func accountWorkspaces(ctx context.Context, db rowsQuerier, userID string) ([]AccountWorkspace, error) {
	rows, err := db.QueryContext(ctx, accountWorkspacesQuery, userID, time.Now().UTC())
	if err != nil {
		return nil, fmt.Errorf("list the workspaces of an account: %w", err)
	}
	defer rows.Close()
	var list []AccountWorkspace
	for rows.Next() {
		var w AccountWorkspace
		if err := rows.Scan(&w.ID, &w.Slug, &w.Name, &w.Type, &w.Owner, &w.OtherOwners, &w.OtherMembers, &w.APIToken); err != nil {
			return nil, fmt.Errorf("list the workspaces of an account: %w", err)
		}
		list = append(list, w)
	}
	return list, rows.Err()
}

// AccountWorkspaces returns the workspaces of a person.
func (s *PostgresAuthStore) AccountWorkspaces(ctx context.Context, userID string) ([]AccountWorkspace, error) {
	return accountWorkspaces(ctx, s.db, userID)
}

// EmptyAccount takes a person out of their workspaces, and writes the
// AccountDeletion. shown are the ids of the workspaces that the person agreed to
// delete.
func (s *PostgresAuthStore) EmptyAccount(ctx context.Context, userID string, shown []string) error {
	return s.accountTx(ctx, "empty", func(tx *sql.Tx) error {
		return emptyAccount(ctx, tx, userID, func(deleted []string) bool {
			agreed := slices.Clone(shown)
			slices.Sort(agreed)
			slices.Sort(deleted)
			return slices.Equal(deleted, agreed)
		})
	})
}

// CloseAccount deletes the account, and what the person got since EmptyAccount. The
// AccountDeletion stays, so AccountDeleted reports it from now on.
func (s *PostgresAuthStore) CloseAccount(ctx context.Context, userID string) error {
	return s.accountTx(ctx, "close", func(tx *sql.Tx) error { return closeAccount(ctx, tx, userID) })
}

// CloseAbandonedAccount closes an account that was emptied and not closed, and returns
// the subject of its sign-in, which can still be at the identity provider. It returns
// ErrAccountInUse, and changes nothing, when the person is in a workspace again.
func (s *PostgresAuthStore) CloseAbandonedAccount(ctx context.Context, userID string) (subject string, err error) {
	err = s.accountTx(ctx, "close", func(tx *sql.Tx) error {
		// Nobody can add the person to a workspace while the row is locked.
		if err := tx.QueryRowContext(ctx, `SELECT oidc_sub FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&subject); err != nil {
			return err
		}
		var member bool
		if err := tx.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM workspace_members WHERE user_id = $1)`, userID).Scan(&member); err != nil {
			return err
		}
		if member {
			return ErrAccountInUse
		}
		return closeAccount(ctx, tx, userID)
	})
	return subject, err
}

func closeAccount(ctx context.Context, tx *sql.Tx, userID string) error {
	if err := emptyAccount(ctx, tx, userID, func([]string) bool { return true }); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, userID); err != nil {
		return err
	}
	now := time.Now().UTC()
	_, err := tx.ExecContext(ctx,
		`UPDATE account_deletions SET closed_at = COALESCE(closed_at, $2), next_attempt_at = $2, attempts = 0, last_error = ''
		 WHERE user_id = $1`, userID, now)
	return err
}

func (s *PostgresAuthStore) accountTx(ctx context.Context, what string, do func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s the account: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := do(tx); err != nil {
		return fmt.Errorf("%s the account: %w", what, err)
	}
	if err := auditoutbox.Commit(ctx, tx); err != nil {
		return fmt.Errorf("%s the account: %w", what, err)
	}
	return nil
}

// emptyAccount changes nothing when agreed rejects the ids of the workspaces that go
// with the account.
func emptyAccount(ctx context.Context, tx *sql.Tx, userID string, agreed func(deleted []string) bool) error {
	// The locks keep the workspaces and their owners as they are read below. Nobody
	// can join a workspace whose row is locked, and the person cannot join or create
	// one either.
	var name, email string
	if err := tx.QueryRowContext(ctx, `SELECT name, email FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&name, &email); err != nil {
		return err
	}
	for _, lock := range []string{
		`SELECT 1 FROM workspaces WHERE id IN (SELECT workspace_id FROM workspace_members WHERE user_id = $1 AND role = 'owner')
		 ORDER BY id FOR UPDATE`,
		`SELECT 1 FROM workspace_members WHERE role = 'owner'
		   AND workspace_id IN (SELECT workspace_id FROM workspace_members WHERE user_id = $1 AND role = 'owner')
		 ORDER BY workspace_id, user_id FOR UPDATE`,
	} {
		if _, err := tx.ExecContext(ctx, lock, userID); err != nil {
			return err
		}
	}
	workspaces, err := accountWorkspaces(ctx, tx, userID)
	if err != nil {
		return err
	}
	var deleted, left []string
	for _, w := range workspaces {
		switch w.Fate() {
		case FateBlocks:
			return ErrWorkspacesChanged
		case FateDeleted:
			deleted = append(deleted, w.ID)
		case FateLeft:
			left = append(left, w.ID)
		}
	}
	if !agreed(slices.Clone(deleted)) {
		return ErrWorkspacesChanged
	}
	for _, id := range deleted {
		if err := closeWorkspace(ctx, tx, id, userID); err != nil {
			return err
		}
	}
	for _, query := range []string{
		`DELETE FROM project_members WHERE user_id = $1`,
		`DELETE FROM group_members WHERE user_id = $1`,
		`DELETE FROM workspace_members WHERE user_id = $1`,
		`DELETE FROM api_tokens WHERE user_id = $1`,
		`DELETE FROM email_change_requests WHERE user_id = $1`,
		`DELETE FROM user_forge_accounts WHERE user_id = $1`,
		`DELETE FROM workspace_invites WHERE created_by = $1 OR lower(email) = (SELECT lower(email) FROM users WHERE id = $1)`,
	} {
		if _, err := tx.ExecContext(ctx, query, userID); err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	_, err = tx.ExecContext(ctx,
		`INSERT INTO account_deletions AS d (user_id, requested_at, next_attempt_at, name, email, workspace_ids)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT (user_id) DO UPDATE SET name = EXCLUDED.name, email = EXCLUDED.email, finished_at = NULL,
		   requested_at = EXCLUDED.requested_at,
		   workspace_ids = ARRAY(SELECT DISTINCT unnest(d.workspace_ids || EXCLUDED.workspace_ids) ORDER BY 1),
		   next_attempt_at = EXCLUDED.next_attempt_at`,
		userID, now, now.Add(closeWithin), name, email, orEmpty(left))
	return err
}

// AccountDeleted reports whether the account with the id was deleted.
func (s *PostgresAuthStore) AccountDeleted(ctx context.Context, userID string) (bool, error) {
	deleted, err := s.DeletedAccounts(ctx, []string{userID})
	return deleted[userID], err
}

// DeletedAccounts returns which of the ids are of deleted accounts.
func (s *PostgresAuthStore) DeletedAccounts(ctx context.Context, userIDs []string) (map[string]bool, error) {
	deleted := map[string]bool{}
	if len(userIDs) == 0 {
		return deleted, nil
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT user_id FROM account_deletions WHERE user_id = ANY($1) AND closed_at IS NOT NULL`, userIDs)
	if err != nil {
		return nil, fmt.Errorf("look up deleted accounts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("look up deleted accounts: %w", err)
		}
		deleted[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("look up deleted accounts: %w", err)
	}
	return deleted, nil
}

// NextAccountDeletion returns a deletion that is due and holds it for a time, like
// NextWorkspaceDeletion.
func (s *PostgresAuthStore) NextAccountDeletion(ctx context.Context, hold time.Duration) (*AccountDeletion, error) {
	now := time.Now().UTC()
	var d AccountDeletion
	var workspaces string
	err := s.db.QueryRowContext(ctx,
		`UPDATE account_deletions SET next_attempt_at = $2
		 WHERE user_id = (
		   SELECT user_id FROM account_deletions
		    WHERE finished_at IS NULL AND next_attempt_at <= $1
		    ORDER BY next_attempt_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		 RETURNING user_id, name, email, array_to_json(workspace_ids)::text, requested_at, closed_at, emptied_at, attempts`,
		now, now.Add(hold)).Scan(&d.UserID, &d.Name, &d.Email, &workspaces, &d.RequestedAt, &d.ClosedAt, &d.EmptiedAt, &d.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(workspaces), &d.WorkspaceIDs)
	}
	if err != nil {
		return nil, fmt.Errorf("read the next deleted account: %w", err)
	}
	return &d, nil
}

// HoldAccountDeletion holds a deletion for a further time.
func (s *PostgresAuthStore) HoldAccountDeletion(ctx context.Context, userID string, hold time.Duration) error {
	return s.holdDeletion(ctx, accountDeletions, userID, hold)
}

// RetryAccountDeletion records a failed attempt and when the next one is.
func (s *PostgresAuthStore) RetryAccountDeletion(ctx context.Context, userID string, cause error, wait time.Duration) error {
	return s.retryDeletion(ctx, accountDeletions, userID, cause, wait)
}

// RepeatAccountDeletion records an attempt that left nothing behind, and when to
// look again.
func (s *PostgresAuthStore) RepeatAccountDeletion(ctx context.Context, userID string, wait time.Duration) error {
	return s.repeatDeletion(ctx, accountDeletions, userID, wait)
}

// FinishAccountDeletion records that nothing is left. The id and the dates stay.
func (s *PostgresAuthStore) FinishAccountDeletion(ctx context.Context, userID string) error {
	return s.finishDeletion(ctx, accountDeletions, userID)
}

// DropAccountDeletion forgets the deletion of an account that was not closed and
// whose person uses it again.
func (s *PostgresAuthStore) DropAccountDeletion(ctx context.Context, userID string) error {
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM account_deletions WHERE user_id = $1 AND closed_at IS NULL`, userID); err != nil {
		return fmt.Errorf("drop the deletion of an account: %w", err)
	}
	return nil
}

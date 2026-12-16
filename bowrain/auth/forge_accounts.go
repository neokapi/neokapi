package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// ForgeGitHub names GitHub in user_forge_accounts.
const ForgeGitHub = "github"

// ErrForgeAccountLinked is returned when the account is already linked to
// another person.
var ErrForgeAccountLinked = errors.New("this account is linked to another person")

// ForgeAccount is a forge account a member linked by signing in to it.
type ForgeAccount struct {
	UserID    string    `json:"user_id"`
	Forge     string    `json:"forge"`
	AccountID int64     `json:"account_id"`
	Login     string    `json:"login"`
	LinkedAt  time.Time `json:"linked_at"`
}

// ForgeAccountStore keeps the forge accounts members linked. The PostgreSQL
// auth store implements it; a server without one links nothing.
type ForgeAccountStore interface {
	// LinkForgeAccount links the account to the member, replacing the
	// member's earlier account on that forge. An account linked to another
	// person is ErrForgeAccountLinked.
	LinkForgeAccount(ctx context.Context, a ForgeAccount) error
	// UnlinkForgeAccount removes the member's account on the forge, and
	// reports whether there was one.
	UnlinkForgeAccount(ctx context.Context, userID, forge string) (bool, error)
	// ForgeAccountOf returns the member's account on the forge, or nil.
	ForgeAccountOf(ctx context.Context, userID, forge string) (*ForgeAccount, error)
	// ForgeAccountByID returns the link of a forge account, or nil.
	ForgeAccountByID(ctx context.Context, forge string, accountID int64) (*ForgeAccount, error)
	// ForgeAccountsOf returns the accounts on the forge of the given members,
	// those who linked one.
	ForgeAccountsOf(ctx context.Context, forge string, userIDs []string) ([]ForgeAccount, error)
}

var _ ForgeAccountStore = (*PostgresAuthStore)(nil)

// LinkForgeAccount implements ForgeAccountStore.
func (s *PostgresAuthStore) LinkForgeAccount(ctx context.Context, a ForgeAccount) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO user_forge_accounts (user_id, forge, account_id, login, linked_at)
		 VALUES ($1, $2, $3, $4, NOW())
		 ON CONFLICT (user_id, forge) DO UPDATE
		   SET account_id = EXCLUDED.account_id, login = EXCLUDED.login, linked_at = EXCLUDED.linked_at`,
		a.UserID, a.Forge, a.AccountID, a.Login)
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
		return ErrForgeAccountLinked
	}
	if err != nil {
		return fmt.Errorf("link forge account: %w", err)
	}
	return nil
}

// UnlinkForgeAccount implements ForgeAccountStore.
func (s *PostgresAuthStore) UnlinkForgeAccount(ctx context.Context, userID, forge string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM user_forge_accounts WHERE user_id = $1 AND forge = $2`, userID, forge)
	if err != nil {
		return false, fmt.Errorf("unlink forge account: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ForgeAccountOf implements ForgeAccountStore.
func (s *PostgresAuthStore) ForgeAccountOf(ctx context.Context, userID, forge string) (*ForgeAccount, error) {
	return scanForgeAccount(s.reads().QueryRowContext(ctx,
		`SELECT user_id, forge, account_id, login, linked_at FROM user_forge_accounts WHERE user_id = $1 AND forge = $2`,
		userID, forge))
}

// ForgeAccountByID implements ForgeAccountStore.
func (s *PostgresAuthStore) ForgeAccountByID(ctx context.Context, forge string, accountID int64) (*ForgeAccount, error) {
	return scanForgeAccount(s.reads().QueryRowContext(ctx,
		`SELECT user_id, forge, account_id, login, linked_at FROM user_forge_accounts WHERE forge = $1 AND account_id = $2`,
		forge, accountID))
}

// ForgeAccountsOf implements ForgeAccountStore. The members are a
// workspace's, so the read is bounded by its membership.
func (s *PostgresAuthStore) ForgeAccountsOf(ctx context.Context, forge string, userIDs []string) ([]ForgeAccount, error) {
	if len(userIDs) == 0 {
		return nil, nil
	}
	rows, err := s.reads().QueryContext(ctx,
		`SELECT user_id, forge, account_id, login, linked_at FROM user_forge_accounts
		 WHERE forge = $1 AND user_id = ANY($2) ORDER BY lower(login)`,
		forge, userIDs)
	if err != nil {
		return nil, fmt.Errorf("list forge accounts: %w", err)
	}
	defer rows.Close()
	var out []ForgeAccount
	for rows.Next() {
		var a ForgeAccount
		if err := rows.Scan(&a.UserID, &a.Forge, &a.AccountID, &a.Login, &a.LinkedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func scanForgeAccount(row *sql.Row) (*ForgeAccount, error) {
	var a ForgeAccount
	err := row.Scan(&a.UserID, &a.Forge, &a.AccountID, &a.Login, &a.LinkedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read forge account: %w", err)
	}
	a.Login = strings.TrimSpace(a.Login)
	return &a, nil
}

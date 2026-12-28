package auth

import (
	"context"
	"fmt"
)

// InternalAccountStore keeps the mark "Internal or test account", which whoever
// runs an instance sets, so that its usage figures can leave these accounts out.
// Only the admin API returns it: platauth.User has no field for it, because the
// routes of the apps return that type.
type InternalAccountStore interface {
	// InternalAccounts returns those of the accounts that have the mark.
	InternalAccounts(ctx context.Context, userIDs []string) (map[string]bool, error)
	// MarkInternalAccount sets the mark or removes it, and reports whether that
	// changed the account. An account that does not exist is not changed.
	MarkInternalAccount(ctx context.Context, userID string, internal bool) (bool, error)
}

var _ InternalAccountStore = (*PostgresAuthStore)(nil)

// InternalAccounts implements InternalAccountStore.
func (s *PostgresAuthStore) InternalAccounts(ctx context.Context, userIDs []string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM users WHERE internal_account AND id = ANY($1)`, userIDs)
	if err != nil {
		return nil, fmt.Errorf("read the internal accounts: %w", err)
	}
	defer rows.Close()
	internal := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("read the internal accounts: %w", err)
		}
		internal[id] = true
	}
	return internal, rows.Err()
}

// MarkInternalAccount implements InternalAccountStore.
func (s *PostgresAuthStore) MarkInternalAccount(ctx context.Context, userID string, internal bool) (bool, error) {
	res, err := s.audited(ctx).ExecContext(ctx,
		`UPDATE users SET internal_account = $2 WHERE id = $1 AND internal_account <> $2`, userID, internal)
	if err != nil {
		return false, fmt.Errorf("mark the account: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

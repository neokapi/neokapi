// Package storekeytest makes keys and workspaces for tests of the stores.
package storekeytest

import (
	"context"
	"database/sql"
	"testing"

	"github.com/neokapi/neokapi/bowrain/storekey"
)

// Key returns the key with the name, for a test that opens a store and has no
// workspace.
func Key(tb testing.TB, name string) storekey.Key {
	tb.Helper()
	k, err := storekey.Of(context.Background(), named(name), "workspace")
	if err != nil {
		tb.Fatal(err)
	}
	return k
}

// Of returns the key of a workspace in db.
func Of(tb testing.TB, db storekey.Querier, workspaceID string) storekey.Key {
	tb.Helper()
	k, err := storekey.Of(context.Background(), storekey.In(db), workspaceID)
	if err != nil {
		tb.Fatal(err)
	}
	return k
}

// Workspace adds a workspace with the id and the address. Its rows are stored
// under the address.
func Workspace(tb testing.TB, db Execer, id, slug string) {
	tb.Helper()
	if _, err := db.ExecContext(context.Background(),
		`INSERT INTO workspaces (id, name, slug, type) VALUES ($1, $2, $2, 'team')`, id, slug); err != nil {
		tb.Fatal(err)
	}
}

// Execer runs a statement: a database or a transaction.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type named string

func (n named) StoredName(context.Context, string) (string, error) { return string(n), nil }

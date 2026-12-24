// Package storekey names the rows that belong to a workspace.
//
// A workspace's terms, content memory, AI limit and email choices are stored
// under a key and not under its id. The key is the first address (slug) the
// workspace had, or its id when rows were already stored under that address.
// It stays the same when the address changes, so a change of address moves no
// row.
//
// A key names rows in the database and nothing else. It belongs in no answer,
// link or address.
package storekey

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// unclaimed is the key that all projects nobody has claimed share. A slug has
// no underscore, so no workspace has it.
const unclaimed = "_anon"

// Key names the rows of one workspace. Of makes it, and nothing else does.
type Key struct{ name string }

// String is the value of the key in the database.
func (k Key) String() string { return k.name }

// ErrNoWorkspace says that no workspace has the id.
var ErrNoWorkspace = errors.New("no such workspace")

// Names reads the name that the rows of a workspace are stored under. It
// answers ErrNoWorkspace when no workspace has the id.
type Names interface {
	StoredName(ctx context.Context, workspaceID string) (string, error)
}

// Of returns the key of the workspace with the id. A project nobody has
// claimed has no workspace, and its id is empty.
func Of(ctx context.Context, names Names, workspaceID string) (Key, error) {
	if workspaceID == "" {
		return Key{name: unclaimed}, nil
	}
	name, err := names.StoredName(ctx, workspaceID)
	if err != nil {
		return Key{}, fmt.Errorf("find the rows of workspace %q: %w", workspaceID, err)
	}
	if name == "" {
		return Key{}, fmt.Errorf("find the rows of workspace %q: it has no key", workspaceID)
	}
	return Key{name: name}, nil
}

// Querier runs a query: a database or a transaction.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// In reads the names from the workspaces table of db.
func In(db Querier) Names { return table{db} }

type table struct{ db Querier }

// StoredName implements Names. An empty store_key says that the address never
// changed.
func (t table) StoredName(ctx context.Context, workspaceID string) (string, error) {
	var name string
	err := t.db.QueryRowContext(ctx,
		`SELECT COALESCE(NULLIF(store_key, ''), slug) FROM workspaces WHERE id = $1`, workspaceID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNoWorkspace
	}
	return name, err
}

// Owner is the workspace that has a key.
type Owner struct {
	ID   string
	Slug string // its address at present
}

// Owners returns the workspaces that have the stored names, by name. A name
// that no workspace has any more is left out.
func Owners(ctx context.Context, db Querier, names []string) (map[string]Owner, error) {
	owners := make(map[string]Owner, len(names))
	if len(names) == 0 {
		return owners, nil
	}
	rows, err := db.QueryContext(ctx,
		`SELECT COALESCE(NULLIF(store_key, ''), slug), id, slug FROM workspaces
		 WHERE COALESCE(NULLIF(store_key, ''), slug) = ANY($1)`, names)
	if err != nil {
		return nil, fmt.Errorf("find the workspaces of stored rows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var o Owner
		if err := rows.Scan(&name, &o.ID, &o.Slug); err != nil {
			return nil, fmt.Errorf("find the workspaces of stored rows: %w", err)
		}
		owners[name] = o
	}
	return owners, rows.Err()
}

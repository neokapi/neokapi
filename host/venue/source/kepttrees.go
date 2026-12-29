package source

import (
	"context"
	"path/filepath"

	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/storage"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

const (
	// treesFileName is the database of the trees a checkout has kept, in its
	// cache directory.
	treesFileName = "trees.db"
	// keptTreeLimit is how many answers a checkout keeps: a push, a preview and
	// a pull each ask for a tree of their own.
	keptTreeLimit = 4
)

// keptTrees is the apiclient.TreeKeeper of a checkout. Its database is open only
// while an answer is read or written.
type keptTrees struct {
	open func() (*storage.DB, error)
}

// keptTreesOf returns the trees kept in the state of a checkout.
func keptTreesOf(layout coreproj.Layout) keptTrees {
	return keptTrees{open: func() (*storage.DB, error) {
		if err := coreproj.EnsureLayout(layout); err != nil {
			return nil, err
		}
		return storage.Open(filepath.Join(layout.CacheDir(), treesFileName))
	}}
}

var keptTreeMigrations = []storage.Migration{{
	Version:     1,
	Description: "the last answer to each request for a tree, the last used one with the highest number",
	SQL: `CREATE TABLE trees (
		request TEXT PRIMARY KEY,
		tag     TEXT NOT NULL,
		body    BLOB NOT NULL,
		used    INTEGER NOT NULL
	);`,
}}

func (k keptTrees) with(do func(db *storage.DB) error) error {
	db, err := k.open()
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if err := storage.Migrate(db, "kept_tree_migrations", keptTreeMigrations); err != nil {
		return err
	}
	return do(db)
}

// Load implements apiclient.TreeKeeper.
func (k keptTrees) Load(ctx context.Context, request string) (t apiclient.KeptTree, err error) {
	err = k.with(func(db *storage.DB) error {
		return db.QueryRowContext(ctx, `SELECT tag, body FROM trees WHERE request = ?`, request).Scan(&t.Tag, &t.Body)
	})
	return t, err
}

// Save implements apiclient.TreeKeeper. It removes the answers over
// keptTreeLimit that were used longest ago.
func (k keptTrees) Save(ctx context.Context, request string, t apiclient.KeptTree) error {
	return k.with(func(db *storage.DB) error {
		if _, err := db.ExecContext(ctx, `INSERT INTO trees (request, tag, body, used)
			VALUES (?, ?, ?, (SELECT COALESCE(MAX(used), 0) + 1 FROM trees))
			ON CONFLICT (request) DO UPDATE SET tag = excluded.tag, body = excluded.body, used = excluded.used`,
			request, t.Tag, t.Body); err != nil {
			return err
		}
		_, err := db.ExecContext(ctx, `DELETE FROM trees WHERE request NOT IN
			(SELECT request FROM trees ORDER BY used DESC LIMIT ?)`, keptTreeLimit)
		return err
	})
}

// Retag implements apiclient.TreeKeeper.
func (k keptTrees) Retag(ctx context.Context, request, had, tag string) error {
	return k.with(func(db *storage.DB) error {
		_, err := db.ExecContext(ctx, `UPDATE trees SET tag = ?, used = (SELECT MAX(used) + 1 FROM trees)
			WHERE request = ? AND tag = ?`, tag, request, had)
		return err
	})
}

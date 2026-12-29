// Package firstseen stores the first record of each translation that has no other
// record.
//
// Somebody can write a translation outside kapi: in an editor, or before the
// project used kapi. The block history (core/history) has no change for it, and
// nobody has decided on it. The first run that reads such a translation stores
// what it finds: the block, the original beside the translation, and the
// translation. When the original changes later and the translation does not, the
// pair here shows which original was beside it before.
//
// A first record is no change and no decision. It is in the projection of one
// checkout, so it is in no log, no history and no export, and it is not sent to a
// server.
package firstseen

import (
	"context"
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/core/storage"
)

// Pair is a translation and the original that was beside it.
type Pair struct {
	// Block is the name the block had.
	Block string
	// Source is the hash of the original's text (state.SourceHash).
	Source string
	// Translation is the revision of the translation (model.TargetRevision).
	Translation string
}

// File is one document in one language, as a run read it.
type File struct {
	// Doc is the document's key, and Edition the language as the block history
	// spells it.
	Doc, Edition string
	// Digest identifies the bytes that were read, of the document and of its
	// translation.
	Digest string
	// Changed is how many of Pairs have another original than the document had
	// at that reading.
	Changed int
	Pairs   []Pair
}

// Reading is what is known of the last reading of a file.
type Reading struct {
	Digest  string
	Changed int
	// Holds reports whether the file has first records.
	Holds bool
}

// Key names a file: the document and the edition.
type Key struct{ Doc, Edition string }

// Store is the first records of a checkout.
type Store struct {
	db *storage.DB
}

const migrationsTable = "firstseen"

var migrations = []storage.Migration{{
	Version:     1,
	Description: "the first record of a translation",
	// Two blocks of a file can have the same name over time, each with another
	// translation, so the translation is part of the key.
	SQL: `
CREATE TABLE IF NOT EXISTS first_seen_file (
    id      INTEGER PRIMARY KEY,
    doc     TEXT NOT NULL,
    edition TEXT NOT NULL,
    digest  TEXT NOT NULL DEFAULT '',
    changed INTEGER NOT NULL DEFAULT 0,
    UNIQUE (doc, edition)
);
CREATE TABLE IF NOT EXISTS first_seen (
    file        INTEGER NOT NULL,
    block       TEXT NOT NULL,
    translation TEXT NOT NULL,
    source      TEXT NOT NULL,
    PRIMARY KEY (file, block, translation)
) WITHOUT ROWID;`,
}}

// Open binds the first records to a database, creating their tables.
func Open(db *storage.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("firstseen: no database")
	}
	if err := storage.Migrate(db, migrationsTable, migrations); err != nil {
		return nil, fmt.Errorf("firstseen: migrate: %w", err)
	}
	return &Store{db: db}, nil
}

// Readings returns the last reading of every file.
func (s *Store) Readings(ctx context.Context) (map[Key]Reading, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT doc, edition, digest, changed, EXISTS (SELECT 1 FROM first_seen p WHERE p.file = f.id) FROM first_seen_file f`)
	if err != nil {
		return nil, fmt.Errorf("firstseen: read the files: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[Key]Reading{}
	for rows.Next() {
		var k Key
		var r Reading
		if err := rows.Scan(&k.Doc, &k.Edition, &r.Digest, &r.Changed, &r.Holds); err != nil {
			return nil, fmt.Errorf("firstseen: read the files: %w", err)
		}
		out[k] = r
	}
	return out, rows.Err()
}

// Pairs returns the first records of a file, in the order of the names.
func (s *Store) Pairs(ctx context.Context, k Key) ([]Pair, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT p.block, p.source, p.translation FROM first_seen p
JOIN first_seen_file f ON f.id = p.file
WHERE f.doc = ? AND f.edition = ? ORDER BY p.block, p.translation`, k.Doc, k.Edition)
	if err != nil {
		return nil, fmt.Errorf("firstseen: read %s@%s: %w", k.Doc, k.Edition, err)
	}
	defer func() { _ = rows.Close() }()
	var out []Pair
	for rows.Next() {
		var p Pair
		if err := rows.Scan(&p.Block, &p.Source, &p.Translation); err != nil {
			return nil, fmt.Errorf("firstseen: read %s@%s: %w", k.Doc, k.Edition, err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Put stores the readings in one transaction. The pairs of a file replace the
// ones it had.
func (s *Store) Put(ctx context.Context, files []File) error {
	if len(files) == 0 {
		return nil
	}
	return s.write(ctx, func(tx *storage.Tx) error {
		pair, err := tx.PrepareContext(ctx, `INSERT INTO first_seen (file, block, translation, source) VALUES (?, ?, ?, ?)
ON CONFLICT (file, block, translation) DO UPDATE SET source = excluded.source`)
		if err != nil {
			return err
		}
		defer func() { _ = pair.Close() }()
		for _, f := range files {
			id, err := fileID(ctx, tx, f)
			if err != nil {
				return fmt.Errorf("%s@%s: %w", f.Doc, f.Edition, err)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM first_seen WHERE file = ?`, id); err != nil {
				return fmt.Errorf("%s@%s: %w", f.Doc, f.Edition, err)
			}
			for _, p := range f.Pairs {
				if _, err := pair.ExecContext(ctx, id, p.Block, p.Translation, p.Source); err != nil {
					return fmt.Errorf("%s %s@%s: %w", f.Doc, p.Block, f.Edition, err)
				}
			}
		}
		return nil
	})
}

// fileID stores the reading of a file and returns its row.
func fileID(ctx context.Context, tx *storage.Tx, f File) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `INSERT INTO first_seen_file (doc, edition, digest, changed) VALUES (?, ?, ?, ?)
ON CONFLICT (doc, edition) DO UPDATE SET digest = excluded.digest, changed = excluded.changed RETURNING id`,
		f.Doc, f.Edition, f.Digest, f.Changed).Scan(&id)
	return id, err
}

// Stamp stores the digests of files that kapi wrote itself. Their pairs stay as
// they are: each block that kapi wrote has a change in the block history.
func (s *Store) Stamp(ctx context.Context, digests map[Key]string) error {
	if len(digests) == 0 {
		return nil
	}
	return s.write(ctx, func(tx *storage.Tx) error {
		for k, digest := range digests {
			if _, err := tx.ExecContext(ctx, `INSERT INTO first_seen_file (doc, edition, digest) VALUES (?, ?, ?)
ON CONFLICT (doc, edition) DO UPDATE SET digest = excluded.digest`, k.Doc, k.Edition, digest); err != nil {
				return fmt.Errorf("%s@%s: %w", k.Doc, k.Edition, err)
			}
		}
		return nil
	})
}

func (s *Store) write(ctx context.Context, fn func(*storage.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("firstseen: write: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return fmt.Errorf("firstseen: write: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("firstseen: write: %w", err)
	}
	return nil
}

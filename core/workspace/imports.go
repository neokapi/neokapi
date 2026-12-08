package workspace

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/core/storage"
)

// importsMigrationsTable is the import-stamp table's own migration ledger
// inside `workspace.db`. The project registry, the widened rules, the agent
// sessions, the operation log and the context graph each keep one, which is
// what lets them share the file without replaying each other's migrations.
const importsMigrationsTable = "workspace_imports_migrations"

var importsMigrations = []storage.Migration{{
	Version:     1,
	Description: "context files a checkout has read into the workspace",
	SQL: `
CREATE TABLE IF NOT EXISTS workspace_context_imports (
    project  TEXT NOT NULL,
    checkout TEXT NOT NULL,
    path     TEXT NOT NULL,
    digest   TEXT NOT NULL,
    read_at  TEXT NOT NULL,
    PRIMARY KEY (project, checkout, path)
);`,
}}

// ContextImportStamp is one context file a checkout has read into the
// workspace, and the bytes it held when it was read, or a pass that ran over
// the checkout (Path).
//
// The rows an import writes live in the workspace, shared by every checkout of
// the project, so the stamp lives beside them (#2918).
//
// The project and the checkout are both part of the key. A clone reads a file
// whose bytes it has not read, unless they are the bytes the project last took
// in from that path (LastContextImports). A checkout whose recipe comes to name
// a different project reads its files into that project's store.
type ContextImportStamp struct {
	// Project is the project whose store the file was read into.
	Project ProjectKey
	// Checkout is the absolute path of the checkout root, normalized by
	// whatever wrote the stamp.
	Checkout string
	// Path names the file inside that checkout, project-relative and
	// slash-separated. A Path that begins with "/" names a pass that ran over
	// the checkout, not a file, and its stamp carries no Digest.
	Path string
	// Digest is the SHA-256 of the bytes that were read, as lower-case hex.
	Digest string
	// At is when the file was read, in UTC. A zero value takes the moment of
	// the write.
	At time.Time
}

// ErrNoImportStamp reports an import stamp that names no checkout or no file.
var ErrNoImportStamp = errors.New("workspace: an import stamp needs a checkout and a path")

// imports brings the import-stamp schema up to date on first use. The registry
// database is shared, so the migration runs from here rather than from Open,
// and a read-only workspace skips it the way Open skips the registry's.
func (w *Workspace) imports() (*storage.DB, error) {
	if w.backend.Describe().ReadOnly {
		return w.registry, nil
	}
	w.importsOnce.Do(func() {
		w.importsErr = storage.Migrate(w.registry, importsMigrationsTable, importsMigrations)
	})
	if w.importsErr != nil {
		return nil, fmt.Errorf("workspace: migrate import stamps: %w", w.importsErr)
	}
	return w.registry, nil
}

// NoteContextImports records what a checkout read, replacing whatever an
// earlier read of the same file in the same checkout recorded.
func (w *Workspace) NoteContextImports(ctx context.Context, stamps ...ContextImportStamp) error {
	if len(stamps) == 0 {
		return nil
	}
	for _, s := range stamps {
		if s.Checkout == "" || s.Path == "" {
			return ErrNoImportStamp
		}
	}
	if w.backend.Describe().ReadOnly {
		return ErrReadOnly
	}
	db, err := w.imports()
	if err != nil {
		return err
	}
	for _, s := range stamps {
		at := s.At
		if at.IsZero() {
			at = time.Now()
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO workspace_context_imports (project, checkout, path, digest, read_at) VALUES (?, ?, ?, ?, ?)
ON CONFLICT(project, checkout, path) DO UPDATE SET
    digest = excluded.digest,
    read_at = excluded.read_at`,
			string(s.Project), s.Checkout, s.Path, s.Digest, at.UTC().Format(time.RFC3339Nano)); err != nil {
			return fmt.Errorf("workspace: note import of %s: %w", s.Path, err)
		}
	}
	return nil
}

// ContextImports reports what one checkout has read into one project, in path
// order. A checkout that has read nothing reports nothing.
func (w *Workspace) ContextImports(ctx context.Context, project ProjectKey, checkout string) ([]ContextImportStamp, error) {
	if checkout == "" {
		return nil, ErrNoImportStamp
	}
	db, err := w.imports()
	if err != nil {
		return nil, err
	}
	if w.backend.Describe().ReadOnly && !importTableExists(ctx, db) {
		// A workspace opened for reading alone never ran the migration, so
		// there may be no table to read. Nothing read is the honest answer.
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `
SELECT project, checkout, path, digest, read_at FROM workspace_context_imports
WHERE project = ? AND checkout = ? ORDER BY path`, string(project), checkout)
	if err != nil {
		return nil, fmt.Errorf("workspace: list import stamps: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []ContextImportStamp
	for rows.Next() {
		var (
			s    ContextImportStamp
			key  string
			read string
		)
		if err := rows.Scan(&key, &s.Checkout, &s.Path, &s.Digest, &read); err != nil {
			return nil, fmt.Errorf("workspace: list import stamps: %w", err)
		}
		s.Project = ProjectKey(key)
		s.At = parseSessionTime(read)
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("workspace: list import stamps: %w", err)
	}
	return out, nil
}

// importTableExists reports whether the import-stamp table has been created.
// Only a read-only workspace asks: every writable one runs the migration first.
func importTableExists(ctx context.Context, db *storage.DB) bool {
	var name string
	err := db.QueryRowContext(ctx,
		`SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'workspace_context_imports'`).Scan(&name)
	return err == nil && name != ""
}

// LastContextImports reports, for each file one project's checkouts have read,
// the stamp of the most recent read by any checkout, in path order. That stamp
// names the bytes the project's store last took in from the file.
//
// An import compares a file with it as well as with its own checkout's stamp.
// Two clones holding the same bytes then read them once between them, and a
// profile or concept edited in the store since stays as edited until a
// checkout brings the file different bytes.
func (w *Workspace) LastContextImports(ctx context.Context, project ProjectKey) ([]ContextImportStamp, error) {
	db, err := w.imports()
	if err != nil {
		return nil, err
	}
	if w.backend.Describe().ReadOnly && !importTableExists(ctx, db) {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `
SELECT project, checkout, path, digest, read_at FROM workspace_context_imports
WHERE project = ? ORDER BY path, checkout`, string(project))
	if err != nil {
		return nil, fmt.Errorf("workspace: list import stamps: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []ContextImportStamp
	for rows.Next() {
		var (
			s    ContextImportStamp
			key  string
			read string
		)
		if err := rows.Scan(&key, &s.Checkout, &s.Path, &s.Digest, &read); err != nil {
			return nil, fmt.Errorf("workspace: list import stamps: %w", err)
		}
		s.Project = ProjectKey(key)
		s.At = parseSessionTime(read)
		if n := len(out); n > 0 && out[n-1].Path == s.Path {
			if s.At.After(out[n-1].At) {
				out[n-1] = s
			}
			continue
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("workspace: list import stamps: %w", err)
	}
	return out, nil
}

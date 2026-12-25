package sqlitestore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// queryer is what the context object reads and writes run on: the database,
// a transaction, or one connection holding a transaction.
type queryer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// ListContextObjects implements platstore.ContextObjectStore.
func (s *SQLiteStore) ListContextObjects(ctx context.Context, projectID, dir string) ([]string, error) {
	return listContextObjects(ctx, s.db, projectID, dir)
}

func listContextObjects(ctx context.Context, q queryer, projectID, dir string) ([]string, error) {
	if err := storeutil.CheckContextDir(dir); err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx,
		`SELECT name FROM context_objects WHERE project_id = ? AND substr(name, 1, ?) = ?`,
		projectID, len(dir), dir)
	if err != nil {
		return nil, fmt.Errorf("list context objects under %s: %w", dir, err)
	}
	defer rows.Close()
	names := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("list context objects under %s: %w", dir, err)
		}
		if strings.HasPrefix(name, dir) {
			names = append(names, name)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list context objects under %s: %w", dir, err)
	}
	slices.Sort(names)
	return names, nil
}

// GetContextObject implements platstore.ContextObjectStore.
func (s *SQLiteStore) GetContextObject(ctx context.Context, projectID, name string) (*platstore.ContextObject, error) {
	return getContextObject(ctx, s.db, projectID, name)
}

func getContextObject(ctx context.Context, q queryer, projectID, name string) (*platstore.ContextObject, error) {
	if err := storeutil.CheckContextObjectName(name); err != nil {
		return nil, err
	}
	obj := platstore.ContextObject{Name: name}
	var at string
	err := q.QueryRowContext(ctx,
		`SELECT data, sha256, pushed_by, pushed_tool, pushed_token, pushed_claim, pushed_server, pushed_at FROM context_objects WHERE project_id = ? AND name = ?`,
		projectID, name).Scan(&obj.Data, &obj.SHA256, &obj.PushedBy.UserID, &obj.PushedBy.Tool, &obj.PushedBy.TokenID, &obj.PushedBy.Claim, &obj.PushedBy.Server, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", platstore.ErrNoContextObject, name)
	}
	if err != nil {
		return nil, fmt.Errorf("read context object %s: %w", name, err)
	}
	if obj.Data == nil {
		obj.Data = []byte{}
	}
	if obj.PushedAt, err = storeutil.ParseStoredTime("pushed_at", at); err != nil {
		return nil, fmt.Errorf("context object %s: %w", name, err)
	}
	return &obj, nil
}

// StreamContextObjects implements platstore.ContextObjectStreamer.
func (s *SQLiteStore) StreamContextObjects(ctx context.Context, projectID string, names []string, fn func(*platstore.ContextObject) error) error {
	return streamContextObjects(ctx, s.db, projectID, names, fn)
}

// streamContextObjectsBatch is the most names one query binds, well under
// SQLite's limit on a statement's variables.
const streamContextObjectsBatch = 500

// streamContextObjects reads the named objects, one query per
// streamContextObjectsBatch names, and hands each to fn as its row arrives,
// in name order.
func streamContextObjects(ctx context.Context, q queryer, projectID string, names []string, fn func(*platstore.ContextObject) error) error {
	for batch := range slices.Chunk(slices.Sorted(slices.Values(names)), streamContextObjectsBatch) {
		if err := streamContextObjectBatch(ctx, q, projectID, batch, fn); err != nil {
			return err
		}
	}
	return nil
}

func streamContextObjectBatch(ctx context.Context, q queryer, projectID string, names []string, fn func(*platstore.ContextObject) error) error {
	args := make([]any, 0, len(names)+1)
	args = append(args, projectID)
	marks := make([]string, len(names))
	for i, name := range names {
		if err := storeutil.CheckContextObjectName(name); err != nil {
			return err
		}
		marks[i] = "?"
		args = append(args, name)
	}
	rows, err := q.QueryContext(ctx,
		`SELECT name, data, sha256, pushed_by, pushed_tool, pushed_token, pushed_claim, pushed_server, pushed_at FROM context_objects WHERE project_id = ? AND name IN (`+strings.Join(marks, ", ")+`) ORDER BY name`,
		args...)
	if err != nil {
		return fmt.Errorf("read context objects: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		obj := platstore.ContextObject{}
		var at string
		if err := rows.Scan(&obj.Name, &obj.Data, &obj.SHA256, &obj.PushedBy.UserID, &obj.PushedBy.Tool, &obj.PushedBy.TokenID, &obj.PushedBy.Claim, &obj.PushedBy.Server, &at); err != nil {
			return fmt.Errorf("read context objects: %w", err)
		}
		if obj.Data == nil {
			obj.Data = []byte{}
		}
		if obj.PushedAt, err = storeutil.ParseStoredTime("pushed_at", at); err != nil {
			return fmt.Errorf("context object %s: %w", obj.Name, err)
		}
		if err := fn(&obj); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read context objects: %w", err)
	}
	return nil
}

// PutContextObjects implements platstore.ContextObjectStore. The first
// statement of the transaction is an insert, so the transaction takes the
// write lock before it reads, and a concurrent push waits on the busy timeout
// rather than failing on a stale snapshot.
func (s *SQLiteStore) PutContextObjects(ctx context.Context, projectID string, pushedBy platstore.Pusher, batch []platstore.ContextObject) error {
	if err := checkContextBatch(pushedBy, batch); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("put context objects: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := putContextObjects(ctx, tx, projectID, pushedBy, batch); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("put context objects: %w", err)
	}
	return nil
}

// putContextObjectsTx writes batch on tx, whose owner commits it.
func putContextObjectsTx(ctx context.Context, tx storage.Runner, projectID string, pushedBy platstore.Pusher, batch []platstore.ContextObject) error {
	return putContextObjects(ctx, tx, projectID, pushedBy, batch)
}

// checkContextBatch refuses an object outside the context layout, and a
// pusher the object's name does not admit, before anything is written.
func checkContextBatch(pushedBy platstore.Pusher, batch []platstore.ContextObject) error {
	for _, obj := range batch {
		if err := storeutil.CheckContextObject(obj.Name, obj.Data); err != nil {
			return err
		}
		if err := storeutil.CheckPusher(obj.Name, obj.Data, pushedBy); err != nil {
			return err
		}
	}
	return nil
}

// putContextObjects writes batch on q, which holds a transaction. A name held
// with other bytes is a *platstore.ContextObjectExistsError; the caller rolls
// the transaction back.
func putContextObjects(ctx context.Context, q queryer, projectID string, pushedBy platstore.Pusher, batch []platstore.ContextObject) error {
	at := time.Now().UTC().Format(time.RFC3339Nano)
	var created []string
	for _, obj := range batch {
		data := obj.Data
		if data == nil {
			data = []byte{}
		}
		res, err := q.ExecContext(ctx,
			`INSERT INTO context_objects (project_id, name, data, sha256, pushed_by, pushed_tool, pushed_token, pushed_claim, pushed_server, pushed_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(project_id, name) DO NOTHING`,
			projectID, obj.Name, data, storeutil.ContextObjectDigest(data), pushedBy.UserID, pushedBy.Tool, pushedBy.TokenID, pushedBy.Claim, pushedBy.Server, at)
		if err != nil {
			return fmt.Errorf("put context object %s: %w", obj.Name, err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return fmt.Errorf("put context object %s: %w", obj.Name, err)
		} else if n == 1 {
			created = append(created, obj.Name)
			continue
		}
		var held []byte
		if err := q.QueryRowContext(ctx,
			`SELECT data FROM context_objects WHERE project_id = ? AND name = ?`,
			projectID, obj.Name).Scan(&held); err != nil {
			return fmt.Errorf("read held context object %s: %w", obj.Name, err)
		}
		if !bytes.Equal(held, data) {
			return &platstore.ContextObjectExistsError{Name: obj.Name}
		}
	}
	// A segment this put created holds its writer id for the pusher; one the
	// project held with the same bytes changes nothing.
	return storeutil.BindWriters(ctx, q, sqliteWriterSQL, projectID, pushedBy, created, true)
}

// sqliteWriterSQL is the writer binding (storeutil.BindWriters) in SQLite.
var sqliteWriterSQL = storeutil.WriterSQL{
	Claim: `INSERT INTO context_writers (project_id, writer, holder_user, holder_claim)
		VALUES (?, ?, ?, ?) ON CONFLICT(project_id, writer) DO NOTHING`,
	Holder:   `SELECT holder_user, holder_claim FROM context_writers WHERE project_id = ? AND writer = ?`,
	Redeemer: `SELECT user_id FROM context_claim_redeemers WHERE project_id = ?`,
	TakeOver: `UPDATE context_writers SET holder_user = ?, holder_claim = '' WHERE project_id = ? AND writer = ?`,
}

// CheckContextWriters implements platstore.ContextWriterStore.
func (s *SQLiteStore) CheckContextWriters(ctx context.Context, projectID string, pushedBy platstore.Pusher, names []string) error {
	return storeutil.BindWriters(ctx, s.db, sqliteWriterSQL, projectID, pushedBy, names, false)
}

// RecordClaimRedeemer implements platstore.ContextWriterStore.
func (s *SQLiteStore) RecordClaimRedeemer(ctx context.Context, projectID, userID string) error {
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO context_claim_redeemers (project_id, user_id) VALUES (?, ?)
		 ON CONFLICT(project_id) DO NOTHING`, projectID, userID); err != nil {
		return fmt.Errorf("record who redeemed the claim of %s: %w", projectID, err)
	}
	return nil
}

// ContextObjectVersions implements platstore.ContextObjectStore.
func (s *SQLiteStore) ContextObjectVersions(ctx context.Context, projectID, dir string) (map[string]platstore.ObjectVersion, error) {
	return contextObjectVersions(ctx, s.db, projectID, dir)
}

func contextObjectVersions(ctx context.Context, q queryer, projectID, dir string) (map[string]platstore.ObjectVersion, error) {
	if err := storeutil.CheckContextDir(dir); err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx,
		`SELECT name, sha256, pushed_at FROM context_objects WHERE project_id = ? AND substr(name, 1, ?) = ?`,
		projectID, len(dir), dir)
	if err != nil {
		return nil, fmt.Errorf("list the versions of context objects under %s: %w", dir, err)
	}
	defer rows.Close()
	out := map[string]platstore.ObjectVersion{}
	for rows.Next() {
		var obj platstore.ContextObject
		var at string
		if err := rows.Scan(&obj.Name, &obj.SHA256, &at); err != nil {
			return nil, fmt.Errorf("list the versions of context objects under %s: %w", dir, err)
		}
		if obj.PushedAt, err = storeutil.ParseStoredTime("pushed_at", at); err != nil {
			return nil, fmt.Errorf("list the versions of context objects under %s: %w", dir, err)
		}
		if strings.HasPrefix(obj.Name, dir) {
			out[obj.Name] = obj.Version()
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the versions of context objects under %s: %w", dir, err)
	}
	return out, nil
}

// ContextKey implements platstore.ContextObjectStore.
func (s *SQLiteStore) ContextKey(ctx context.Context, projectID string) (string, error) {
	return contextKey(ctx, s.db, projectID)
}

func contextKey(ctx context.Context, q queryer, projectID string) (string, error) {
	var key string
	err := q.QueryRowContext(ctx, `SELECT context_key FROM projects WHERE id = ?`, projectID).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: %s", platstore.ErrNoContextProject, projectID)
	}
	if err != nil {
		return "", fmt.Errorf("read the context key of project %s: %w", projectID, err)
	}
	return key, nil
}

// BindContextKey implements platstore.ContextObjectStore. The update binds
// only an unbound project, so of two first pushes naming different keys the
// one that writes first binds and the other reads its key back.
func (s *SQLiteStore) BindContextKey(ctx context.Context, projectID, key string) (string, error) {
	return bindContextKey(ctx, s.db, projectID, key)
}

func bindContextKey(ctx context.Context, q queryer, projectID, key string) (string, error) {
	if key == "" {
		return "", errors.New("bind a context key: the key is empty")
	}
	if _, err := q.ExecContext(ctx,
		`UPDATE projects SET context_key = ? WHERE id = ? AND context_key = ''`, key, projectID); err != nil {
		return "", fmt.Errorf("bind the context key of project %s: %w", projectID, err)
	}
	return contextKey(ctx, q, projectID)
}

// InContextTx implements platstore.ContextTxStore. The transaction begins
// immediate, holding the database's write lock from its first statement, so
// what it reads is what it writes over: a concurrent writer waits on the busy
// timeout rather than committing between the reading and the writing.
func (s *SQLiteStore) InContextTx(ctx context.Context, fn func(ctx context.Context, tx platstore.ContextTx) error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("begin a context transaction: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("begin a context transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			// The context may be what ended the work, so the rollback runs
			// without its cancellation.
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	if err := fn(ctx, contextTx{q: conn}); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit a context transaction: %w", err)
	}
	committed = true
	return nil
}

// contextTx is platstore.ContextTx on one connection holding a transaction.
type contextTx struct{ q queryer }

func (t contextTx) ListContextObjects(ctx context.Context, projectID, dir string) ([]string, error) {
	return listContextObjects(ctx, t.q, projectID, dir)
}

func (t contextTx) ContextObjectVersions(ctx context.Context, projectID, dir string) (map[string]platstore.ObjectVersion, error) {
	return contextObjectVersions(ctx, t.q, projectID, dir)
}

// VersionsIn implements platstore.ContextTx.
func (t contextTx) VersionsIn(ctx context.Context, projectIDs, dirs []string) (map[string]map[string]platstore.ObjectVersion, error) {
	out := map[string]map[string]platstore.ObjectVersion{}
	for _, project := range projectIDs {
		for _, dir := range dirs {
			versions, err := contextObjectVersions(ctx, t.q, project, dir)
			if err != nil {
				return nil, err
			}
			if len(versions) == 0 {
				continue
			}
			if out[project] == nil {
				out[project] = map[string]platstore.ObjectVersion{}
			}
			maps.Copy(out[project], versions)
		}
	}
	return out, nil
}

func (t contextTx) GetContextObject(ctx context.Context, projectID, name string) (*platstore.ContextObject, error) {
	return getContextObject(ctx, t.q, projectID, name)
}

func (t contextTx) StreamContextObjects(ctx context.Context, projectID string, names []string, fn func(*platstore.ContextObject) error) error {
	return streamContextObjects(ctx, t.q, projectID, names, fn)
}

func (t contextTx) ContextKey(ctx context.Context, projectID string) (string, error) {
	return contextKey(ctx, t.q, projectID)
}

func (t contextTx) BindContextKey(ctx context.Context, projectID, key string) (string, error) {
	return bindContextKey(ctx, t.q, projectID, key)
}

func (t contextTx) PutContextObjects(ctx context.Context, projectID string, pushedBy platstore.Pusher, batch []platstore.ContextObject) error {
	if err := checkContextBatch(pushedBy, batch); err != nil {
		return err
	}
	return putContextObjects(ctx, t.q, projectID, pushedBy, batch)
}

// WorkspaceProjects implements platstore.ContextTx.
func (t contextTx) WorkspaceProjects(ctx context.Context, projectID string) ([]platstore.ContextProject, error) {
	rows, err := t.q.QueryContext(ctx, `
		SELECT p.id, p.context_key, p.default_source_language FROM projects p, projects self
		WHERE self.id = ? AND p.archived = 0
		  AND (p.id = self.id OR (self.workspace_id <> '' AND p.workspace_id = self.workspace_id))
		ORDER BY p.id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list the projects beside project %s: %w", projectID, err)
	}
	defer rows.Close()
	var out []platstore.ContextProject
	for rows.Next() {
		var p platstore.ContextProject
		if err := rows.Scan(&p.ID, &p.Key, &p.Language); err != nil {
			return nil, fmt.Errorf("list the projects beside project %s: %w", projectID, err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// LockContext implements platstore.ContextTx. InContextTx begins every
// context transaction immediate, so it holds the database's write lock, and
// with it every project's log, from its first statement:
// TestInContextTx_SerializesWriters pins that.
func (contextTx) LockContext(context.Context, string) error { return nil }

// LockWorkspace implements platstore.ContextTx, as LockContext does: the
// database's write lock covers every log of every workspace.
func (contextTx) LockWorkspace(context.Context, string) error { return nil }

var (
	_ platstore.ContextObjectStore = (*SQLiteStore)(nil)
	_ platstore.ContextTxStore     = (*SQLiteStore)(nil)
)

var _ platstore.ContextWriterStore = (*SQLiteStore)(nil)

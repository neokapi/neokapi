package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// ListContextObjects implements platstore.ContextObjectStore.
func (s *PostgresStore) ListContextObjects(ctx context.Context, projectID, dir string) ([]string, error) {
	return listContextObjects(ctx, s.db, projectID, dir)
}

func listContextObjects(ctx context.Context, q Runner, projectID, dir string) ([]string, error) {
	return queryContextNames(ctx, q, dir,
		`SELECT name FROM context_objects WHERE project_id = $1 AND starts_with(name, $2)`,
		projectID, dir)
}

var _ platstore.ContextObjectChangesReader = (*PostgresStore)(nil)

// ListContextObjectsSince implements platstore.ContextObjectChangesReader.
// The position is a transaction id, read and compared as
// ListUnitDecisionsSince reads and compares it. A trigger stamps every row
// with the transaction that created it (written_xid, version 105). The
// position returned is the oldest transaction still running when the read
// began, so an object whose transaction commits later is listed from it.
func (s *PostgresStore) ListContextObjectsSince(ctx context.Context, projectID, dir string, since int64) ([]string, int64, bool, error) {
	var position, horizon int64
	if err := s.db.QueryRowContext(ctx,
		`SELECT pg_snapshot_xmin(pg_current_snapshot())::text::bigint,
			pg_snapshot_xmax(pg_current_snapshot())::text::bigint`).Scan(&position, &horizon); err != nil {
		return nil, 0, false, fmt.Errorf("read the context object position: %w", err)
	}
	if since <= 0 || since > horizon {
		names, err := listContextObjects(ctx, s.db, projectID, dir)
		return names, position, false, err
	}
	names, err := queryContextNames(ctx, s.db, dir,
		`SELECT name FROM context_objects WHERE project_id = $1 AND starts_with(name, $2) AND written_xid >= $3::text::xid8`,
		projectID, dir, strconv.FormatInt(since, 10))
	return names, position, true, err
}

// queryContextNames runs a read that selects the names of objects under dir.
func queryContextNames(ctx context.Context, q Runner, dir, query string, args ...any) ([]string, error) {
	if err := storeutil.CheckContextDir(dir); err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, query, args...)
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
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list context objects under %s: %w", dir, err)
	}
	// Byte order, which the database's collation does not promise.
	slices.Sort(names)
	return names, nil
}

// GetContextObject implements platstore.ContextObjectStore.
func (s *PostgresStore) GetContextObject(ctx context.Context, projectID, name string) (*platstore.ContextObject, error) {
	return getContextObject(ctx, s.db, projectID, name)
}

func getContextObject(ctx context.Context, q Runner, projectID, name string) (*platstore.ContextObject, error) {
	if err := storeutil.CheckContextObjectName(name); err != nil {
		return nil, err
	}
	obj := platstore.ContextObject{Name: name}
	err := q.QueryRowContext(ctx,
		`SELECT data, sha256, pushed_by, pushed_tool, pushed_token, pushed_claim, pushed_server, pushed_at FROM context_objects WHERE project_id = $1 AND name = $2`,
		projectID, name).Scan(&obj.Data, &obj.SHA256, &obj.PushedBy.UserID, &obj.PushedBy.Tool, &obj.PushedBy.TokenID, &obj.PushedBy.Claim, &obj.PushedBy.Server, &obj.PushedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", platstore.ErrNoContextObject, name)
	}
	if err != nil {
		return nil, fmt.Errorf("read context object %s: %w", name, err)
	}
	obj.PushedAt = obj.PushedAt.UTC()
	return &obj, nil
}

// StreamContextObjects implements platstore.ContextObjectStreamer.
func (s *PostgresStore) StreamContextObjects(ctx context.Context, projectID string, names []string, fn func(*platstore.ContextObject) error) error {
	return streamContextObjects(ctx, s.db, projectID, names, fn)
}

// streamContextObjects reads the named objects in one query and hands each to
// fn as its row arrives, in name order.
func streamContextObjects(ctx context.Context, q Runner, projectID string, names []string, fn func(*platstore.ContextObject) error) error {
	for _, name := range names {
		if err := storeutil.CheckContextObjectName(name); err != nil {
			return err
		}
	}
	rows, err := q.QueryContext(ctx,
		`SELECT name, data, sha256, pushed_by, pushed_tool, pushed_token, pushed_claim, pushed_server, pushed_at FROM context_objects WHERE project_id = $1 AND name = ANY($2) ORDER BY name`,
		projectID, names)
	if err != nil {
		return fmt.Errorf("read context objects: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		obj := platstore.ContextObject{}
		if err := rows.Scan(&obj.Name, &obj.Data, &obj.SHA256, &obj.PushedBy.UserID, &obj.PushedBy.Tool, &obj.PushedBy.TokenID, &obj.PushedBy.Claim, &obj.PushedBy.Server, &obj.PushedAt); err != nil {
			return fmt.Errorf("read context objects: %w", err)
		}
		obj.PushedAt = obj.PushedAt.UTC()
		if err := fn(&obj); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read context objects: %w", err)
	}
	return nil
}

// PutContextObjects implements platstore.ContextObjectStore. Each object is
// inserted unless its name is held; a held name's bytes are then compared. Two
// pushes creating one name at once serialize on the primary key: the second
// insert waits for the first to commit and finds its row.
func (s *PostgresStore) PutContextObjects(ctx context.Context, projectID string, pushedBy platstore.Pusher, batch []platstore.ContextObject) error {
	return s.PutContextObjectsThen(ctx, projectID, pushedBy, batch, nil)
}

// PutContextObjectsThen is PutContextObjects, running then on the same
// transaction after the batch is written, so what then writes commits with
// the batch or not at all. A nil then writes the batch alone.
func (s *PostgresStore) PutContextObjectsThen(ctx context.Context, projectID string, pushedBy platstore.Pusher, batch []platstore.ContextObject, then func(ctx context.Context, q Runner) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("put context objects: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := putContextObjectsTx(ctx, tx, projectID, pushedBy, batch); err != nil {
		return err
	}
	if then != nil {
		if err := then(ctx, tx); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("put context objects: %w", err)
	}
	return nil
}

// putContextObjectsTx writes batch on tx and returns how many of its objects
// the project did not hold. A name held with other bytes refuses the batch
// with a *platstore.ContextObjectExistsError; the caller rolls tx back.
func putContextObjectsTx(ctx context.Context, tx Runner, projectID string, pushedBy platstore.Pusher, batch []platstore.ContextObject) (int, error) {
	for _, obj := range batch {
		if err := storeutil.CheckContextObject(obj.Name, obj.Data); err != nil {
			return 0, err
		}
		if err := storeutil.CheckPusher(obj.Name, obj.Data, pushedBy); err != nil {
			return 0, err
		}
	}
	// Names are written in byte order, so two batches that share names
	// take their row locks in one order and cannot deadlock.
	batch = slices.SortedFunc(slices.Values(batch), func(a, b platstore.ContextObject) int {
		return strings.Compare(a.Name, b.Name)
	})
	created := 0
	var createdNames []string
	for _, obj := range batch {
		data := obj.Data
		if data == nil {
			data = []byte{}
		}
		digest := storeutil.ContextObjectDigest(data)
		res, err := tx.ExecContext(ctx,
			`INSERT INTO context_objects (project_id, name, data, sha256, pushed_by, pushed_tool, pushed_token, pushed_claim, pushed_server, pushed_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NOW())
			 ON CONFLICT (project_id, name) DO NOTHING`,
			projectID, obj.Name, data, digest, pushedBy.UserID, pushedBy.Tool, pushedBy.TokenID, pushedBy.Claim, pushedBy.Server)
		if err != nil {
			return 0, fmt.Errorf("put context object %s: %w", obj.Name, err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return 0, fmt.Errorf("put context object %s: %w", obj.Name, err)
		} else if n == 1 {
			created++
			createdNames = append(createdNames, obj.Name)
			continue
		}
		var held []byte
		if err := tx.QueryRowContext(ctx,
			`SELECT data FROM context_objects WHERE project_id = $1 AND name = $2`,
			projectID, obj.Name).Scan(&held); err != nil {
			return 0, fmt.Errorf("read held context object %s: %w", obj.Name, err)
		}
		if !bytes.Equal(held, data) {
			return 0, &platstore.ContextObjectExistsError{Name: obj.Name}
		}
	}
	// A segment this put created holds its writer id for the pusher; one the
	// project held with the same bytes changes nothing.
	if err := storeutil.BindWriters(ctx, tx, pgWriterSQL, projectID, pushedBy, createdNames, true); err != nil {
		return 0, err
	}
	return created, nil
}

// pgWriterSQL is the writer binding (storeutil.BindWriters) in Postgres.
var pgWriterSQL = storeutil.WriterSQL{
	Claim: `INSERT INTO context_writers (project_id, writer, holder_user, holder_claim)
		VALUES ($1, $2, $3, $4) ON CONFLICT (project_id, writer) DO NOTHING`,
	Holder:   `SELECT holder_user, holder_claim FROM context_writers WHERE project_id = $1 AND writer = $2`,
	Redeemer: `SELECT user_id FROM context_claim_redeemers WHERE project_id = $1`,
	TakeOver: `UPDATE context_writers SET holder_user = $1, holder_claim = '' WHERE project_id = $2 AND writer = $3`,
}

// CheckContextWriters implements platstore.ContextWriterStore.
func (s *PostgresStore) CheckContextWriters(ctx context.Context, projectID string, pushedBy platstore.Pusher, names []string) error {
	return storeutil.BindWriters(ctx, s.db, pgWriterSQL, projectID, pushedBy, names, false)
}

// RecordClaimRedeemer implements platstore.ContextWriterStore.
func (s *PostgresStore) RecordClaimRedeemer(ctx context.Context, projectID, userID string) error {
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO context_claim_redeemers (project_id, user_id) VALUES ($1, $2)
		 ON CONFLICT (project_id) DO NOTHING`, projectID, userID); err != nil {
		return fmt.Errorf("record who redeemed the claim of %s: %w", projectID, err)
	}
	return nil
}

// ContextObjectVersions implements platstore.ContextObjectStore.
func (s *PostgresStore) ContextObjectVersions(ctx context.Context, projectID, dir string) (map[string]platstore.ObjectVersion, error) {
	return contextObjectVersions(ctx, s.db, projectID, dir)
}

func contextObjectVersions(ctx context.Context, q Runner, projectID, dir string) (map[string]platstore.ObjectVersion, error) {
	if err := storeutil.CheckContextDir(dir); err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx,
		`SELECT name, sha256, pushed_at FROM context_objects WHERE project_id = $1 AND starts_with(name, $2)`,
		projectID, dir)
	if err != nil {
		return nil, fmt.Errorf("list the versions of context objects under %s: %w", dir, err)
	}
	defer rows.Close()
	out := map[string]platstore.ObjectVersion{}
	for rows.Next() {
		var obj platstore.ContextObject
		if err := rows.Scan(&obj.Name, &obj.SHA256, &obj.PushedAt); err != nil {
			return nil, fmt.Errorf("list the versions of context objects under %s: %w", dir, err)
		}
		out[obj.Name] = obj.Version()
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the versions of context objects under %s: %w", dir, err)
	}
	return out, nil
}

// ContextKey implements platstore.ContextObjectStore.
func (s *PostgresStore) ContextKey(ctx context.Context, projectID string) (string, error) {
	return contextKeyTx(ctx, s.db, projectID)
}

func contextKeyTx(ctx context.Context, q Runner, projectID string) (string, error) {
	var key string
	err := q.QueryRowContext(ctx, `SELECT context_key FROM projects WHERE id = $1`, projectID).Scan(&key)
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
// one that commits first binds and the other reads its key back.
func (s *PostgresStore) BindContextKey(ctx context.Context, projectID, key string) (string, error) {
	return bindContextKeyTx(ctx, s.db, projectID, key)
}

func bindContextKeyTx(ctx context.Context, q Runner, projectID, key string) (string, error) {
	if key == "" {
		return "", errors.New("bind a context key: the key is empty")
	}
	if _, err := q.ExecContext(ctx,
		`UPDATE projects SET context_key = $2 WHERE id = $1 AND context_key = ''`, projectID, key); err != nil {
		return "", fmt.Errorf("bind the context key of project %s: %w", projectID, err)
	}
	return contextKeyTx(ctx, q, projectID)
}

var _ platstore.ContextObjectStore = (*PostgresStore)(nil)

// openProjectLogTx writes, on tx, the server's first segment of the log of a
// project created under key (platstore.FirstSegment). An empty key opens no
// log: the project is bound later, by a push or by OpenProjectLog.
func openProjectLogTx(ctx context.Context, tx Runner, projectID, key string, at time.Time) error {
	if key == "" {
		return nil
	}
	first, err := platstore.FirstSegment(key, at)
	if err != nil {
		return err
	}
	if _, err := putContextObjectsTx(ctx, tx, projectID, platstore.ServerPusher(), []platstore.ContextObject{first}); err != nil {
		return fmt.Errorf("open the log of project %s: %w", projectID, err)
	}
	return nil
}

// UnboundProject is a project whose context no key binds yet.
type UnboundProject struct {
	ID          string
	WorkspaceID string
}

// UnboundProjects lists up to limit projects, archived ones included, whose
// context no key binds: projects created before the server minted a key with
// each. A caller binding them reads the next batch once it has bound these.
func (s *PostgresStore) UnboundProjects(ctx context.Context, limit int) ([]UnboundProject, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_id FROM projects WHERE context_key = '' ORDER BY id LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("list the unbound projects: %w", err)
	}
	defer rows.Close()
	var out []UnboundProject
	for rows.Next() {
		var p UnboundProject
		if err := rows.Scan(&p.ID, &p.WorkspaceID); err != nil {
			return nil, fmt.Errorf("list the unbound projects: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// OpenProjectLog binds an unbound project to key and writes the server's first
// segment of its log, in one transaction. It returns the key the project is
// bound to after the call: key, or the one a push bound first, in which case
// nothing is written.
func (s *PostgresStore) OpenProjectLog(ctx context.Context, projectID, key string) (string, error) {
	if key == "" {
		return "", errors.New("open a project's log: the key is empty")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("open the log of project %s: %w", projectID, err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx,
		`UPDATE projects SET context_key = $2 WHERE id = $1 AND context_key = ''`, projectID, key)
	if err != nil {
		return "", fmt.Errorf("bind the context key of project %s: %w", projectID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return "", fmt.Errorf("bind the context key of project %s: %w", projectID, err)
	}
	if n == 0 {
		return contextKeyTx(ctx, tx, projectID)
	}
	if err := openProjectLogTx(ctx, tx, projectID, key, time.Now().UTC()); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("open the log of project %s: %w", projectID, err)
	}
	return key, nil
}

// InContextTx implements platstore.ContextTxStore.
func (s *PostgresStore) InContextTx(ctx context.Context, fn func(ctx context.Context, tx platstore.ContextTx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin a context transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(ctx, ContextTxOn(tx)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit a context transaction: %w", err)
	}
	return nil
}

// ContextTxOn is the context objects read and written on q, a transaction a
// caller already holds, such as a terms write's.
func ContextTxOn(q Runner) platstore.ContextTx { return contextTx{q: q} }

// contextTx is platstore.ContextTx on one PostgreSQL transaction.
type contextTx struct{ q Runner }

// Runner is the transaction, for a store of the same database that reads on it.
func (t contextTx) Runner() Runner { return t.q }

func (t contextTx) ListContextObjects(ctx context.Context, projectID, dir string) ([]string, error) {
	return listContextObjects(ctx, t.q, projectID, dir)
}

func (t contextTx) ContextObjectVersions(ctx context.Context, projectID, dir string) (map[string]platstore.ObjectVersion, error) {
	return contextObjectVersions(ctx, t.q, projectID, dir)
}

// VersionsIn implements platstore.ContextTx, in one query.
func (t contextTx) VersionsIn(ctx context.Context, projectIDs, dirs []string) (map[string]map[string]platstore.ObjectVersion, error) {
	for _, dir := range dirs {
		if err := storeutil.CheckContextDir(dir); err != nil {
			return nil, err
		}
	}
	out := map[string]map[string]platstore.ObjectVersion{}
	if len(projectIDs) == 0 || len(dirs) == 0 {
		return out, nil
	}
	rows, err := t.q.QueryContext(ctx,
		`SELECT project_id, name, sha256, pushed_at FROM context_objects
		  WHERE project_id = ANY($1) AND EXISTS (SELECT 1 FROM unnest($2::text[]) dir WHERE starts_with(name, dir))`,
		projectIDs, dirs)
	if err != nil {
		return nil, fmt.Errorf("list the versions of the context objects of %d projects: %w", len(projectIDs), err)
	}
	defer rows.Close()
	for rows.Next() {
		var project string
		var obj platstore.ContextObject
		if err := rows.Scan(&project, &obj.Name, &obj.SHA256, &obj.PushedAt); err != nil {
			return nil, fmt.Errorf("list the versions of the context objects of %d projects: %w", len(projectIDs), err)
		}
		if out[project] == nil {
			out[project] = map[string]platstore.ObjectVersion{}
		}
		out[project][obj.Name] = obj.Version()
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the versions of the context objects of %d projects: %w", len(projectIDs), err)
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
	return contextKeyTx(ctx, t.q, projectID)
}

func (t contextTx) BindContextKey(ctx context.Context, projectID, key string) (string, error) {
	return bindContextKeyTx(ctx, t.q, projectID, key)
}

func (t contextTx) PutContextObjects(ctx context.Context, projectID string, pushedBy platstore.Pusher, batch []platstore.ContextObject) error {
	_, err := putContextObjectsTx(ctx, t.q, projectID, pushedBy, batch)
	return err
}

// LockContext takes a transaction-scoped advisory lock on the project's log.
func (t contextTx) LockContext(ctx context.Context, projectID string) error {
	if _, err := t.q.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('context_log:' || $1, 0))`, projectID); err != nil {
		return fmt.Errorf("lock the context of project %s: %w", projectID, err)
	}
	return nil
}

// LockWorkspace takes a transaction-scoped advisory lock keyed on the
// project's workspace, or on the project itself when it is in none.
func (t contextTx) LockWorkspace(ctx context.Context, projectID string) error {
	if _, err := t.q.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('context_workspace:' || COALESCE(NULLIF(workspace_id, ''), 'project:' || id), 0))
		   FROM projects WHERE id = $1`, projectID); err != nil {
		return fmt.Errorf("lock the workspace of project %s: %w", projectID, err)
	}
	return nil
}

// LockContextWorkspace takes, on q, the lock ContextTx.LockWorkspace takes
// for any project of the workspace with id workspaceID. A writer that will
// take the workspace's lock and another lock of its own takes this one
// first (bowrain/terms.LockFirst).
func LockContextWorkspace(ctx context.Context, q Runner, workspaceID string) error {
	if _, err := q.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('context_workspace:' || $1, 0))`, workspaceID); err != nil {
		return fmt.Errorf("lock the workspace %s: %w", workspaceID, err)
	}
	return nil
}

// WorkspaceProjects implements platstore.ContextTx.
func (t contextTx) WorkspaceProjects(ctx context.Context, projectID string) ([]platstore.ContextProject, error) {
	rows, err := t.q.QueryContext(ctx, `
		SELECT p.id, p.context_key, p.default_source_language FROM projects p, projects self
		WHERE self.id = $1 AND p.archived = FALSE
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

var _ platstore.ContextTxStore = (*PostgresStore)(nil)

// RunnerOf returns the PostgreSQL transaction a context transaction runs on,
// for a write that must share it, and false for a transaction of another
// store.
func RunnerOf(tx platstore.ContextTx) (Runner, bool) {
	t, ok := tx.(contextTx)
	return t.q, ok
}

var _ platstore.ContextWriterStore = (*PostgresStore)(nil)

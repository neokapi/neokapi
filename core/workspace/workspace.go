package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/storage"
)

// registryMigrationsTable is the project registry's ledger inside
// `workspace.db`. The operation log and the context graph keep their own, so
// each evolves without replaying the others.
const registryMigrationsTable = "workspace_registry_migrations"

var registryMigrations = []storage.Migration{{
	Version:     1,
	Description: "project registry",
	SQL: `
CREATE TABLE IF NOT EXISTS workspace_projects (
    key         TEXT PRIMARY KEY,
    name        TEXT NOT NULL DEFAULT '',
    last_active TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS workspace_checkouts (
    project TEXT NOT NULL,
    path    TEXT NOT NULL,
    seen_at TEXT NOT NULL,
    PRIMARY KEY (project, path)
);`,
}}

// Registration is what a workspace records about a project.
type Registration struct {
	// Key identifies the project. It is the recipe's `id:`, or its `name:`
	// where the recipe carries no id.
	Key ProjectKey
	// Name is the label a person reads: the recipe's `name:`. It may be empty
	// and it may change, which is why it is not the key.
	Name string
	// Checkouts are the directories this project has been seen at on THIS
	// machine, normalized and sorted. They are hints for a surface listing
	// projects to open; a checkout that has been moved or deleted stays in the
	// list until something opens the project somewhere else.
	Checkouts []string
	// LastActive is when the project was last opened, in UTC, to within
	// ActiveResolution.
	LastActive time.Time
}

// Workspace is an open workspace: the project registry, the context graph, and
// one context store per project, over whichever backend holds them.
//
// It is safe for concurrent use. The handles it returns belong to the backend,
// so a caller reads and writes through them and closes the Workspace, never a
// handle.
type Workspace struct {
	backend  Backend
	registry *storage.DB

	// rulesOnce guards the widened-rule schema, which is brought up to date on
	// the first call that needs it rather than at Open: a workspace whose
	// projects never widened anything pays nothing for the table.
	rulesOnce sync.Once
	rulesErr  error

	// sessionsOnce guards the agent-session schema on the same terms: a
	// workspace no agent has ever worked in pays nothing for the table.
	sessionsOnce sync.Once
	sessionsErr  error

	// importsOnce guards the import-stamp schema on the same terms: a workspace
	// whose projects have read no context file pays nothing for the table.
	importsOnce sync.Once
	importsErr  error

	// syncOnce guards the sync state's schema on the same terms: a workspace
	// that never shared a project pays nothing for the tables.
	syncOnce sync.Once
	syncErr  error
}

// Open prepares a workspace over a backend: it opens the workspace-wide
// database and brings the project registry's schema up to date.
//
// The Workspace takes ownership of the backend, and Close releases it. When
// Open fails it releases the backend itself, since no Workspace exists to.
func Open(ctx context.Context, backend Backend) (*Workspace, error) {
	if backend == nil {
		return nil, errors.New("workspace: no backend")
	}
	registry, err := backend.Registry(ctx)
	if err == nil {
		err = prepareRegistry(ctx, registry, backend.Describe().ReadOnly)
	}
	if err != nil {
		return nil, errors.Join(err, backend.Close())
	}
	return &Workspace{backend: backend, registry: registry}, nil
}

// prepareRegistry brings the project registry's schema up to date. A
// registry open for reading only is migrated not at all, but one a newer
// kapi wrote is still refused rather than read in a shape this build does
// not know.
func prepareRegistry(ctx context.Context, registry *storage.DB, readOnly bool) error {
	if readOnly {
		if err := storage.Check(ctx, registry, registryMigrationsTable, registryMigrations); err != nil {
			return fmt.Errorf("workspace: check project registry: %w", err)
		}
		return nil
	}
	if err := storage.Migrate(registry, registryMigrationsTable, registryMigrations); err != nil {
		return fmt.Errorf("workspace: migrate project registry: %w", err)
	}
	return nil
}

// OpenLocal prepares a workspace kept in a directory on this machine.
func OpenLocal(ctx context.Context, root string) (*Workspace, error) {
	return Open(ctx, Local(root))
}

// Describe reports which backend holds this workspace and where.
func (w *Workspace) Describe() Descriptor { return w.backend.Describe() }

// Registry returns the workspace-wide database: the project registry, the
// context graph, and the operation log.
func (w *Workspace) Registry() *storage.DB { return w.registry }

// Context opens a project's context store, creating it on first use.
func (w *Workspace) Context(ctx context.Context, key ProjectKey) (*storage.DB, error) {
	return w.backend.Project(ctx, key)
}

// HasContext reports whether the workspace holds a context store for a project,
// without opening or creating one.
func (w *Workspace) HasContext(ctx context.Context, key ProjectKey) (bool, error) {
	return w.backend.HasProject(ctx, key)
}

// Ops returns the operations this log received after a local position, in the
// order it received them.
func (w *Workspace) Ops(ctx context.Context, after int64, limit int) ([]Op, error) {
	return w.backend.Since(ctx, after, limit)
}

// Select returns the operations a query names, in the order this log received
// them.
func (w *Workspace) Select(ctx context.Context, q OpQuery) ([]Op, error) {
	return w.backend.Select(ctx, q)
}

// NewestOpID returns the newest operation id the log holds, empty for an
// empty log. An id minted after it (NewOpID) sorts after every operation the
// log holds.
func (w *Workspace) NewestOpID(ctx context.Context) (string, error) {
	var newest string
	if err := w.registry.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), '') FROM workspace_ops`).Scan(&newest); err != nil {
		return "", fmt.Errorf("workspace: read the newest operation id: %w", err)
	}
	return newest, nil
}

// Head returns the local position of the last operation this log received, and
// zero for a workspace nothing has written to yet.
//
// A surface that keeps a view of the workspace on screen reads it to learn that
// something changed: one number, whoever wrote it and from whichever process.
// A retrieval answer reports the same number as the revision it was read at, so
// two answers carrying one head were read from one state of the context.
func (w *Workspace) Head(ctx context.Context) (int64, error) {
	return w.backend.Head(ctx)
}

// Register records that a project was opened: its key, the display name the
// recipe carries, and the checkout it was opened from. It returns the
// registration as the workspace now holds it.
//
// Calling it again is how a project stays current. The display name is replaced
// (a recipe's `name:` is a label a person edits), the checkout is added to the
// list rather than replacing it, and the last-active time moves forward when
// the recorded one is older than ActiveResolution. A call that changes none of
// these writes nothing.
//
// A checkout path is a machine-local hint. It is recorded as
// host.NormalizeCheckoutPath spells it, so a directory reached through a
// symlinked parent and the same directory reached directly are one entry.
func (w *Workspace) Register(ctx context.Context, key ProjectKey, name, checkout string) (Registration, error) {
	if key == "" {
		return Registration{}, ErrNoProjectKey
	}
	if w.backend.Describe().ReadOnly {
		return Registration{}, ErrReadOnly
	}
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)

	tx, err := w.registry.BeginTx(ctx, nil)
	if err != nil {
		return Registration{}, fmt.Errorf("workspace: register %s: %w", key, err)
	}
	defer func() { _ = tx.Rollback() }()

	// What the registry already holds, read before the upsert overwrites it.
	// Opening a project is the most frequent thing that happens to a
	// workspace, and an operation per open would make the log's position move
	// whenever anyone looked at anything. The position is what a retrieval
	// answer reports as the state it was read at, so it has to move when the
	// workspace changed and stay still otherwise.
	var (
		priorName   string
		priorActive string
		known       bool
	)
	switch err := tx.QueryRowContext(ctx,
		`SELECT name, last_active FROM workspace_projects WHERE key = ?`, string(key)).Scan(&priorName, &priorActive); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return Registration{}, fmt.Errorf("workspace: register %s: %w", key, err)
	default:
		known = true
	}
	newCheckout := false
	if checkout != "" {
		var held int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM workspace_checkouts WHERE project = ? AND path = ?`,
			string(key), checkout).Scan(&held); err != nil {
			return Registration{}, fmt.Errorf("workspace: register checkout of %s: %w", key, err)
		}
		newCheckout = held == 0
	}
	moved := !known || newCheckout || (name != "" && name != priorName)

	// A registration that changes nothing writes nothing. The last-active
	// time is kept to within ActiveResolution, so a read-only command run
	// again leaves the registry as it found it, and concurrent runs do not
	// queue for its write lock.
	if !moved && activeIsCurrent(priorActive, now) {
		if err := tx.Rollback(); err != nil {
			return Registration{}, fmt.Errorf("workspace: register %s: %w", key, err)
		}
		reg, _, err := w.Lookup(ctx, key)
		return reg, err
	}

	if _, err := tx.ExecContext(ctx, `
INSERT INTO workspace_projects (key, name, last_active) VALUES (?, ?, ?)
ON CONFLICT(key) DO UPDATE SET
    name = CASE WHEN excluded.name = '' THEN workspace_projects.name ELSE excluded.name END,
    last_active = excluded.last_active`,
		string(key), name, stamp); err != nil {
		return Registration{}, fmt.Errorf("workspace: register %s: %w", key, err)
	}
	if checkout != "" {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO workspace_checkouts (project, path, seen_at) VALUES (?, ?, ?)
ON CONFLICT(project, path) DO UPDATE SET seen_at = excluded.seen_at`,
			string(key), checkout, stamp); err != nil {
			return Registration{}, fmt.Errorf("workspace: register checkout of %s: %w", key, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return Registration{}, fmt.Errorf("workspace: register %s: %w", key, err)
	}

	if moved {
		payload, err := json.Marshal(struct {
			Name     string `json:"name,omitempty"`
			Checkout string `json:"checkout,omitempty"`
		}{Name: name, Checkout: checkout})
		if err != nil {
			return Registration{}, fmt.Errorf("workspace: describe registration of %s: %w", key, err)
		}
		if _, err := w.backend.Record(ctx, Op{
			Project: key, Kind: OpRegisterProject, Payload: payload, At: now,
		}); err != nil {
			return Registration{}, err
		}
	}

	reg, _, err := w.Lookup(ctx, key)
	return reg, err
}

// ActiveResolution is how precisely a registration's last-active time is
// kept. Registering a project again within it changes nothing, so the
// registry is written when a project is first seen, renamed or opened from a
// new checkout, and at most once per ActiveResolution otherwise.
const ActiveResolution = time.Hour

// activeIsCurrent reports whether a recorded last-active time is within
// ActiveResolution of now. A time that does not parse, or lies in the future,
// is not current, so the next registration replaces it.
func activeIsCurrent(recorded string, now time.Time) bool {
	at, err := time.Parse(time.RFC3339Nano, recorded)
	if err != nil {
		return false
	}
	age := now.Sub(at)
	return age >= 0 && age < ActiveResolution
}

// Forget removes a project from the workspace: its registration, the checkouts
// recorded against it, the record of which context files those checkouts read
// in, and the context store holding its terms, voice profiles, content memory
// and recorded decisions.
//
// It is the one destructive operation a workspace offers, so a caller asks for
// it deliberately and nothing calls it on the way to something else. The files
// in a checkout are untouched, and running kapi there again registers the
// project afresh with an empty context.
//
// The store goes first. Where it cannot be removed the registration stands and
// the project is still listed, which is the honest outcome of a removal that
// did not happen.
func (w *Workspace) Forget(ctx context.Context, key ProjectKey) error {
	if key == "" {
		return ErrNoProjectKey
	}
	if w.backend.Describe().ReadOnly {
		return ErrReadOnly
	}
	if err := w.backend.Forget(ctx, key); err != nil {
		return err
	}
	// What the workspace knew about the project's remotes belongs to the
	// context the removal deletes: a pull after it reads each remote afresh.
	if _, err := w.sync(); err != nil {
		return err
	}
	// The import stamps' table is created on first use, which a workspace
	// nothing has imported into has not had.
	if _, err := w.imports(); err != nil {
		return err
	}

	tx, err := w.registry.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("workspace: forget %s: %w", key, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM workspace_checkouts WHERE project = ?`, string(key)); err != nil {
		return fmt.Errorf("workspace: forget the checkouts of %s: %w", key, err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM workspace_projects WHERE key = ?`, string(key)); err != nil {
		return fmt.Errorf("workspace: forget %s: %w", key, err)
	}
	// What a checkout read into the store went with the store, so the next
	// import reads every file again rather than finding it already read.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM workspace_context_imports WHERE project = ?`, string(key)); err != nil {
		return fmt.Errorf("workspace: forget the imports of %s: %w", key, err)
	}
	// The sync state is keyed by the project and the remote (Sync.rid).
	prefix := string(key) + " "
	for _, table := range []string{"workspace_sync_known", "workspace_sync_segments", "workspace_sync_contact"} {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM `+table+` WHERE substr(remote, 1, ?) = ?`, len(prefix), prefix); err != nil {
			return fmt.Errorf("workspace: forget the sync state of %s: %w", key, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("workspace: forget %s: %w", key, err)
	}

	_, err = w.backend.Record(ctx, Op{Project: key, Kind: OpForgetProject, At: time.Now().UTC()})
	return err
}

// Lookup returns one project's registration. ok is false when the workspace
// holds no such project.
func (w *Workspace) Lookup(ctx context.Context, key ProjectKey) (Registration, bool, error) {
	if key == "" {
		return Registration{}, false, ErrNoProjectKey
	}
	regs, err := w.list(ctx, key)
	if err != nil || len(regs) == 0 {
		return Registration{}, false, err
	}
	return regs[0], true, nil
}

// Projects returns every project the workspace holds, most recently active
// first. It is what a surface listing projects reads.
func (w *Workspace) Projects(ctx context.Context) ([]Registration, error) {
	return w.list(ctx, "")
}

// list reads registrations, for one key or for all of them.
func (w *Workspace) list(ctx context.Context, only ProjectKey) ([]Registration, error) {
	query := `SELECT key, name, last_active FROM workspace_projects`
	var args []any
	if only != "" {
		query += ` WHERE key = ?`
		args = append(args, string(only))
	}
	query += ` ORDER BY last_active DESC, key`

	rows, err := w.registry.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("workspace: list projects: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Registration
	index := map[ProjectKey]int{}
	for rows.Next() {
		var (
			reg  Registration
			key  string
			when string
		)
		if err := rows.Scan(&key, &reg.Name, &when); err != nil {
			return nil, fmt.Errorf("workspace: list projects: %w", err)
		}
		reg.Key = ProjectKey(key)
		if parsed, perr := time.Parse(time.RFC3339Nano, when); perr == nil {
			reg.LastActive = parsed.UTC()
		}
		index[reg.Key] = len(out)
		out = append(out, reg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("workspace: list projects: %w", err)
	}
	if len(out) == 0 {
		return nil, nil
	}

	checkouts, err := w.checkouts(ctx, only)
	if err != nil {
		return nil, err
	}
	for key, paths := range checkouts {
		if i, ok := index[key]; ok {
			sort.Strings(paths)
			out[i].Checkouts = paths
		}
	}
	return out, nil
}

// checkouts reads the recorded checkout paths, for one project or for all of
// them.
func (w *Workspace) checkouts(ctx context.Context, only ProjectKey) (map[ProjectKey][]string, error) {
	query := `SELECT project, path FROM workspace_checkouts`
	var args []any
	if only != "" {
		query += ` WHERE project = ?`
		args = append(args, string(only))
	}
	rows, err := w.registry.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("workspace: list checkouts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := map[ProjectKey][]string{}
	for rows.Next() {
		var project, path string
		if err := rows.Scan(&project, &path); err != nil {
			return nil, fmt.Errorf("workspace: list checkouts: %w", err)
		}
		out[ProjectKey(project)] = append(out[ProjectKey(project)], path)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("workspace: list checkouts: %w", err)
	}
	return out, nil
}

// Close releases the backend and every handle it opened.
func (w *Workspace) Close() error { return w.backend.Close() }

package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/version"
)

// Migration represents a single schema migration step.
//
// Apply, when set, runs inside the migration's transaction after SQL. It
// carries the steps a statement cannot say, such as rewriting stored rows
// with a value computed in Go.
type Migration struct {
	Version     int
	Description string
	SQL         string
	Apply       func(ctx context.Context, tx *sql.Tx) error
	// Revision is the declared revision of a step written in Go (Apply),
	// part of its identity (MigrationIdentity). Change it with the step.
	Revision string
	// Retired marks a version that is spent and no longer applied: a
	// migration removed or folded into a baseline. It carries no work.
	Retired bool
}

// validTableName ensures the namespace only contains safe characters for a table name.
var validTableName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// migrateLocks serializes migrations per database file within the process:
// concurrent openers of the same fresh database (converge workers all opening
// the project content memory) would otherwise race to apply the same versions. Keyed by
// path, so unrelated databases never wait on each other; in-memory databases
// are excluded (each is private to its pool).
var migrateLocks pathLocks

// Migrate applies schema migrations to the database using a namespaced migration
// tracking table. Each subsystem (memory, terms) should use a distinct
// namespace to avoid version collisions when sharing a database file.
//
// Concurrent-safe: within the process, migrations of one database file
// serialize on a per-path lock; across processes, the transaction re-checks the
// applied version and treats a lost race (another process applied it first) as
// already-done rather than an error.
//
// The migrations a database lacks are applied in one transaction, so a new
// database costs one commit for each table, and one that fails leaves the
// database at the version it had.
func Migrate(db *DB, tableName string, migrations []Migration) error {
	if !validTableName.MatchString(tableName) {
		return fmt.Errorf("invalid migration table name: %q", tableName)
	}
	if db.Path() != "" && !isMemoryDSN(db.Path()) {
		l := migrateLocks.get(db.Path())
		l.Lock()
		defer l.Unlock()
	}

	ordered, err := ValidateMigrations(tableName, migrations)
	if err != nil {
		return err
	}
	if err := RecordLedger("core", tableName, ordered); err != nil {
		return err
	}
	if err := ShippedCoverage(tableName, ordered, shippedLedgers[tableName]); err != nil {
		return err
	}
	if _, err := db.Exec(fmt.Sprintf(`
		CREATE TABLE IF NOT EXISTS %s (
			version     INTEGER PRIMARY KEY,
			description TEXT NOT NULL,
			applied_at  TEXT NOT NULL DEFAULT (datetime('now')),
			identity    TEXT NOT NULL DEFAULT ''
		)
	`, tableName)); err != nil {
		return fmt.Errorf("create migrations table: %w", err)
	}
	if err := ensureIdentityColumn(db, tableName); err != nil {
		return err
	}
	if err := checkAndAdopt(db, tableName, ordered); err != nil {
		return WithRemedy(err, kapiRemedy(db))
	}

	var currentVersion int
	err = db.QueryRowContext(context.Background(), "SELECT COALESCE(MAX(version), 0) FROM "+tableName).Scan(&currentVersion)
	if err != nil {
		return fmt.Errorf("get current version: %w", err)
	}

	var pending []Migration
	for _, m := range ordered {
		if !m.Retired && m.Version > currentVersion {
			pending = append(pending, m)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	return applyMigrations(db, tableName, pending)
}

// Check compares a ledger with the code without migrating it, for a database
// opened for reading only: it refuses one a newer release migrated, or one
// whose rows disagree with the code (CheckLedger). A ledger table that does
// not exist passes, and nothing is written.
func Check(ctx context.Context, db *DB, tableName string, migrations []Migration) error {
	if !validTableName.MatchString(tableName) {
		return fmt.Errorf("invalid migration table name: %q", tableName)
	}
	ordered, err := ValidateMigrations(tableName, migrations)
	if err != nil {
		return err
	}
	var exists bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?)`, tableName).Scan(&exists); err != nil {
		return fmt.Errorf("look for %s: %w", tableName, err)
	}
	if !exists {
		return nil
	}
	var hasIdentity bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pragma_table_info(?) WHERE name = 'identity')`, tableName).Scan(&hasIdentity); err != nil {
		return fmt.Errorf("read the columns of %s: %w", tableName, err)
	}
	query := "SELECT version, description, '' FROM " + tableName
	if hasIdentity {
		query = "SELECT version, description, identity FROM " + tableName
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("read %s: %w", tableName, err)
	}
	var applied []AppliedMigration
	for rows.Next() {
		var a AppliedMigration
		if err := rows.Scan(&a.Version, &a.Description, &a.Identity); err != nil {
			_ = rows.Close()
			return fmt.Errorf("read %s: %w", tableName, err)
		}
		applied = append(applied, a)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("read %s: %w", tableName, err)
	}
	_, err = CheckLedger(tableName, ordered, applied, shippedLedgers[tableName])
	return WithRemedy(err, kapiRemedy(db))
}

// kapiRemedy is what a person does about a store a newer kapi wrote: these
// stores belong to kapi and the apps built on it, so the remedy is to update
// kapi, and the path says which store.
func kapiRemedy(db *DB) string {
	where := "this store"
	if p := db.Path(); p != "" && !isMemoryDSN(p) {
		where = p
	}
	return fmt.Sprintf("update kapi to a release at least as new as the one that wrote %s (this is kapi %s)", where, version.Version)
}

// errLostRace marks the one non-lock condition applyMigrations retries: another
// applier committed this migration's version row between our in-transaction
// re-check and our own insert. Only the version-row INSERT raises it. A UNIQUE
// violation from a migration's *own* statements is a real fault, retrying it
// for the whole window would bury the actual error under a timeout, so the
// retry predicate tests this sentinel rather than the error text.
var errLostRace = errors.New("migration version already recorded by a concurrent applier")

// applyMigrations applies pending, tolerating a concurrent applier in another
// process: the version is re-checked inside the transaction, a lost race on a
// version row retries and then reads as already-applied, and transient lock
// contention retries within a bounded window.
func applyMigrations(db *DB, tableName string, pending []Migration) error {
	const window = 15 * time.Second
	delay := 10 * time.Millisecond
	deadline := time.Now().Add(window)
	for {
		err := tryApplyMigrations(db, tableName, pending)
		if err == nil {
			return nil
		}
		retryable := isBusyErr(err) || errors.Is(err, errLostRace)
		if !retryable || time.Now().After(deadline) {
			return err
		}
		time.Sleep(delay)
		if delay < 500*time.Millisecond {
			delay *= 2
		}
	}
}

// tryApplyMigrations runs one attempt: begin, re-check the version inside the
// transaction (another applier may have won since the caller's read), apply and
// record each migration above it, commit.
func tryApplyMigrations(db *DB, tableName string, pending []Migration) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin migration %d: %w", pending[0].Version, err)
	}

	var cur int
	if err := tx.QueryRowContext(context.Background(), "SELECT COALESCE(MAX(version), 0) FROM "+tableName).Scan(&cur); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("re-check version for migration %d: %w", pending[0].Version, err)
	}
	for _, m := range pending {
		if m.Version <= cur {
			continue
		}
		if err := applyInTx(tx, tableName, m); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		if isBusyErr(err) {
			return err
		}
		return fmt.Errorf("commit migrations up to %d: %w", pending[len(pending)-1].Version, err)
	}
	return nil
}

// applyInTx applies one migration and records it, in the caller's transaction.
func applyInTx(tx *Tx, tableName string, m Migration) error {
	if m.SQL != "" {
		if _, err := tx.ExecContext(context.Background(), ExecutableSQL(m)); err != nil {
			if isBusyErr(err) {
				return err // retryable
			}
			return fmt.Errorf("apply migration %d (%s): %w", m.Version, m.Description, err)
		}
	}
	if m.Apply != nil {
		if err := m.Apply(context.Background(), tx.Tx); err != nil {
			if isBusyErr(err) {
				return err // retryable
			}
			return fmt.Errorf("apply migration %d (%s): %w", m.Version, m.Description, err)
		}
	}
	if _, err := tx.ExecContext(context.Background(),
		fmt.Sprintf("INSERT INTO %s (version, description, identity) VALUES (?, ?, ?)", tableName),
		m.Version, m.Description, MigrationIdentity(m),
	); err != nil {
		if isBusyErr(err) {
			return err // retryable
		}
		if isUniqueErr(err) {
			// Another applier recorded this version first: retry, re-check, and
			// read it as already-applied.
			return fmt.Errorf("%w: migration %d: %w", errLostRace, m.Version, err)
		}
		return fmt.Errorf("record migration %d: %w", m.Version, err)
	}
	return nil
}

// isUniqueErr reports a UNIQUE-constraint violation (both drivers include the
// standard SQLite message text).
func isUniqueErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// ensureIdentityColumn adds the identity column to a ledger created before
// identities existed.
func ensureIdentityColumn(db *DB, tableName string) error {
	var n int
	if err := db.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = 'identity'`, tableName).Scan(&n); err != nil {
		return fmt.Errorf("read the columns of %s: %w", tableName, err)
	}
	if n > 0 {
		return nil
	}
	if _, err := db.Exec("ALTER TABLE " + tableName + " ADD COLUMN identity TEXT NOT NULL DEFAULT ''"); err != nil && !strings.Contains(err.Error(), "duplicate column") {
		return fmt.Errorf("add the identity column to %s: %w", tableName, err)
	}
	return nil
}

// checkAndAdopt compares the ledger with the code (CheckLedger) and records
// the code's identity on each row recorded before identities existed whose
// name CheckLedger accepted. The recorded name is never overwritten.
func checkAndAdopt(db *DB, tableName string, ordered []Migration) error {
	rows, err := db.QueryContext(context.Background(), "SELECT version, description, identity FROM "+tableName)
	if err != nil {
		return fmt.Errorf("read %s: %w", tableName, err)
	}
	var applied []AppliedMigration
	for rows.Next() {
		var a AppliedMigration
		if err := rows.Scan(&a.Version, &a.Description, &a.Identity); err != nil {
			_ = rows.Close()
			return fmt.Errorf("read %s: %w", tableName, err)
		}
		applied = append(applied, a)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("read %s: %w", tableName, err)
	}
	adopt, err := CheckLedger(tableName, ordered, applied, shippedLedgers[tableName])
	if err != nil {
		return err
	}
	for _, m := range adopt {
		if _, err := db.Exec("UPDATE "+tableName+" SET identity = ? WHERE version = ? AND identity = ''",
			MigrationIdentity(m), m.Version); err != nil {
			return fmt.Errorf("adopt version %d of %s: %w", m.Version, tableName, err)
		}
	}
	return nil
}
